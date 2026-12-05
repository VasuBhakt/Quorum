package remediation_test

import (
	"errors"
	"testing"
	"time"

	"quorum/agent/internal/remediation"
)

func TestApprovalFlow_P305(t *testing.T) {
	eligibleProp := remediation.Proposal{
		Status:              remediation.StatusEligible,
		ProposalHash:        "hash-abc123",
		Environment:         "simulated",
		Service:             "checkout-api",
		Deployment:          "release-2.8.1",
		Action:              "rollback",
		AdvisoryAckRequired: []string{"notify-db-owner-notice"},
	}

	t.Run("refuses issuing challenge for blocked proposal (blocking prerequisite bypass)", func(t *testing.T) {
		store := remediation.NewApprovalStore(15 * time.Minute)
		blocked := remediation.Proposal{
			Status:          remediation.StatusBlocked,
			BlockingReasons: []string{"blocking_prerequisite_unsatisfied: db-compatibility-check (unknown)"},
		}
		if _, err := store.IssueChallenge("inst-1", "cloud-1", "user-1", "ctx-1", "task-1", blocked); !errors.Is(err, remediation.ErrProposalBlocked) {
			t.Fatalf("expected ErrProposalBlocked, got %v", err)
		}
	})

	t.Run("rejects plain-language chat and incorrect command syntax", func(t *testing.T) {
		store := remediation.NewApprovalStore(15 * time.Minute)
		ch, err := store.IssueChallenge("inst-1", "cloud-1", "user-1", "ctx-1", "task-1", eligibleProp)
		if err != nil {
			t.Fatalf("IssueChallenge failed: %v", err)
		}

		badInputs := []string{
			"yes please go ahead and roll it back",
			"approve " + ch.Code,
			"APPROVE",
			"APPROVE " + ch.Code + " please",
			"",
		}
		for _, txt := range badInputs {
			_, err := store.VerifyAndConsume(remediation.VerifyRequest{
				InstallationID: "inst-1",
				CloudID:        "cloud-1",
				UserAccountID:  "user-1",
				ContextID:      "ctx-1",
				TaskID:         "task-1",
				ProposalHash:   eligibleProp.ProposalHash,
				CommandText:    txt,
			})
			if !errors.Is(err, remediation.ErrInvalidCommand) {
				t.Errorf("input %q: expected ErrInvalidCommand, got %v", txt, err)
			}
		}
	})

	t.Run("requires advisory acknowledgement before APPROVE and consumes on success", func(t *testing.T) {
		store := remediation.NewApprovalStore(15 * time.Minute)
		ch, _ := store.IssueChallenge("inst-1", "cloud-1", "user-1", "ctx-1", "task-1", eligibleProp)

		// 1. APPROVE without ACK must fail with ErrMissingAdvisoryAck without consuming
		_, err := store.VerifyAndConsume(remediation.VerifyRequest{
			InstallationID: "inst-1",
			CloudID:        "cloud-1",
			UserAccountID:  "user-1",
			ContextID:      "ctx-1",
			TaskID:         "task-1",
			ProposalHash:   eligibleProp.ProposalHash,
			CommandText:    "APPROVE " + ch.Code,
		})
		if !errors.Is(err, remediation.ErrMissingAdvisoryAck) {
			t.Fatalf("expected ErrMissingAdvisoryAck, got %v", err)
		}

		// 2. APPROVE with inline ACK succeeds and consumes
		res, err := store.VerifyAndConsume(remediation.VerifyRequest{
			InstallationID: "inst-1",
			CloudID:        "cloud-1",
			UserAccountID:  "user-1",
			ContextID:      "ctx-1",
			TaskID:         "task-1",
			ProposalHash:   eligibleProp.ProposalHash,
			CommandText:    "APPROVE " + ch.Code + " ACK notify-db-owner-notice",
		})
		if err != nil {
			t.Fatalf("expected approval to succeed, got %v", err)
		}
		if !res.Consumed || res.Decision != "approved" {
			t.Fatalf("expected consumed approved challenge, got %+v", res)
		}

		// 3. Replay must be rejected
		_, err = store.VerifyAndConsume(remediation.VerifyRequest{
			InstallationID: "inst-1",
			CloudID:        "cloud-1",
			UserAccountID:  "user-1",
			ContextID:      "ctx-1",
			TaskID:         "task-1",
			ProposalHash:   eligibleProp.ProposalHash,
			CommandText:    "APPROVE " + ch.Code + " ACK notify-db-owner-notice",
		})
		if !errors.Is(err, remediation.ErrChallengeConsumed) {
			t.Fatalf("expected ErrChallengeConsumed on replay, got %v", err)
		}
	})

	t.Run("rejects wrong user, wrong tenant, wrong task, changed proposal hash, and expired challenge", func(t *testing.T) {
		store := remediation.NewApprovalStore(5 * time.Minute)
		ch, _ := store.IssueChallenge("inst-1", "cloud-1", "user-1", "ctx-1", "task-1", eligibleProp)
		validCmd := "APPROVE " + ch.Code + " ACK notify-db-owner-notice"

		// Wrong user
		if _, err := store.VerifyAndConsume(remediation.VerifyRequest{
			InstallationID: "inst-1", CloudID: "cloud-1", UserAccountID: "user-2",
			ContextID: "ctx-1", TaskID: "task-1", ProposalHash: eligibleProp.ProposalHash, CommandText: validCmd,
		}); !errors.Is(err, remediation.ErrUnauthorizedApprover) {
			t.Errorf("wrong user: expected ErrUnauthorizedApprover, got %v", err)
		}

		// Wrong tenant / installation
		if _, err := store.VerifyAndConsume(remediation.VerifyRequest{
			InstallationID: "inst-evil", CloudID: "cloud-1", UserAccountID: "user-1",
			ContextID: "ctx-1", TaskID: "task-1", ProposalHash: eligibleProp.ProposalHash, CommandText: validCmd,
		}); !errors.Is(err, remediation.ErrUnauthorizedApprover) {
			t.Errorf("wrong tenant: expected ErrUnauthorizedApprover, got %v", err)
		}

		// Wrong task
		if _, err := store.VerifyAndConsume(remediation.VerifyRequest{
			InstallationID: "inst-1", CloudID: "cloud-1", UserAccountID: "user-1",
			ContextID: "ctx-1", TaskID: "task-other", ProposalHash: eligibleProp.ProposalHash, CommandText: validCmd,
		}); !errors.Is(err, remediation.ErrChallengeNotFound) {
			t.Errorf("wrong task: expected ErrChallengeNotFound, got %v", err)
		}

		// Changed proposal hash
		if _, err := store.VerifyAndConsume(remediation.VerifyRequest{
			InstallationID: "inst-1", CloudID: "cloud-1", UserAccountID: "user-1",
			ContextID: "ctx-1", TaskID: "task-1", ProposalHash: "hash-tampered", CommandText: validCmd,
		}); !errors.Is(err, remediation.ErrProposalHashMismatch) {
			t.Errorf("changed hash: expected ErrProposalHashMismatch, got %v", err)
		}

		// Expired challenge
		if _, err := store.VerifyAndConsume(remediation.VerifyRequest{
			InstallationID: "inst-1", CloudID: "cloud-1", UserAccountID: "user-1",
			ContextID: "ctx-1", TaskID: "task-1", ProposalHash: eligibleProp.ProposalHash, CommandText: validCmd,
			Now: ch.ExpiresAt.Add(1 * time.Second),
		}); !errors.Is(err, remediation.ErrChallengeExpired) {
			t.Errorf("expired: expected ErrChallengeExpired, got %v", err)
		}
	})

	t.Run("supports REJECT command and consumes challenge", func(t *testing.T) {
		store := remediation.NewApprovalStore(15 * time.Minute)
		ch, _ := store.IssueChallenge("inst-1", "cloud-1", "user-1", "ctx-1", "task-1", eligibleProp)

		res, err := store.VerifyAndConsume(remediation.VerifyRequest{
			InstallationID: "inst-1",
			CloudID:        "cloud-1",
			UserAccountID:  "user-1",
			ContextID:      "ctx-1",
			TaskID:         "task-1",
			ProposalHash:   eligibleProp.ProposalHash,
			CommandText:    "REJECT " + ch.Code,
		})
		if err != nil {
			t.Fatalf("REJECT failed: %v", err)
		}
		if !res.Consumed || res.Decision != "rejected" {
			t.Fatalf("expected consumed rejected challenge, got %+v", res)
		}
	})
}

