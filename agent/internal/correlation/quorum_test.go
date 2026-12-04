package correlation_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"quorum/agent/internal/correlation"
	"quorum/agent/internal/orchestrator"
	"quorum/agent/internal/specialists"
)

const p302MetricsCSV = `timestamp,service,error_rate,p95_ms,version
2026-12-01T09:05:00Z,checkout-api,0.004,118,release-2.8.0
2026-12-01T09:06:00Z,checkout-api,0.004,121,release-2.8.0
2026-12-01T09:07:00Z,checkout-api,0.005,124,release-2.8.0
2026-12-01T09:08:00Z,checkout-api,0.004,119,release-2.8.0
2026-12-01T09:09:00Z,checkout-api,0.004,120,release-2.8.0
2026-12-01T09:13:00Z,checkout-api,0.068,425,release-2.8.1
2026-12-01T09:14:00Z,checkout-api,0.079,455,release-2.8.1
2026-12-01T09:15:00Z,checkout-api,0.083,470,release-2.8.1
2026-12-01T09:16:00Z,checkout-api,0.077,448,release-2.8.1
2026-12-01T09:17:00Z,checkout-api,0.081,462,release-2.8.1
`

const p302LogsJSONL = `{"timestamp":"2026-12-01T09:06:00Z","level":"info","service":"checkout-api","message":"health ok"}
{"timestamp":"2026-12-01T09:13:00Z","level":"error","service":"checkout-api","message":"db pool exhausted req=11111111-1111-1111-1111-111111111111"}
{"timestamp":"2026-12-01T09:14:00Z","level":"error","service":"checkout-api","message":"db pool exhausted req=22222222-2222-2222-2222-222222222222"}
{"timestamp":"2026-12-01T09:15:00Z","level":"error","service":"checkout-api","message":"db pool exhausted req=33333333-3333-3333-3333-333333333333"}
{"timestamp":"2026-12-01T09:16:00Z","level":"error","service":"checkout-api","message":"db pool exhausted req=44444444-4444-4444-4444-444444444444"}
{"timestamp":"2026-12-01T09:17:00Z","level":"error","service":"checkout-api","message":"db pool exhausted req=55555555-5555-5555-5555-555555555555"}
`

const p302RunbookMD = `# Checkout API Rollback
Applies to: checkout-api
## Symptoms
- Elevated 5xx rate
## Diagnosis
1. Check metrics and logs
## Rollback
1. Revert checkout-api to release-2.8.0
## Preconditions
- ` + "`db-compatibility-check`" + `: Schema compatible
## Verification
- Confirm error_rate < 1%
## Limitations
- Simulated only
`

