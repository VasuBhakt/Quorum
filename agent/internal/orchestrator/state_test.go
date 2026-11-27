package orchestrator_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"quorum/agent/internal/a2a"
	"quorum/agent/internal/orchestrator"
	"quorum/agent/internal/store"
)

// TestValidateTransition_ExhaustiveMatrix verifies every single (from, to) pair
// across all 7 valid Quorum states, confirming every allowed and every forbidden transition.
func TestValidateTransition_ExhaustiveMatrix(t *testing.T) {
	expectedAllowed := map[string]map[string]bool{
		a2a.TaskStateSubmitted: {
			a2a.TaskStateWorking:  true,
			a2a.TaskStateFailed:   true,
			a2a.TaskStateCanceled: true,
			a2a.TaskStateRejected: true,
		},
		a2a.TaskStateWorking: {
			a2a.TaskStateInputRequired: true,
			a2a.TaskStateCompleted:     true,
			a2a.TaskStateFailed:        true,
			a2a.TaskStateCanceled:      true,
		},
		a2a.TaskStateInputRequired: {
			a2a.TaskStateWorking:   true,
			a2a.TaskStateCompleted: true,
			a2a.TaskStateFailed:    true,
			a2a.TaskStateCanceled:  true,
			a2a.TaskStateRejected:  true,
		},
		a2a.TaskStateCompleted: {},
		a2a.TaskStateFailed:    {},
		a2a.TaskStateCanceled:  {},
		a2a.TaskStateRejected:  {},
	}

	for _, from := range orchestrator.AllStates {
		for _, to := range orchestrator.AllStates {
			allow := expectedAllowed[from][to]
			name := fmt.Sprintf("%s->%s/allowed=%v", from, to, allow)

			t.Run(name, func(t *testing.T) {
				err := orchestrator.ValidateTransition(from, to)
				if allow {
					if err != nil {
						t.Fatalf("expected transition %s -> %s to be allowed, got err: %v", from, to, err)
					}
					if !orchestrator.CanTransition(from, to) {
						t.Fatalf("CanTransition(%s, %s) returned false, expected true", from, to)
					}
				} else {
					if !errors.Is(err, orchestrator.ErrInvalidTransition) {
						t.Fatalf("expected ErrInvalidTransition for %s -> %s, got: %v", from, to, err)
					}
					if orchestrator.CanTransition(from, to) {
						t.Fatalf("CanTransition(%s, %s) returned true, expected false", from, to)
					}
				}
			})
		}
	}
}

func TestValidateTransition_UnknownStates(t *testing.T) {
	cases := []struct {
		name string
		from string
		to   string
	}{
		{"unknown source", "TASK_STATE_UNKNOWN", a2a.TaskStateWorking},
		{"unknown target", a2a.TaskStateSubmitted, "TASK_STATE_UNKNOWN"},
		{"empty source", "", a2a.TaskStateWorking},
		{"empty target", a2a.TaskStateSubmitted, ""},
		{"arbitrary bogus state", "RUNNING", a2a.TaskStateCompleted},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := orchestrator.ValidateTransition(tc.from, tc.to)
			if !errors.Is(err, orchestrator.ErrUnknownState) {
				t.Fatalf("expected ErrUnknownState for (%q -> %q), got: %v", tc.from, tc.to, err)
			}
			if orchestrator.CanTransition(tc.from, tc.to) {
				t.Fatalf("CanTransition(%q, %q) should return false", tc.from, tc.to)
			}
		})
	}
}

