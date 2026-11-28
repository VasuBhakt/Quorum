package orchestrator_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"quorum/agent/internal/a2a"
	"quorum/agent/internal/evidence"
	"quorum/agent/internal/inputs"
	"quorum/agent/internal/orchestrator"
	"quorum/agent/internal/specialists"
)

const p209MetricsCSV = `timestamp,service,error_rate,p95_ms,version
2026-12-01T09:05:00Z,checkout-api,0.004,120,v2.8.0
2026-12-01T09:06:00Z,checkout-api,0.005,122,v2.8.0
2026-12-01T09:07:00Z,checkout-api,0.004,119,v2.8.0
2026-12-01T09:08:00Z,checkout-api,0.005,121,v2.8.0
2026-12-01T09:09:00Z,checkout-api,0.004,120,v2.8.0
2026-12-01T09:13:00Z,checkout-api,0.065,410,v2.8.1
2026-12-01T09:14:00Z,checkout-api,0.079,450,v2.8.1
2026-12-01T09:15:00Z,checkout-api,0.082,460,v2.8.1
2026-12-01T09:16:00Z,checkout-api,0.078,445,v2.8.1
2026-12-01T09:17:00Z,checkout-api,0.081,455,v2.8.1
`

const p209LogsJSONL = `{"timestamp":"2026-12-01T09:06:00Z","level":"info","service":"checkout-api","message":"health ok"}
{"timestamp":"2026-12-01T09:13:00Z","level":"error","service":"checkout-api","message":"db pool timeout req=11111111-1111-1111-1111-111111111111 host=10.0.1.5"}
{"timestamp":"2026-12-01T09:14:00Z","level":"error","service":"checkout-api","message":"db pool timeout req=22222222-2222-2222-2222-222222222222 host=10.0.1.6"}
{"timestamp":"2026-12-01T09:15:00Z","level":"error","service":"checkout-api","message":"db pool timeout req=33333333-3333-3333-3333-333333333333 host=10.0.1.7"}
{"timestamp":"2026-12-01T09:16:00Z","level":"error","service":"checkout-api","message":"db pool timeout req=44444444-4444-4444-4444-444444444444 host=10.0.1.8"}
{"timestamp":"2026-12-01T09:17:00Z","level":"error","service":"checkout-api","message":"db pool timeout req=55555555-5555-5555-5555-555555555555 host=10.0.1.9"}
`

const p209RunbookMD = `# Checkout API Rollback
Applies to: checkout-api
## Symptoms
- Elevated 5xx rate
## Diagnosis
1. Check metrics and logs
## Rollback
1. Revert checkout-api to v2.8.0
## Preconditions
- ` + "`db-compatibility-check`" + `: Schema compatible
## Verification
- Confirm error_rate < 1%
## Limitations
- Simulated only
`

const p209ChecksJSON = `{
  "checks": [
    {
      "id": "db-compatibility-check",
      "classification": "blocking",
      "status": "satisfied",
      "evidence": {
        "source": "checks.json",
        "locator": "checks[0]",
        "observedAt": "2026-12-01T09:20:00Z",
        "basis": "Schema verified"
      }
    }
  ]
}`

// TestP209_TwoSpecialistsRunConcurrently proves using a rendezvous barrier that
// two specialists execute truly in parallel (sequential execution would deadlock/timeout).
func TestP209_TwoSpecialistsRunConcurrently(t *testing.T) {
	sup := orchestrator.NewSupervisor(orchestrator.SupervisorConfig{
		PerSpecialistTimeout: 500 * time.Millisecond,
		MaxConcurrent:        2,
	})

	var entered sync.WaitGroup
	entered.Add(2)
	release := make(chan struct{})

	barrierSpec := func(id string, role specialists.Role) specialists.Specialist {
		return &progressMockSpecialist{
			id:   id,
			role: role,
			fn: func(ctx context.Context, _ specialists.Input) (specialists.Result, error) {
				entered.Done()
				select {
				case <-release:
					return specialists.Result{
						Findings: []specialists.Finding{{ID: "f-" + id, Claim: "concurrently completed"}},
					}, nil
				case <-ctx.Done():
					return specialists.Result{}, ctx.Err()
				}
			},
		}
	}

	specs := []specialists.Specialist{
		barrierSpec("concurrent-1", specialists.RoleTelemetry),
		barrierSpec("concurrent-2", specialists.RoleLogs),
	}

	doneCh := make(chan orchestrator.SupervisorReport, 1)
	go func() {
		doneCh <- sup.Run(context.Background(), specialists.Input{TaskID: "t-conc"}, specs)
	}()

	// Wait for BOTH specialists to be inside Investigate simultaneously
	waitDone := make(chan struct{})
	go func() {
		entered.Wait()
		close(waitDone)
	}()

	select {
	case <-waitDone:
		close(release)
	case <-time.After(400 * time.Millisecond):
		t.Fatal("two specialists did not enter Investigate concurrently before timeout")
	}

	report := <-doneCh
	if !report.AllSucceeded {
		t.Fatalf("expected AllSucceeded=true when both specialists ran concurrently, got %+v", report)
	}
}

