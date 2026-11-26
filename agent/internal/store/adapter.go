// Package store defines the persistence abstractions, domain records, and durable storage
// engines (SQLite and In-Memory) for the Quorum incident response agent.
package store

import (
	"context"

	"quorum/agent/internal/a2a"
)

// A2AAdapter wraps a Store implementation to satisfy the a2a.TaskStore interface
// required by the A2A HTTP JSON-RPC protocol handler.
type A2AAdapter struct {
	store          Store
	installationID string
	cloudID        string
	userAccountID  string
}

// NewA2AAdapter creates an adapter bridging Store to a2a.TaskStore.
func NewA2AAdapter(store Store, installationID, cloudID, userAccountID string) *A2AAdapter {
	return &A2AAdapter{
		store:          store,
		installationID: installationID,
		cloudID:        cloudID,
		userAccountID:  userAccountID,
	}
}

// SaveTask persists the A2A Task into the underlying Store, preserving task-level ownership
// metadata when present.
func (a *A2AAdapter) SaveTask(task *a2a.Task) {
	installID, cloudID, userID := a.installationID, a.cloudID, a.userAccountID
	if task.Owner != nil {
		if task.Owner.InstallationID != "" {
			installID = task.Owner.InstallationID
		}
		if task.Owner.CloudID != "" {
			cloudID = task.Owner.CloudID
		}
		if task.Owner.UserAccountID != "" {
			userID = task.Owner.UserAccountID
		}
	}
	record := FromA2ATask(task, installID, cloudID, userID)
	_ = a.store.SaveTask(context.Background(), record)
}

func recordToA2AWithOwner(r *TaskRecord) *a2a.Task {
	t := r.ToA2ATask()
	if r.InstallationID != "" || r.CloudID != "" || r.UserAccountID != "" {
		t.Owner = &a2a.TaskOwner{
			InstallationID: r.InstallationID,
			CloudID:        r.CloudID,
			UserAccountID:  r.UserAccountID,
		}
	}
	return t
}

// GetTask retrieves an A2A Task from the underlying Store.
func (a *A2AAdapter) GetTask(taskID string) (*a2a.Task, bool) {
	record, err := a.store.GetTask(context.Background(), taskID)
	if err != nil || record == nil {
		return nil, false
	}
	return recordToA2AWithOwner(record), true
}

// UpdateStatus transitions task state in the underlying Store.
func (a *A2AAdapter) UpdateStatus(taskID string, state string, msg *a2a.Message) (*a2a.Task, error) {
	record, err := a.store.UpdateTaskStatus(context.Background(), taskID, state, msg)
	if err != nil {
		return nil, err
	}
	return recordToA2AWithOwner(record), nil
}

// CancelTask cancels an active task in the underlying Store.
func (a *A2AAdapter) CancelTask(taskID string) (*a2a.Task, error) {
	record, err := a.store.CancelTask(context.Background(), taskID)
	if err != nil {
		if err == ErrNotFound {
			return nil, a2a.ErrTaskNotFound
		}
		return nil, err
	}
	return recordToA2AWithOwner(record), nil
}

// AppendEvent stores an SSE event in the task's replay log.
func (a *A2AAdapter) AppendEvent(taskID string, event a2a.StreamResponse) {
	_, _ = a.store.AppendEvent(context.Background(), taskID, event)
}

// GetEvents retrieves all historical SSE events recorded for taskID.
func (a *A2AAdapter) GetEvents(taskID string) []a2a.StreamResponse {
	events, err := a.store.GetEvents(context.Background(), taskID)
	if err != nil {
		return nil
	}
	return events
}

// GetActiveTaskForContext finds the active non-terminal task for contextID.
func (a *A2AAdapter) GetActiveTaskForContext(contextID string) (*a2a.Task, bool) {
	record, err := a.store.GetActiveTaskForContext(context.Background(), contextID)
	if err != nil || record == nil {
		return nil, false
	}
	return recordToA2AWithOwner(record), true
}

// GetTasksForContext retrieves all tasks for contextID.
func (a *A2AAdapter) GetTasksForContext(contextID string) []*a2a.Task {
	records, err := a.store.GetTasksForContext(context.Background(), contextID)
	if err != nil {
		return nil
	}
	res := make([]*a2a.Task, len(records))
	for i, r := range records {
		res[i] = recordToA2AWithOwner(r)
	}
	return res
}

// GetTaskByMessageID looks up an existing taskID for (owner, messageID) via Store.
func (a *A2AAdapter) GetTaskByMessageID(owner *a2a.TaskOwner, messageID string) (string, bool) {
	instID, cloudID, userID := a.installationID, a.cloudID, a.userAccountID
	if owner != nil {
		if owner.InstallationID != "" {
			instID = owner.InstallationID
		}
		if owner.CloudID != "" {
			cloudID = owner.CloudID
		}
		if owner.UserAccountID != "" {
			userID = owner.UserAccountID
		}
	}
	existing, err := a.store.GetTaskByMessageID(context.Background(), instID, cloudID, userID, messageID)
	if err != nil {
		return "", false
	}
	return existing, true
}

// RegisterMessageID atomically records (owner, messageID) -> taskID via the underlying Store.
func (a *A2AAdapter) RegisterMessageID(owner *a2a.TaskOwner, messageID, taskID string) (string, bool) {
	instID, cloudID, userID := a.installationID, a.cloudID, a.userAccountID
	if owner != nil {
		if owner.InstallationID != "" {
			instID = owner.InstallationID
		}
		if owner.CloudID != "" {
			cloudID = owner.CloudID
		}
		if owner.UserAccountID != "" {
			userID = owner.UserAccountID
		}
	}
	existing, inserted, err := a.store.RegisterMessageID(context.Background(), instID, cloudID, userID, messageID, taskID)
	if err != nil {
		return "", true
	}
	return existing, inserted
}