func TestStateMachine_TransitionAndAudit(t *testing.T) {
	ctx := context.Background()
	memStore := store.NewMemoryStore()
	defer memStore.Close()

	sm := orchestrator.NewStateMachine(memStore)

	// Seed task in SUBMITTED
	task := &store.TaskRecord{
		ID:             "task-sm-1",
		ContextID:      "ctx-sm-1",
		InstallationID: "inst-1",
		CloudID:        "cloud-1",
		UserAccountID:  "user-owner",
		State:          a2a.TaskStateSubmitted,
	}
	if err := memStore.SaveTask(ctx, task); err != nil {
		t.Fatalf("seed SaveTask failed: %v", err)
	}

	// 1. Forbidden transition: SUBMITTED -> COMPLETED (must not mutate or append audit)
	_, err := sm.Transition(ctx, task.ID, a2a.TaskStateCompleted, "agent-quorum", nil, nil)
	if !errors.Is(err, orchestrator.ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition, got: %v", err)
	}
	gotTask, _ := memStore.GetTask(ctx, task.ID)
	if gotTask.State != a2a.TaskStateSubmitted {
		t.Fatalf("forbidden transition mutated task state to %s", gotTask.State)
	}
	audits, _ := memStore.GetAuditLog(ctx, task.ID)
	if len(audits) != 0 {
		t.Fatalf("forbidden transition should not write audit entry, got %d", len(audits))
	}

	// 2. Allowed chain: SUBMITTED -> WORKING -> INPUT_REQUIRED -> WORKING -> COMPLETED
	steps := []struct {
		target string
		actor  string
		reason string
	}{
		{a2a.TaskStateWorking, "agent-quorum", "specialists_dispatched"},
		{a2a.TaskStateInputRequired, "agent-quorum", "remediation_gate"},
		{a2a.TaskStateWorking, "user-owner", "approved_challenge"},
		{a2a.TaskStateCompleted, "agent-quorum", "simulation_done"},
	}

	for i, step := range steps {
		msg := a2a.MakeMessage("ROLE_AGENT", step.reason, task.ID, task.ContextID)
		updated, err := sm.Transition(ctx, task.ID, step.target, step.actor, msg, map[string]interface{}{"reason": step.reason})
		if err != nil {
			t.Fatalf("step %d (%s) failed: %v", i, step.target, err)
		}
		if updated.State != step.target {
			t.Fatalf("step %d expected state %s, got %s", i, step.target, updated.State)
		}
	}

	// Verify 4 audit records exist with exact provenance & state progression
	audits, err = memStore.GetAuditLog(ctx, task.ID)
	if err != nil {
		t.Fatalf("GetAuditLog failed: %v", err)
	}
	if len(audits) != 4 {
		t.Fatalf("expected 4 audit records, got %d", len(audits))
	}
	if audits[0].Details["fromState"] != a2a.TaskStateSubmitted || audits[0].Details["toState"] != a2a.TaskStateWorking {
		t.Errorf("unexpected audit[0] details: %+v", audits[0].Details)
	}
	if audits[2].ActorID != "user-owner" || audits[2].InstallationID != "inst-1" || audits[2].CloudID != "cloud-1" {
		t.Errorf("audit[2] tenancy/actor mismatch: %+v", audits[2])
	}

	// 3. Terminal immutability: COMPLETED -> WORKING must fail and leave audit count at 4
	_, err = sm.Transition(ctx, task.ID, a2a.TaskStateWorking, "user-owner", nil, nil)
	if !errors.Is(err, orchestrator.ErrInvalidTransition) {
		t.Fatalf("expected ErrInvalidTransition on terminal task, got: %v", err)
	}
	audits, _ = memStore.GetAuditLog(ctx, task.ID)
	if len(audits) != 4 {
		t.Fatalf("expected audit count to remain 4 after rejected transition, got %d", len(audits))
	}

	// 4. Missing task returns store.ErrNotFound
	_, err = sm.Transition(ctx, "missing-task", a2a.TaskStateWorking, "agent", nil, nil)
	if !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected store.ErrNotFound for missing task, got: %v", err)
	}

	// 5. TransitionScoped rejects cross-user / cross-tenant transitions without mutating state
	otherTask := &store.TaskRecord{
		ID:             "task-sm-scoped",
		ContextID:      "ctx-sm-scoped",
		InstallationID: "inst-1",
		CloudID:        "cloud-1",
		UserAccountID:  "user-alice",
		State:          a2a.TaskStateSubmitted,
	}
	_ = memStore.SaveTask(ctx, otherTask)

	bobScope := store.Scope{InstallationID: "inst-1", CloudID: "cloud-1", UserAccountID: "user-bob"}
	if _, err := sm.TransitionScoped(ctx, bobScope, otherTask.ID, a2a.TaskStateWorking, "user-bob", nil, nil); !errors.Is(err, store.ErrTenantMismatch) {
		t.Fatalf("expected ErrTenantMismatch for Bob transitioning Alice's task, got: %v", err)
	}
	aliceScope := store.Scope{InstallationID: "inst-1", CloudID: "cloud-1", UserAccountID: "user-alice"}
	if updated, err := sm.TransitionScoped(ctx, aliceScope, otherTask.ID, a2a.TaskStateWorking, "user-alice", nil, nil); err != nil || updated.State != a2a.TaskStateWorking {
		t.Fatalf("expected Alice scoped transition to succeed, got %+v (err=%v)", updated, err)
	}
}
