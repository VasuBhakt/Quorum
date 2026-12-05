// Package store defines the persistence abstractions, domain records, and durable storage
// engines (SQLite and In-Memory) for the Quorum incident response agent.
//
// Every record stored by Quorum is scoped by tenant and context identity:
// installationId, cloudId, userAccountId, contextId, and taskId.
package store

import (
	"errors"
	"time"

	"quorum/agent/internal/a2a"
)

var (
	// ErrNotFound is returned when a requested task, event, or audit record does not exist.
	ErrNotFound = errors.New("record not found")

	// ErrTaskNotCancelable is returned when attempting to cancel an already-terminal task.
	ErrTaskNotCancelable = errors.New("task is in terminal state and cannot be canceled")

	// ErrTerminalSubscribe is returned when attempting to subscribe to a terminal task.
	ErrTerminalSubscribe = errors.New("cannot subscribe to task in terminal state")

	// ErrContextConflict is returned when attempting to launch a new active task in a context
	// that already has an active, running task.
	ErrContextConflict = errors.New("context already has an active task")

	// ErrTenantMismatch is returned when an operation attempts to access records belonging to another tenant or user.
	ErrTenantMismatch = errors.New("tenant or user ownership mismatch")
)

// Scope identifies the authenticated tenant installation, Jira cloud site,
// and user account for repository-level isolation (P1-10).
type Scope struct {
	InstallationID string
	CloudID        string
	UserAccountID  string
}

// IsValid returns true only when all three isolation dimensions are non-empty.
func (s Scope) IsValid() bool {
	return s.InstallationID != "" && s.CloudID != "" && s.UserAccountID != ""
}

// Matches returns true when s is valid and matches all three record ownership fields.
func (s Scope) Matches(installationID, cloudID, userAccountID string) bool {
	return s.IsValid() &&
		s.InstallationID == installationID &&
		s.CloudID == cloudID &&
		s.UserAccountID == userAccountID
}

// TaskRecord represents the persisted state of an A2A task with tenancy and ownership metadata.
type TaskRecord struct {
	ID             string                 `json:"id"`
	ContextID      string                 `json:"contextId"`
	InstallationID string                 `json:"installationId,omitempty"`
	CloudID        string                 `json:"cloudId,omitempty"`
	UserAccountID  string                 `json:"userAccountId,omitempty"`
	State          string                 `json:"state"`
	StatusMessage  *a2a.Message           `json:"statusMessage,omitempty"`
	Artifacts      []a2a.Artifact         `json:"artifacts,omitempty"`
	Metadata       map[string]interface{} `json:"metadata,omitempty"`
	CreatedAt      time.Time              `json:"createdAt"`
	UpdatedAt      time.Time              `json:"updatedAt"`
}

// StatusMessageText safely extracts the plain text of StatusMessage if present.
func (r *TaskRecord) StatusMessageText() string {
	if r == nil || r.StatusMessage == nil || len(r.StatusMessage.Parts) == 0 {
		return ""
	}
	return r.StatusMessage.Parts[0].Text
}

// ToA2ATask converts the persistent TaskRecord to the external A2A Task structure.
func (r *TaskRecord) ToA2ATask() *a2a.Task {
	return &a2a.Task{
		ID:        r.ID,
		ContextID: r.ContextID,
		Status: a2a.TaskStatus{
			State:   r.State,
			Message: r.StatusMessage,
		},
		Artifacts: r.Artifacts,
		Metadata:  r.Metadata,
	}
}

// FromA2ATask creates a TaskRecord from an A2A Task and associated tenant ownership identifiers.
func FromA2ATask(task *a2a.Task, installationID, cloudID, userAccountID string) *TaskRecord {
	now := time.Now().UTC()
	return &TaskRecord{
		ID:             task.ID,
		ContextID:      task.ContextID,
		InstallationID: installationID,
		CloudID:        cloudID,
		UserAccountID:  userAccountID,
		State:          task.Status.State,
		StatusMessage:  task.Status.Message,
		Artifacts:      task.Artifacts,
		Metadata:       task.Metadata,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
}

// EventRecord captures a single historical SSE chunk emitted during a task's execution.
// Used for reconnect replay via SubscribeToTask.
type EventRecord struct {
	ID        int64              `json:"id"`
	TaskID    string             `json:"taskId"`
	Sequence  int                `json:"sequence"`
	Payload   a2a.StreamResponse `json:"payload"`
	CreatedAt time.Time          `json:"createdAt"`
}

// AuditRecord represents an immutable, append-only log entry tracking every security,
// diagnostic, and approval event in the incident investigation lifecycle.
type AuditRecord struct {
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

// InstallationRecord tracks a Jira site installation derived from verified FIT claims.
// Reinstalling Quorum on the same cloudId produces a new installationId; older active
// installations for that cloudId are marked inactive per ADR-014.
type InstallationRecord struct {
	InstallationID  string     `json:"installationId"`
	CloudID         string     `json:"cloudId"`
	ApiBaseUrl      string     `json:"apiBaseUrl"`
	EnvironmentType string     `json:"environmentType,omitempty"`
	Active          bool       `json:"active"`
	InstalledAt     time.Time  `json:"installedAt"`
	UninstalledAt   *time.Time `json:"uninstalledAt,omitempty"`
}

// SampleRecord tracks a caller's provisioned sample Jira incident and its simulated
// environment state for P4-03 idempotent sample loading and reset.
type SampleRecord struct {
	InstallationID   string    `json:"installationId"`
	CloudID          string    `json:"cloudId"`
	UserAccountID    string    `json:"userAccountId"`
	ProjectKey       string    `json:"projectKey"`
	IssueKey         string    `json:"issueKey"`
	IssueID          string    `json:"issueId"`
	Service          string    `json:"service"`
	ActiveDeployment string    `json:"activeDeployment"`
	EnvironmentState string    `json:"environmentState"`
	ResetAt          time.Time `json:"resetAt,omitempty"`
	UpdatedAt        time.Time `json:"updatedAt"`
}
