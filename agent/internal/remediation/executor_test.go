package remediation_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"quorum/agent/internal/remediation"
)

func TestSimulatedExecutor_P306(t *testing.T) {
	prop := remediation.Proposal{
		Status:             remediation.StatusEligible,
		ProposalHash:       "hash-exec-1",
		Environment:        "simulated",
		Service:            "checkout-api",
		Deployment:         "release-2.8.1",
		PreviousDeployment: "release-2.8.0",
		BaselineErrorRate:  0.004,
		ObservedErrorRate:  0.079,
		Action:             "rollback",
		VerificationSteps:  []string{"Error rate returns below 0.5%"},
	}

	t.Run("refuses execution without consumed approved challenge", func(t *testing.T) {
		exec := remediation.NewSimulatedExecutor()
		unconsumed := &remediation.Challenge{
			Code:         "CONFIRM-123456",
			ProposalHash: prop.ProposalHash,
			Consumed:     false,
		}
		if _, err := exec.Execute(prop, unconsumed); !errors.Is(err, remediation.ErrExecutionNotApproved) {
			t.Fatalf("expected ErrExecutionNotApproved, got %v", err)
		}
	})

	t.Run("changes sample state and produces simulated outcome with before/after and verification", func(t *testing.T) {
		exec := remediation.NewSimulatedExecutor()
		store := remediation.NewApprovalStore(15 * time.Minute)
		ch, err := store.IssueChallenge("inst-1", "cloud-1", "user-1", "ctx-1", "task-1", prop)
		if err != nil {
			t.Fatalf("IssueChallenge failed: %v", err)
		}
		approvedCh, err := store.VerifyAndConsume(remediation.VerifyRequest{
			InstallationID: "inst-1",
			CloudID:        "cloud-1",
			UserAccountID:  "user-1",
			ContextID:      "ctx-1",
			TaskID:         "task-1",
			ProposalHash:   prop.ProposalHash,
			CommandText:    "APPROVE " + ch.Code,
		})
		if err != nil {
			t.Fatalf("VerifyAndConsume failed: %v", err)
		}

		outcome, err := exec.Execute(approvedCh.Proposal, approvedCh)
		if err != nil {
			t.Fatalf("Execute failed: %v", err)
		}
		if outcome.Environment != "simulated" {
			t.Fatalf("expected simulated environment, got %s", outcome.Environment)
		}
		if outcome.Before.ActiveDeployment != "release-2.8.1" || outcome.After.ActiveDeployment != "release-2.8.0" {
			t.Fatalf("unexpected before/after deployment: %+v -> %+v", outcome.Before, outcome.After)
		}
		if len(outcome.VerificationResults) != 1 || !strings.Contains(outcome.VerificationResults[0], "SIMULATED PASS") {
			t.Fatalf("unexpected verification results: %v", outcome.VerificationResults)
		}

		cur, ok := exec.GetState("checkout-api")
		if !ok || cur.ActiveDeployment != "release-2.8.0" {
			t.Fatalf("expected updated sample state, got %+v (ok=%v)", cur, ok)
		}

		md := remediation.FormatOutcomeMarkdown(outcome)
		if !strings.Contains(md, "simulated") || !strings.Contains(md, "release-2.8.0") {
			t.Fatalf("expected simulated before/after details in markdown:\n%s", md)
		}
	})
}
