// Package store defines the persistence abstractions, domain records, and durable storage
// engines (SQLite and In-Memory) for the Quorum incident response agent.
package store

import (
	"context"

	"quorum/agent/internal/a2a"
)

// Store provides the unified persistence interface for Quorum.
// It covers task lifecycle snapshots, SSE event stream replay logs, and immutable audit trails.
//
// Invariants enforced by implementations:
//  1. At most one active (non-terminal) task per context.
//  2. Tasks in terminal states (COMPLETED, FAILED, CANCELED, REJECTED) cannot be modified or canceled.
//  3. Event replay maintains strict monotonic sequence order per task.
//  4. Audit logs are strictly append-only; entries can never be modified or deleted.
type Store interface {
	// Task operations
	SaveTask(ctx context.Context, task *TaskRecord) error
	GetTask(ctx context.Context, taskID string) (*TaskRecord, error)
	UpdateTaskStatus(ctx context.Context, taskID string, state string, msg *a2a.Message) (*TaskRecord, error)
	CancelTask(ctx context.Context, taskID string) (*TaskRecord, error)
	GetActiveTaskForContext(ctx context.Context, contextID string) (*TaskRecord, error)
	GetTasksForContext(ctx context.Context, contextID string) ([]*TaskRecord, error)

	// SSE event stream operations
	AppendEvent(ctx context.Context, taskID string, payload a2a.StreamResponse) (int, error)
	GetEvents(ctx context.Context, taskID string) ([]a2a.StreamResponse, error)

	// Append-only audit trail
	AppendAudit(ctx context.Context, audit *AuditRecord) error
	GetAuditLog(ctx context.Context, taskID string) ([]*AuditRecord, error)

	// Idempotency
	GetTaskByMessageID(ctx context.Context, installationID, cloudID, userAccountID, messageID string) (string, error)
	RegisterMessageID(ctx context.Context, installationID, cloudID, userAccountID, messageID, taskID string) (string, bool, error)

	// Tenant- & user-scoped operations (P1-10)
	GetTaskScoped(ctx context.Context, scope Scope, taskID string) (*TaskRecord, error)
	UpdateTaskStatusScoped(ctx context.Context, scope Scope, taskID string, state string, msg *a2a.Message) (*TaskRecord, error)
	CancelTaskScoped(ctx context.Context, scope Scope, taskID string) (*TaskRecord, error)
	GetActiveTaskForContextScoped(ctx context.Context, scope Scope, contextID string) (*TaskRecord, error)
	GetTasksForContextScoped(ctx context.Context, scope Scope, contextID string) ([]*TaskRecord, error)
	ListTasksScoped(ctx context.Context, scope Scope) ([]*TaskRecord, error)
	GetEventsScoped(ctx context.Context, scope Scope, taskID string) ([]a2a.StreamResponse, error)
	GetAuditLogScoped(ctx context.Context, scope Scope, taskID string) ([]*AuditRecord, error)

	// Tenant installation lifecycle (P1-09)
	UpsertInstallation(ctx context.Context, inst *InstallationRecord) error
	GetInstallation(ctx context.Context, installationID string) (*InstallationRecord, error)
	MarkUninstalled(ctx context.Context, installationID string) error

	// Scoped sample incident generator & reset state (P4-03)
	UpsertSampleScoped(ctx context.Context, scope Scope, rec *SampleRecord) error
	GetSampleScoped(ctx context.Context, scope Scope) (*SampleRecord, error)

	// Lifecycle & readiness
	Ping(ctx context.Context) error
	Close() error
}
