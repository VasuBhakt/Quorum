// Package orchestrator implements task lifecycle coordination, deterministic state
// transitions, specialist supervision, and fault-isolated parallel dispatch for Quorum.
//
// This file (audit.go) defines the append-only AuditSink contract and canonical audit
// event types (P3-07) covering assignment, specialist dispatch, each finding, diagnosis,
// proposal, approver identity, simulated action, and final outcome.
package orchestrator

import (
	"context"
	"sync"
	"time"
)

// Canonical P3-07 audit event types.
const (
	AuditEventAssignment = "assignment"
	AuditEventDispatch   = "dispatch"
	AuditEventFinding    = "finding"
	AuditEventDiagnosis  = "diagnosis"
	AuditEventProposal   = "proposal"
	AuditEventApproval   = "approval"
	AuditEventRejection  = "rejection"
	AuditEventAction     = "action"
	AuditEventOutcome    = "outcome"
)

// AuditEntry represents one immutable, tenant- and user-scoped audit timeline record.
type AuditEntry struct {
	ID             string                 `json:"id"`
	InstallationID string                 `json:"installationId"`
	CloudID        string                 `json:"cloudId"`
	UserAccountID  string                 `json:"userAccountId"`
	ContextID      string                 `json:"contextId"`
	TaskID         string                 `json:"taskId"`
	EventType      string                 `json:"eventType"`
	ActorID        string                 `json:"actorId"`
	Details        map[string]interface{} `json:"details,omitempty"`
	CreatedAt      time.Time              `json:"createdAt"`
}

// AuditSink persists immutable AuditEntry records in append-only order.
type AuditSink interface {
	AppendAudit(ctx context.Context, entry AuditEntry) error
}

// MemoryAuditSink is a thread-safe in-memory AuditSink for unit and integration tests.
type MemoryAuditSink struct {
	mu      sync.Mutex
	entries []AuditEntry
}

// NewMemoryAuditSink creates an empty MemoryAuditSink.
func NewMemoryAuditSink() *MemoryAuditSink {
	return &MemoryAuditSink{}
}

// AppendAudit appends entry to the in-memory timeline.
func (m *MemoryAuditSink) AppendAudit(_ context.Context, entry AuditEntry) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry.CreatedAt.IsZero() {
		entry.CreatedAt = time.Now().UTC()
	}
	m.entries = append(m.entries, entry)
	return nil
}

// EntriesForTask returns a copy of all recorded audit entries for taskID in append order.
func (m *MemoryAuditSink) EntriesForTask(taskID string) []AuditEntry {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []AuditEntry
	for _, e := range m.entries {
		if e.TaskID == taskID {
			out = append(out, e)
		}
	}
	return out
}
