package remediation_test

import (
	"testing"
	"time"

	"quorum/agent/internal/correlation"
	"quorum/agent/internal/remediation"
	"quorum/agent/internal/specialists"
)

func TestBuildProposal_P304(t *testing.T) {
	now := time.Date(2026, 12, 1, 9, 20, 0, 0, time.UTC)

	supportedDiag := correlation.Diagnosis{
		Hypothesis:  "H-deploy-associated-regression",
		Support:     correlation.SupportSupported,
		EvidenceIDs: []string{"ev-telemetry-001", "ev-logs-001"},
	}

	healthyRunbookRes := specialists.Result{
		SpecialistID: "runbook-specialist",
		Role:         specialists.RoleRunbook,
		Health:       specialists.HealthSucceeded,
	}

	eligibleAssessment := specialists.RunbookAssessment{
		Found:          true,
		Complete:       true,
		Applicable:     true,
		Tested:         false,
		AppliesTo:      "checkout-api",
		ActionName:     "rollback",
		ActionAllowed:  true,
		ProcedureSteps: []string{"Freeze rollouts", "Revert to release-2.8.0", "Monitor recovery"},
		Verification:   []string{"Error rate < 0.5%"},
		Limitations:    []string{"Simulated environment only"},
		Preconditions: []specialists.PrerequisiteResult{
			{
				ID:         "db-compatibility-check",
				Class:      specialists.PrereqClassBlocking,
				Status:     specialists.PrereqStatusSatisfied,
				Source:     "checks.json",
				Locator:    "checks[0]",
				ObservedAt: now,
			},
			{
				ID:     "notify-db-owner-notice",
				Class:  specialists.PrereqClassAdvisory,
				Status: specialists.PrereqStatusUnknown,
			},
		},
	}

	t.Run("eligible when all 5 gates pass and surfaces unknown advisory ack", func(t *testing.T) {
		p1 := remediation.BuildProposal("checkout-api", "release-2.8.1", supportedDiag, healthyRunbookRes, eligibleAssessment)
		p2 := remediation.BuildProposal("checkout-api", "release-2.8.1", supportedDiag, healthyRunbookRes, eligibleAssessment)

		if p1.Status != remediation.StatusEligible {
			t.Fatalf("expected StatusEligible, got %s (reasons=%v)", p1.Status, p1.BlockingReasons)
		}
		if p1.ProposalHash == "" || p1.ProposalHash != p2.ProposalHash {
			t.Fatalf("expected deterministic non-empty ProposalHash, got %q vs %q", p1.ProposalHash, p2.ProposalHash)
		}
		if len(p1.AdvisoryAckRequired) != 1 || p1.AdvisoryAckRequired[0] != "notify-db-owner-notice" {
			t.Fatalf("expected advisory ack for notify-db-owner-notice, got %v", p1.AdvisoryAckRequired)
		}
		if p1.Environment != "simulated" || p1.Action != "rollback" {
			t.Fatalf("unexpected environment/action: %+v", p1)
		}
	})

	t.Run("blocked on plausible or unknown diagnosis", func(t *testing.T) {
		for _, level := range []correlation.SupportLevel{correlation.SupportPlausible, correlation.SupportUnknown} {
			diag := supportedDiag
			diag.Support = level
			p := remediation.BuildProposal("checkout-api", "release-2.8.1", diag, healthyRunbookRes, eligibleAssessment)
			if p.Status != remediation.StatusBlocked || p.ProposalHash != "" {
				t.Fatalf("expected StatusBlocked with empty hash for %s, got %+v", level, p)
			}
		}
	})

	t.Run("blocked on failed runbook assessor", func(t *testing.T) {
		failedRunbook := healthyRunbookRes
		failedRunbook.Health = specialists.HealthPanicked
		p := remediation.BuildProposal("checkout-api", "release-2.8.1", supportedDiag, failedRunbook, eligibleAssessment)
		if p.Status != remediation.StatusBlocked || len(p.BlockingReasons) == 0 {
			t.Fatalf("expected StatusBlocked on failed assessor, got %+v", p)
		}
	})

	t.Run("blocked on unknown or unsatisfied blocking prerequisite", func(t *testing.T) {
		for _, st := range []string{specialists.PrereqStatusUnknown, specialists.PrereqStatusUnsatisfied} {
			ass := eligibleAssessment
			ass.Preconditions = []specialists.PrerequisiteResult{
				{
					ID:     "db-compatibility-check",
					Class:  specialists.PrereqClassBlocking,
					Status: st,
				},
			}
			p := remediation.BuildProposal("checkout-api", "release-2.8.1", supportedDiag, healthyRunbookRes, ass)
			if p.Status != remediation.StatusBlocked || p.ProposalHash != "" {
				t.Fatalf("expected StatusBlocked for blocking check status=%s, got %+v", st, p)
			}
		}
	})

	t.Run("blocked when action is not in simulation allow-list", func(t *testing.T) {
		ass := eligibleAssessment
		ass.ActionAllowed = false
		ass.ActionName = "drop-database"
		p := remediation.BuildProposal("checkout-api", "release-2.8.1", supportedDiag, healthyRunbookRes, ass)
		if p.Status != remediation.StatusBlocked || p.ProposalHash != "" {
			t.Fatalf("expected StatusBlocked for non-allowlisted action, got %+v", p)
		}
	})
}