const p302ChecksJSON = `{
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

func TestQuorumAndConflictHandling_P302_P303(t *testing.T) {
	deployedAt := time.Date(2026, 12, 1, 9, 12, 0, 0, time.UTC)
	sup := orchestrator.NewSupervisor(orchestrator.SupervisorConfig{
		PerSpecialistTimeout: 500 * time.Millisecond,
		MaxConcurrent:        3,
	})
	eng := correlation.NewEngine(correlation.Config{OnsetTolerance: 10 * time.Minute})

	baseInput := specialists.Input{
		TaskID:     "t-quorum",
		ContextID:  "ctx-quorum",
		Service:    "checkout-api",
		Deployment: "release-2.8.1",
		DeployedAt: deployedAt,
		Attachments: map[string][]byte{
			"metrics.csv": []byte(p302MetricsCSV),
			"logs.jsonl":  []byte(p302LogsJSONL),
			"runbook.md":  []byte(p302RunbookMD),
			"checks.json": []byte(p302ChecksJSON),
		},
	}

	t.Run("supported: both diagnostic specialists agree and Diagnosis object is complete", func(t *testing.T) {
		specs := []specialists.Specialist{
			specialists.NewTelemetrySpecialist(specialists.DefaultTelemetryConfig()),
			specialists.NewLogsSpecialist(specialists.DefaultLogsConfig()),
			specialists.NewRunbookSpecialist(specialists.DefaultRunbookConfig()),
		}
		report := sup.Run(context.Background(), baseInput, specs)
		diag := eng.Correlate(deployedAt, report.OrderedResults)

		if diag.Hypothesis != "H-deploy-associated-regression" {
			t.Fatalf("unexpected hypothesis: %s", diag.Hypothesis)
		}
		if diag.Support != correlation.SupportSupported {
			t.Fatalf("expected SupportSupported, got %s", diag.Support)
		}
		if len(diag.EvidenceIDs) != 2 || len(diag.Conflicts) != 0 || len(diag.MissingEvidence) != 0 {
			t.Fatalf("unexpected diagnosis fields: %+v", diag)
		}

		// Verify Diagnosis serializes cleanly with all P3-03 fields
		raw, err := json.Marshal(diag)
		if err != nil {
			t.Fatalf("json.Marshal(diag) failed: %v", err)
		}
		if len(raw) == 0 {
			t.Fatal("expected non-empty serialized Diagnosis")
		}
	})

	t.Run("plausible on diagnostic-specialist crash: support drops to plausible", func(t *testing.T) {
		specs := []specialists.Specialist{
			specialists.NewTelemetrySpecialist(specialists.DefaultTelemetryConfig()),
			specialists.WrapWithFault(specialists.NewLogsSpecialist(specialists.DefaultLogsConfig()), specialists.FaultCrash, 0),
			specialists.NewRunbookSpecialist(specialists.DefaultRunbookConfig()),
		}
		report := sup.Run(context.Background(), baseInput, specs)
		diag := eng.Correlate(deployedAt, report.OrderedResults)

		if diag.Support != correlation.SupportPlausible {
			t.Fatalf("expected SupportPlausible when logs crashes, got %s", diag.Support)
		}
		if len(diag.MissingEvidence) == 0 {
			t.Fatalf("expected MissingEvidence to record logs failure")
		}
	})

	t.Run("unknown when both diagnostic specialists fail or lack data", func(t *testing.T) {
		specs := []specialists.Specialist{
			specialists.WrapWithFault(specialists.NewTelemetrySpecialist(specialists.DefaultTelemetryConfig()), specialists.FaultHang, 0),
			specialists.WrapWithFault(specialists.NewLogsSpecialist(specialists.DefaultLogsConfig()), specialists.FaultCrash, 0),
			specialists.NewRunbookSpecialist(specialists.DefaultRunbookConfig()),
		}
		report := sup.Run(context.Background(), baseInput, specs)
		diag := eng.Correlate(deployedAt, report.OrderedResults)

		if diag.Support != correlation.SupportUnknown {
			t.Fatalf("expected SupportUnknown when both diagnostic specialists fail, got %s", diag.Support)
		}
		if len(diag.MissingEvidence) < 2 {
			t.Fatalf("expected MissingEvidence for both failed specialists, got %v", diag.MissingEvidence)
		}
	})

	t.Run("deliberate telemetry/logs timing conflict drops support to plausible and records conflict", func(t *testing.T) {
		// Logs errors start 35m after telemetry onset (exceeding 10m tolerance)
		lateLogs := `{"timestamp":"2026-12-01T09:06:00Z","level":"info","service":"checkout-api","message":"health ok"}
{"timestamp":"2026-12-01T09:48:00Z","level":"error","service":"checkout-api","message":"unrelated worker timeout id=1"}
{"timestamp":"2026-12-01T09:49:00Z","level":"error","service":"checkout-api","message":"unrelated worker timeout id=2"}
{"timestamp":"2026-12-01T09:50:00Z","level":"error","service":"checkout-api","message":"unrelated worker timeout id=3"}
{"timestamp":"2026-12-01T09:51:00Z","level":"error","service":"checkout-api","message":"unrelated worker timeout id=4"}
{"timestamp":"2026-12-01T09:52:00Z","level":"error","service":"checkout-api","message":"unrelated worker timeout id=5"}
`
		conflictInput := baseInput
		conflictInput.Attachments = map[string][]byte{
			"metrics.csv": []byte(p302MetricsCSV),
			"logs.jsonl":  []byte(lateLogs),
		}
		specs := []specialists.Specialist{
			specialists.NewTelemetrySpecialist(specialists.DefaultTelemetryConfig()),
			specialists.NewLogsSpecialist(specialists.DefaultLogsConfig()),
		}
		report := sup.Run(context.Background(), conflictInput, specs)
		diag := eng.Correlate(deployedAt, report.OrderedResults)

		if diag.Support != correlation.SupportPlausible {
			t.Fatalf("expected SupportPlausible on deliberate timing conflict, got %s", diag.Support)
		}
		if len(diag.Conflicts) != 1 || diag.Conflicts[0].Code != "CROSS_SIGNAL_TIME_CONFLICT" {
			t.Fatalf("expected CROSS_SIGNAL_TIME_CONFLICT, got %+v", diag.Conflicts)
		}
	})

	t.Run("runbook-assessor failure keeps diagnosis supported while refusing remediation", func(t *testing.T) {
		specs := []specialists.Specialist{
			specialists.NewTelemetrySpecialist(specialists.DefaultTelemetryConfig()),
			specialists.NewLogsSpecialist(specialists.DefaultLogsConfig()),
			specialists.WrapWithFault(specialists.NewRunbookSpecialist(specialists.DefaultRunbookConfig()), specialists.FaultCrash, 0),
		}
		report := sup.Run(context.Background(), baseInput, specs)
		diag := eng.Correlate(deployedAt, report.OrderedResults)

		// Diagnosis MUST remain supported even though runbook panicked
		if diag.Support != correlation.SupportSupported {
			t.Fatalf("expected Diagnosis to remain SupportSupported on runbook failure, got %s", diag.Support)
		}
		rbRes := report.ResultsByID["runbook-specialist"]
		if rbRes.Health == specialists.HealthSucceeded {
			t.Fatalf("expected runbook-specialist failure health, got %s", rbRes.Health)
		}

		// Remediation cannot proceed when runbook.md is absent or assessor failed
		noRunbookInput := baseInput
		noRunbookInput.Attachments = map[string][]byte{
			"metrics.csv": []byte(p302MetricsCSV),
			"logs.jsonl":  []byte(p302LogsJSONL),
		}
		rbSpec := specialists.NewRunbookSpecialist(specialists.DefaultRunbookConfig())
		assessment, _, err := rbSpec.Assess(context.Background(), noRunbookInput)
		if err != nil {
			t.Fatalf("Assess failed: %v", err)
		}
		if assessment.Applicable || len(assessment.BlockingReasons) == 0 {
			t.Fatalf("expected remediation refused when runbook is absent, got %+v", assessment)
		}
	})
}
