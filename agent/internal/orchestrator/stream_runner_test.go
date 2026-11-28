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
	"quorum/agent/internal/inputs"
	"quorum/agent/internal/orchestrator"
	"quorum/agent/internal/specialists"
)

type stubInputProvider struct {
	bundle *inputs.InputBundle
}

func (s *stubInputProvider) Fetch(_ context.Context, req inputs.IssueRequest) (*inputs.InputBundle, error) {
	return s.bundle, nil
}

type progressMockSpecialist struct {
	id   string
	role specialists.Role
	fn   func(context.Context, specialists.Input) (specialists.Result, error)
}

func (m *progressMockSpecialist) ID() string              { return m.id }
func (m *progressMockSpecialist) Role() specialists.Role  { return m.role }
func (m *progressMockSpecialist) Investigate(ctx context.Context, in specialists.Input) (specialists.Result, error) {
	return m.fn(ctx, in)
}

func TestSupervisorRunWithProgress(t *testing.T) {
	sup := orchestrator.NewSupervisor(orchestrator.SupervisorConfig{
		PerSpecialistTimeout: 2 * time.Second,
		MaxConcurrent:        2,
	})

	specs := []specialists.Specialist{
		&progressMockSpecialist{
			id:   "spec-alpha",
			role: specialists.RoleTelemetry,
			fn: func(ctx context.Context, in specialists.Input) (specialists.Result, error) {
				return specialists.Result{
					Findings: []specialists.Finding{{ID: "f1", Claim: "alpha finding"}},
				}, nil
			},
		},
		&progressMockSpecialist{
			id:   "spec-beta",
			role: specialists.RoleLogs,
			fn: func(ctx context.Context, in specialists.Input) (specialists.Result, error) {
				return specialists.Result{
					Unknowns: []string{"beta unknown"},
				}, nil
			},
		},
	}

	var mu sync.Mutex
	stagesBySpec := make(map[string][]orchestrator.ProgressStage)

	report := sup.RunWithProgress(context.Background(), specialists.Input{TaskID: "t-prog-1"}, specs, func(ev orchestrator.ProgressEvent) {
		mu.Lock()
		defer mu.Unlock()
		stagesBySpec[ev.SpecialistID] = append(stagesBySpec[ev.SpecialistID], ev.Stage)
	})

	if !report.AllSucceeded {
		t.Fatalf("expected AllSucceeded=true, got false")
	}

	for _, id := range []string{"spec-alpha", "spec-beta"} {
		stages := stagesBySpec[id]
		if len(stages) != 3 {
			t.Fatalf("expected 3 progress stages for %s, got %v", id, stages)
		}
		if stages[0] != orchestrator.StageStarted || stages[1] != orchestrator.StagePartial || stages[2] != orchestrator.StageCompleted {
			t.Fatalf("unexpected stage order for %s: %v", id, stages)
		}
	}
}

func TestInvestigationRunner_StreamsSpecialistProgressToSSE(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)

	sup := orchestrator.NewSupervisor(orchestrator.SupervisorConfig{
		PerSpecialistTimeout: 2 * time.Second,
		MaxConcurrent:        3,
	})

	specs := []specialists.Specialist{
		specialists.NewTelemetrySpecialist(specialists.DefaultTelemetryConfig()),
		specialists.NewLogsSpecialist(specialists.DefaultLogsConfig()),
		specialists.NewRunbookSpecialist(specialists.DefaultRunbookConfig()),
	}

	provider := &stubInputProvider{
		bundle: &inputs.InputBundle{
			IssueKey:    "INC-42",
			Service:     "checkout-api",
			Deployment:  "release-2.8.1",
			DeployedAt:  time.Date(2026, 12, 1, 9, 12, 0, 0, time.UTC),
			Attachments: map[string][]byte{},
		},
	}

	runner := orchestrator.NewInvestigationRunner(store, sup, specs, nil, provider)
	handler.SetStreamRunner(runner.Run)

	reqBody := map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      "req-sse-1",
		"method":  "SendStreamingMessage",
		"params": map[string]interface{}{
			"message": map[string]interface{}{
				"messageId": "msg-sse-1",
				"role":      "ROLE_USER",
				"parts": []map[string]interface{}{
					{"text": "Investigate INC-42"},
				},
			},
		},
	}
	raw, _ := json.Marshal(reqBody)

	req := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}

	body := rec.Body.String()
	requiredSubstrings := []string{
		a2a.TaskStateSubmitted,
		a2a.TaskStateWorking,
		"[started] Specialist telemetry-specialist",
		"[started] Specialist logs-specialist",
		"[started] Specialist runbook-specialist",
		"[partial] Specialist",
		"[completed] Specialist telemetry-specialist",
		"[completed] Specialist logs-specialist",
		"[completed] Specialist runbook-specialist",
		`"artifactUpdate"`,
		a2a.TaskStateCompleted,
	}
	for _, sub := range requiredSubstrings {
		if !strings.Contains(body, sub) {
			t.Errorf("SSE stream missing expected substring %q\nStream body:\n%s", sub, body)
		}
	}
}
