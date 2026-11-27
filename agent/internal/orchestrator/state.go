// Package orchestrator implements task lifecycle coordination, deterministic state
// transitions, specialist supervision, and fault-isolated parallel dispatch for Quorum.
//
// This file (state.go) provides the central task state machine per docs/01-ARCHITECTURE.md
// Section 6. Every task state change is validated against the allowed transition graph
// and atomically records an immutable audit event in the backing store.
package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"quorum/agent/internal/a2a"
	"quorum/agent/internal/store"
)

var (
	// ErrInvalidTransition is returned when a requested state change violates the
	// allowed A2A task lifecycle graph (e.g. mutating a terminal task or skipping WORKING).
	ErrInvalidTransition = errors.New("invalid task state transition")

	// ErrUnknownState is returned when either the source or target state is not a
	// recognized Quorum A2A lifecycle state.
	ErrUnknownState = errors.New("unknown task state")
)

// AllStates lists every valid A2A task lifecycle state supported by Quorum.
// TASK_STATE_UNKNOWN is intentionally excluded per architecture rules.
var AllStates = []string{
	a2a.TaskStateSubmitted,
	a2a.TaskStateWorking,
	a2a.TaskStateInputRequired,
	a2a.TaskStateCompleted,
	a2a.TaskStateFailed,
	a2a.TaskStateCanceled,
	a2a.TaskStateRejected,
}

// allowedTransitions defines the strict directed graph of valid state changes.
// Terminal states (COMPLETED, FAILED, CANCELED, REJECTED) have no outgoing transitions.
var allowedTransitions = map[string]map[string]bool{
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

// IsValidState returns true if state is one of the recognized Quorum A2A states.
func IsValidState(state string) bool {
	_, ok := allowedTransitions[state]
	return ok
}

// CanTransition returns true if transitioning from fromState to toState is permitted
// by the Quorum state machine specification.
func CanTransition(fromState, toState string) bool {
	targets, ok := allowedTransitions[fromState]
	if !ok {
		return false
	}
	return targets[toState]
}

// ValidateTransition checks whether a transition from fromState to toState is legal,
// returning ErrUnknownState or ErrInvalidTransition on failure.
func ValidateTransition(fromState, toState string) error {
	if !IsValidState(fromState) {
		return fmt.Errorf("%w: source state %q", ErrUnknownState, fromState)
	}
	if !IsValidState(toState) {
		return fmt.Errorf("%w: target state %q", ErrUnknownState, toState)
	}
	if !CanTransition(fromState, toState) {
		return fmt.Errorf("%w: %s -> %s", ErrInvalidTransition, fromState, toState)
	}
	return nil
}

// StateMachine enforces valid task lifecycle transitions and records an immutable
// audit trail entry for every accepted transition.
type StateMachine struct {
	store store.Store
}

// NewStateMachine constructs a central StateMachine backed by the provided Store.
func NewStateMachine(s store.Store) *StateMachine {
	return &StateMachine{store: s}
}

// TransitionScoped enforces both tenant/user ownership and state transition validity.
func (sm *StateMachine) TransitionScoped(
	ctx context.Context,
	scope store.Scope,
	taskID string,
	targetState string,
	actorID string,
	msg *a2a.Message,
	details map[string]interface{},
) (*store.TaskRecord, error) {
	if sm.store == nil {
		return nil, errors.New("state machine store is nil")
	}
	if _, err := sm.store.GetTaskScoped(ctx, scope, taskID); err != nil {
		return nil, err
	}
	return sm.Transition(ctx, taskID, targetState, actorID, msg, details)
}

// Transition validates a state change for taskID, updates the task in the store,
// and appends a STATE_TRANSITION audit record scoped to the task's tenant and owner.
// Invalid transitions are rejected without modifying stored state or appending an audit entry.
func (sm *StateMachine) Transition(
	ctx context.Context,
	taskID string,
	targetState string,
	actorID string,
	msg *a2a.Message,
	details map[string]interface{},
) (*store.TaskRecord, error) {
	if sm.store == nil {
		return nil, errors.New("state machine store is nil")
	}

	current, err := sm.store.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}

	if err := ValidateTransition(current.State, targetState); err != nil {
		// Log transition rejection with IDs only; never log raw message payloads or tokens.
		log.Printf("[STATE REJECTED] task=%s context=%s from=%s to=%s err=%v",
			current.ID, current.ContextID, current.State, targetState, err)
		return nil, err
	}

	updated, err := sm.store.UpdateTaskStatus(ctx, taskID, targetState, msg)
	if err != nil {
		return nil, fmt.Errorf("update task status failed: %w", err)
	}

	auditDetails := make(map[string]interface{}, len(details)+2)
	for k, v := range details {
		auditDetails[k] = v
	}
	auditDetails["fromState"] = current.State
	auditDetails["toState"] = targetState

	audit := &store.AuditRecord{
		ID:             fmt.Sprintf("audit-%s", a2a.NewUUID()),
		InstallationID: current.InstallationID,
		CloudID:        current.CloudID,
		UserAccountID:  current.UserAccountID,
		ContextID:      current.ContextID,
		TaskID:         current.ID,
		EventType:      "STATE_TRANSITION",
		ActorID:        actorID,
		Details:        auditDetails,
		CreatedAt:      time.Now().UTC(),
	}

	if err := sm.store.AppendAudit(ctx, audit); err != nil {
		return nil, fmt.Errorf("append transition audit failed: %w", err)
	}

	return updated, nil
}