// TestP209_PartialFailureWithFaultInjection proves that crashing or hanging one real specialist
// preserves valid evidence from healthy siblings and completes the SSE stream gracefully.
func TestP209_PartialFailureWithFaultInjection(t *testing.T) {
	deployedAt := time.Date(2026, 12, 1, 9, 12, 0, 0, time.UTC)
	fixedInput := specialists.Input{
		TaskID:     "t-partial-1",
		ContextID:  "ctx-partial-1",
		Service:    "checkout-api",
		Deployment: "v2.8.1",
		DeployedAt: deployedAt,
		Attachments: map[string][]byte{
			"metrics.csv":  []byte(p209MetricsCSV),
			"logs.jsonl":   []byte(p209LogsJSONL),
			"runbook.md":   []byte(p209RunbookMD),
			"checks.json":  []byte(p209ChecksJSON),
		},
	}

	sup := orchestrator.NewSupervisor(orchestrator.SupervisorConfig{
		PerSpecialistTimeout: 80 * time.Millisecond,
		MaxConcurrent:        3,
	})

	// Crash Logs specialist; Hang Runbook specialist; Telemetry runs normally
	specs := []specialists.Specialist{
		specialists.NewTelemetrySpecialist(specialists.DefaultTelemetryConfig()),
		specialists.WrapWithFault(
			specialists.NewLogsSpecialist(specialists.DefaultLogsConfig()),
			specialists.FaultCrash,
			0,
		),
		specialists.WrapWithFault(
			specialists.NewRunbookSpecialist(specialists.DefaultRunbookConfig()),
			specialists.FaultHang,
			0,
		),
	}

	report := sup.Run(context.Background(), fixedInput, specs)
	if report.AllSucceeded {
		t.Fatal("expected AllSucceeded=false when logs crashed and runbook hung")
	}
	if !report.Partial {
		t.Fatal("expected Partial=true because telemetry succeeded")
	}

	telRes := report.ResultsByID["telemetry-specialist"]
	if telRes.Health != specialists.HealthSucceeded || len(telRes.Findings) == 0 {
		t.Fatalf("expected healthy telemetry partial result, got %+v", telRes)
	}
	if report.ResultsByID["logs-specialist"].Health != specialists.HealthPanicked {
		t.Fatalf("expected logs-specialist PANICKED, got %s", report.ResultsByID["logs-specialist"].Health)
	}
	if report.ResultsByID["runbook-specialist"].Health != specialists.HealthTimedOut {
		t.Fatalf("expected runbook-specialist TIMED_OUT, got %s", report.ResultsByID["runbook-specialist"].Health)
	}

	// Verify healthy partial evidence still passes strict provenance validation
	evs := specialists.ToEvidence(telRes, deployedAt)
	if err := evidence.ValidateSet(evs, map[string]bool{"metrics.csv": true}, nil); err != nil {
		t.Fatalf("partial telemetry evidence failed ValidateSet: %v", err)
	}

	// Verify SSE stream completes cleanly with partial results when one specialist crashes
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)
	provider := &stubInputProvider{
		bundle: &inputs.InputBundle{
			IssueKey:    "INC-99",
			Service:     "checkout-api",
			Deployment:  "v2.8.1",
			DeployedAt:  deployedAt,
			Attachments: fixedInput.Attachments,
		},
	}
	runner := orchestrator.NewInvestigationRunner(store, sup, specs, nil, provider)
	handler.SetStreamRunner(runner.Run)

	reqBytes, _ := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      "req-partial-sse",
		"method":  "SendStreamingMessage",
		"params": map[string]interface{}{
			"message": map[string]interface{}{
				"messageId": "msg-partial-sse",
				"role":      "ROLE_USER",
				"parts":     []map[string]string{{"text": "Investigate INC-99"}},
			},
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewReader(reqBytes))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	body := rec.Body.String()
	for _, want := range []string{a2a.TaskStateSubmitted, "PANICKED", "TIMED_OUT", "SUCCEEDED", `"artifactUpdate"`, a2a.TaskStateCompleted} {
		if !strings.Contains(body, want) {
			t.Errorf("expected SSE stream to contain %q; got:\n%s", want, body)
		}
	}
}