func TestParseCommand_FormattingAndGuards(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		wantErr bool
		action  remediation.CommandAction
		code    string
		acksLen int
	}{
		{name: "bare command", input: "APPROVE CONFIRM-352303 ACK notify-db-owner-notice", action: remediation.CommandApprove, code: "CONFIRM-352303", acksLen: 1},
		{name: "wrapping backticks", input: "`APPROVE CONFIRM-352303 ACK notify-db-owner-notice`", action: remediation.CommandApprove, code: "CONFIRM-352303", acksLen: 1},
		{name: "nbsp and zero-width chars", input: "APPROVE\u00a0CONFIRM-352303\u200b ACK\u00a0notify-db-owner-notice\ufeff", action: remediation.CommandApprove, code: "CONFIRM-352303", acksLen: 1},
		{name: "leading @Quorum mention", input: "@Quorum APPROVE CONFIRM-352303 ACK notify-db-owner-notice", action: remediation.CommandApprove, code: "CONFIRM-352303", acksLen: 1},
		{name: "reject plain prose prefix", input: "please APPROVE CONFIRM-352303 ACK notify-db-owner-notice", wantErr: true},
		{name: "reject natural language", input: "yes go ahead and rollback", wantErr: true},
		{name: "reject trailing prose", input: "APPROVE CONFIRM-352303 please", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			parsed, err := remediation.ParseCommand(tc.input)
			if tc.wantErr {
				if !errors.Is(err, remediation.ErrInvalidCommand) {
					t.Fatalf("expected ErrInvalidCommand for %q, got %v", tc.input, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error for %q: %v", tc.input, err)
			}
			if parsed.Action != tc.action || parsed.Code != tc.code || len(parsed.AckIDs) != tc.acksLen {
				t.Fatalf("unexpected parsed result for %q: %+v", tc.input, parsed)
			}
		})
	}
}
