package correlation_test

import (
	"testing"
	"time"

	"quorum/agent/internal/correlation"
	"quorum/agent/internal/evidence"
	"quorum/agent/internal/specialists"
)

func TestCorrelationEngine_RulesR1ToR6(t *testing.T) {
	deployedAt := time.Date(2026, 12, 1, 9, 12, 0, 0, time.UTC)
	eng := correlation.NewEngine(correlation.Config{OnsetTolerance: 10 * time.Minute})

	telSupported := specialists.Result{
		SpecialistID: "telemetry-specialist",
		Role:         specialists.RoleTelemetry,
		Health:       specialists.HealthSucceeded,
		Findings: []specialists.Finding{
			{
				ID:         "ev-tel-001",
				Role:       specialists.RoleTelemetry,
				Claim:      "Error rate jumped 19.8x after deploy",
				Support:    specialists.SupportSupported,
				ObservedAt: deployedAt.Add(1 * time.Minute),
			},
		},
	}
	logsSupported := specialists.Result{
		SpecialistID: "logs-specialist",
		Role:         specialists.RoleLogs,
		Health:       specialists.HealthSucceeded,
		Findings: []specialists.Finding{
			{
				ID:         "ev-logs-001",
				Role:       specialists.RoleLogs,
				Claim:      "New post-deploy db pool signature (83%)",
				Support:    specialists.SupportSupported,
				ObservedAt: deployedAt.Add(1 * time.Minute),
			},
		},
	}
	runbookOK := specialists.Result{
		SpecialistID: "runbook-specialist",
		Role:         specialists.RoleRunbook,
		Health:       specialists.HealthSucceeded,
		Findings: []specialists.Finding{
			{
				ID:         "ev-runbook-001",
				Role:       specialists.RoleRunbook,
				Claim:      "Runbook applicable",
				Support:    specialists.SupportNotApplicable,
				ObservedAt: deployedAt.Add(2 * time.Minute),
			},
		},
	}

	t.Run("R1+R2+R3+R4 positive: agreeing telemetry and logs yield supported", func(t *testing.T) {
		diag := eng.Correlate(deployedAt, []specialists.Result{telSupported, logsSupported, runbookOK})
		if diag.Hypothesis != evidence.HypothesisDeployRegression {
			t.Fatalf("unexpected hypothesis: %s", diag.Hypothesis)
		}
		if diag.Support != correlation.SupportSupported {
			t.Fatalf("expected SupportSupported, got %s (%s)", diag.Support, diag.Summary)
		}
		if len(diag.Conflicts) != 0 {
			t.Fatalf("expected 0 conflicts, got %+v", diag.Conflicts)
		}
		if len(diag.EvidenceIDs) != 2 {
			t.Fatalf("expected 2 diagnostic evidence IDs (runbook excluded), got %v", diag.EvidenceIDs)
		}
	})

	t.Run("R1 negative: telemetry pre-deploy contradiction caps support at plausible even if logs support", func(t *testing.T) {
		telContradict := specialists.Result{
			SpecialistID: "telemetry-specialist",
			Role:         specialists.RoleTelemetry,
			Health:       specialists.HealthSucceeded,
			Findings: []specialists.Finding{
				{
					ID:         "ev-tel-contra",
					Role:       specialists.RoleTelemetry,
					Claim:      "Error rate elevated before deployment",
					Support:    specialists.SupportContradicted,
					ObservedAt: deployedAt.Add(-5 * time.Minute),
				},
			},
		}
		diag := eng.Correlate(deployedAt, []specialists.Result{telContradict, logsSupported})
		if diag.Support != correlation.SupportPlausible {
			t.Fatalf("expected SupportPlausible on contradiction, got %s", diag.Support)
		}
		if len(diag.Conflicts) != 1 || diag.Conflicts[0].Code != "DIAGNOSTIC_CONTRADICTION" {
			t.Fatalf("expected DIAGNOSTIC_CONTRADICTION conflict, got %+v", diag.Conflicts)
		}
	})

	t.Run("R2 edge case: logs inconclusive drops support to plausible", func(t *testing.T) {
		logsInconclusive := specialists.Result{
			SpecialistID: "logs-specialist",
			Role:         specialists.RoleLogs,
			Health:       specialists.HealthSucceeded,
			Unknowns:     []string{"all error signatures pre-existing"},
		}
		diag := eng.Correlate(deployedAt, []specialists.Result{telSupported, logsInconclusive})
		if diag.Support != correlation.SupportPlausible {
			t.Fatalf("expected SupportPlausible when logs inconclusive, got %s", diag.Support)
		}
		if len(diag.MissingEvidence) == 0 {
			t.Fatalf("expected MissingEvidence populated")
		}
	})

	t.Run("R3 negative: telemetry and logs onset differ beyond tolerance triggers conflict and caps at plausible", func(t *testing.T) {
		logsLate := specialists.Result{
			SpecialistID: "logs-specialist",
			Role:         specialists.RoleLogs,
			Health:       specialists.HealthSucceeded,
			Findings: []specialists.Finding{
				{
					ID:         "ev-logs-late",
					Role:       specialists.RoleLogs,
					Claim:      "New signature appeared 25m later",
					Support:    specialists.SupportSupported,
					ObservedAt: deployedAt.Add(26 * time.Minute),
				},
			},
		}
		diag := eng.Correlate(deployedAt, []specialists.Result{telSupported, logsLate})
		if diag.Support != correlation.SupportPlausible {
			t.Fatalf("expected SupportPlausible on R3 time conflict, got %s", diag.Support)
		}
		if len(diag.Conflicts) != 1 || diag.Conflicts[0].Code != "CROSS_SIGNAL_TIME_CONFLICT" {
			t.Fatalf("expected CROSS_SIGNAL_TIME_CONFLICT, got %+v", diag.Conflicts)
		}
	})

	t.Run("R3 edge case: exact tolerance boundary is accepted", func(t *testing.T) {
		logsBoundary := specialists.Result{
			SpecialistID: "logs-specialist",
			Role:         specialists.RoleLogs,
			Health:       specialists.HealthSucceeded,
			Findings: []specialists.Finding{
				{
					ID:         "ev-logs-bound",
					Role:       specialists.RoleLogs,
					Claim:      "New signature exactly at 10m tolerance",
					Support:    specialists.SupportSupported,
					ObservedAt: deployedAt.Add(11 * time.Minute), // tel is +1m -> delta = 10m
				},
			},
		}
		diag := eng.Correlate(deployedAt, []specialists.Result{telSupported, logsBoundary})
		if diag.Support != correlation.SupportSupported {
			t.Fatalf("expected SupportSupported at exact tolerance boundary, got %s (%+v)", diag.Support, diag.Conflicts)
		}
	})

	t.Run("R5 negative: both diagnostic specialists failed yields unknown", func(t *testing.T) {
		telFail := specialists.Result{SpecialistID: "telemetry-specialist", Role: specialists.RoleTelemetry, Health: specialists.HealthTimedOut}
		logsFail := specialists.Result{SpecialistID: "logs-specialist", Role: specialists.RoleLogs, Health: specialists.HealthPanicked}

		diag := eng.Correlate(deployedAt, []specialists.Result{telFail, logsFail, runbookOK})
		if diag.Support != correlation.SupportUnknown {
			t.Fatalf("expected SupportUnknown when both diagnostic specialists fail, got %s", diag.Support)
		}
	})

	t.Run("R6 invariant: runbook failure never lowers supported diagnosis and runbook support never elevates unknown", func(t *testing.T) {
		runbookFailed := specialists.Result{
			SpecialistID: "runbook-specialist",
			Role:         specialists.RoleRunbook,
			Health:       specialists.HealthFailed,
			Error:        "runbook missing",
		}
		diagSupported := eng.Correlate(deployedAt, []specialists.Result{telSupported, logsSupported, runbookFailed})
		if diagSupported.Support != correlation.SupportSupported {
			t.Fatalf("runbook failure must not lower diagnostic support; got %s", diagSupported.Support)
		}

		// Even if an adversarial runbook result claimed SupportSupported, R6 must ignore it
		runbookRogue := specialists.Result{
			SpecialistID: "runbook-specialist",
			Role:         specialists.RoleRunbook,
			Health:       specialists.HealthSucceeded,
			Findings: []specialists.Finding{
				{ID: "rogue", Role: specialists.RoleRunbook, Support: specialists.SupportSupported, ObservedAt: deployedAt},
			},
		}
		diagUnknown := eng.Correlate(deployedAt, []specialists.Result{runbookRogue})
		if diagUnknown.Support != correlation.SupportUnknown {
			t.Fatalf("runbook must never elevate cause support; got %s", diagUnknown.Support)
		}
	})
}