// TestP209_DeterministicOnFixedInput proves repeated runs of all 3 real specialists
// on fixed inputs produce identical findings, support decisions, and unknowns.
func TestP209_DeterministicOnFixedInput(t *testing.T) {
	deployedAt := time.Date(2026, 12, 1, 9, 12, 0, 0, time.UTC)
	fixedInput := specialists.Input{
		TaskID:     "t-det-1",
		ContextID:  "ctx-det-1",
		Service:    "checkout-api",
		Deployment: "v2.8.1",
		DeployedAt: deployedAt,
		Attachments: map[string][]byte{
			"metrics.csv": []byte(p209MetricsCSV),
			"logs.jsonl":  []byte(p209LogsJSONL),
			"runbook.md":  []byte(p209RunbookMD),
			"checks.json": []byte(p209ChecksJSON),
		},
	}

	sup := orchestrator.NewSupervisor(orchestrator.SupervisorConfig{
		PerSpecialistTimeout: 2 * time.Second,
		MaxConcurrent:        3,
	})
	specs := []specialists.Specialist{
		specialists.NewTelemetrySpecialist(specialists.DefaultTelemetryConfig()),
		specialists.NewLogsSpecialist(specialists.DefaultLogsConfig()),
		specialists.NewRunbookSpecialist(specialists.DefaultRunbookConfig()),
	}

	r1 := sup.Run(context.Background(), fixedInput, specs)
	r2 := sup.Run(context.Background(), fixedInput, specs)

	if !r1.AllSucceeded || !r2.AllSucceeded {
		t.Fatalf("expected both runs to succeed: r1=%+v r2=%+v", r1.AllSucceeded, r2.AllSucceeded)
	}
	if len(r1.OrderedResults) != len(r2.OrderedResults) {
		t.Fatalf("result count mismatch: %d vs %d", len(r1.OrderedResults), len(r2.OrderedResults))
	}

	for i := range r1.OrderedResults {
		a, b := r1.OrderedResults[i], r2.OrderedResults[i]
		if a.SpecialistID != b.SpecialistID || a.Health != b.Health {
			t.Fatalf("mismatch at index %d: %+v vs %+v", i, a, b)
		}
		if len(a.Findings) != len(b.Findings) {
			t.Fatalf("findings count mismatch for %s: %d vs %d", a.SpecialistID, len(a.Findings), len(b.Findings))
		}
		for j := range a.Findings {
			fa, fb := a.Findings[j], b.Findings[j]
			if fa.ID != fb.ID || fa.Claim != fb.Claim || fa.Support != fb.Support ||
				fa.Locator != fb.Locator || fa.Confidence != fb.Confidence || fa.EvidenceBasis != fb.EvidenceBasis {
				t.Errorf("non-deterministic finding for %s[%d]:\n  run1=%+v\n  run2=%+v", a.SpecialistID, j, fa, fb)
			}
		}
		if len(a.Unknowns) != len(b.Unknowns) {
			t.Fatalf("unknowns count mismatch for %s: %v vs %v", a.SpecialistID, a.Unknowns, b.Unknowns)
		}
		for j := range a.Unknowns {
			if a.Unknowns[j] != b.Unknowns[j] {
				t.Errorf("non-deterministic unknown for %s[%d]: %q vs %q", a.SpecialistID, j, a.Unknowns[j], b.Unknowns[j])
			}
		}
	}
}
