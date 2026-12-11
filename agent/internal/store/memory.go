// Package store defines the persistence abstractions, domain records, and durable storage
// engines (SQLite and In-Memory) for the Quorum incident response agent.
package store

import (
	"context"
	"fmt"
	"sync"
	"time"

	"quorum/agent/internal/a2a"
)

// MemoryStore is an in-memory, thread-safe implementation of Store.
// It is intended for fast isolated unit testing, local benchmarking, and ephemeral runs.
type MemoryStore struct {
	mu            sync.RWMutex
	tasks         map[string]*TaskRecord
	events        map[string][]EventRecord
	audits        []*AuditRecord
	msgKeys       map[string]string
	installations map[string]*InstallationRecord
	samples       map[string]*SampleRecord
}

// NewMemoryStore creates a new initialized in-memory store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		tasks:         make(map[string]*TaskRecord),
		events:        make(map[string][]EventRecord),
		audits:        make([]*AuditRecord, 0),
		msgKeys:       make(map[string]string),
		installations: make(map[string]*InstallationRecord),
		samples:       make(map[string]*SampleRecord),
	}
}

// SaveTask persists or updates a TaskRecord in memory.
func (s *MemoryStore) SaveTask(ctx context.Context, task *TaskRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Clone to avoid external mutation races
	tCopy := *task
	if tCopy.CreatedAt.IsZero() {
		tCopy.CreatedAt = time.Now().UTC()
	}
	tCopy.UpdatedAt = time.Now().UTC()

	s.tasks[task.ID] = &tCopy
	return nil
}

// GetTask retrieves a TaskRecord by taskID. Returns ErrNotFound if missing.
func (s *MemoryStore) GetTask(ctx context.Context, taskID string) (*TaskRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	task, exists := s.tasks[taskID]
	if !exists {
		return nil, ErrNotFound
	}

	tCopy := *task
	return &tCopy, nil
}

// UpdateTaskStatus transitions a task's state and updates its status message.
func (s *MemoryStore) UpdateTaskStatus(ctx context.Context, taskID string, state string, msg *a2a.Message) (*TaskRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	task, exists := s.tasks[taskID]
	if !exists {
		return nil, ErrNotFound
	}

	task.State = state
	if msg != nil {
		task.StatusMessage = msg
	}
	task.UpdatedAt = time.Now().UTC()

	tCopy := *task
	return &tCopy, nil
}

// CancelTask cancels an active task. Returns ErrTaskNotCancelable if already terminal.
func (s *MemoryStore) CancelTask(ctx context.Context, taskID string) (*TaskRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	task, exists := s.tasks[taskID]
	if !exists {
		return nil, ErrNotFound
	}

	if a2a.IsTerminal(task.State) {
		return nil, fmt.Errorf("%w: current state is %s", ErrTaskNotCancelable, task.State)
	}

	task.State = a2a.TaskStateCanceled
	task.StatusMessage = a2a.MakeMessage("ROLE_AGENT", "Task was canceled by request.", task.ID, task.ContextID)
	task.UpdatedAt = time.Now().UTC()

	tCopy := *task
	return &tCopy, nil
}

// GetActiveTaskForContext finds the active (non-terminal) task for a context.
func (s *MemoryStore) GetActiveTaskForContext(ctx context.Context, contextID string) (*TaskRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, task := range s.tasks {
		if task.ContextID == contextID && !a2a.IsTerminal(task.State) {
			tCopy := *task
			return &tCopy, nil
		}
	}
	return nil, ErrNotFound
}

// GetTasksForContext retrieves all tasks associated with the given contextID.
func (s *MemoryStore) GetTasksForContext(ctx context.Context, contextID string) ([]*TaskRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var results []*TaskRecord
	for _, task := range s.tasks {
		if task.ContextID == contextID {
			tCopy := *task
			results = append(results, &tCopy)
		}
	}
	return results, nil
}

// AppendEvent appends an SSE event to the task's chronological replay log.
// Returns the allocated 1-based sequence number.
func (s *MemoryStore) AppendEvent(ctx context.Context, taskID string, payload a2a.StreamResponse) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	history := s.events[taskID]
	seq := len(history) + 1
	record := EventRecord{
		ID:        int64(seq),
		TaskID:    taskID,
		Sequence:  seq,
		Payload:   payload,
		CreatedAt: time.Now().UTC(),
	}

	s.events[taskID] = append(s.events[taskID], record)
	return seq, nil
}

// GetEvents retrieves all historical SSE payloads emitted for taskID in sequence.
func (s *MemoryStore) GetEvents(ctx context.Context, taskID string) ([]a2a.StreamResponse, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	history := s.events[taskID]
	res := make([]a2a.StreamResponse, len(history))
	for i, r := range history {
		res[i] = r.Payload
	}
	return res, nil
}

// AppendAudit appends an immutable entry to the audit log.
func (s *MemoryStore) AppendAudit(ctx context.Context, audit *AuditRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	aCopy := *audit
	if aCopy.CreatedAt.IsZero() {
		aCopy.CreatedAt = time.Now().UTC()
	}

	s.audits = append(s.audits, &aCopy)
	return nil
}

// GetAuditLog retrieves all audit records associated with taskID in chronological order.
func (s *MemoryStore) GetAuditLog(ctx context.Context, taskID string) ([]*AuditRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var results []*AuditRecord
	for _, entry := range s.audits {
		if entry.TaskID == taskID {
			aCopy := *entry
			results = append(results, &aCopy)
		}
	}
	return results, nil
}

// GetTaskByMessageID retrieves the taskID recorded for (tenant, user, messageID).
func (s *MemoryStore) GetTaskByMessageID(ctx context.Context, installationID, cloudID, userAccountID, messageID string) (string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	key := installationID + "|" + cloudID + "|" + userAccountID + "|" + messageID
	existing, exists := s.msgKeys[key]
	if !exists {
		return "", ErrNotFound
	}
	return existing, nil
}

// RegisterMessageID atomically records (tenant, user, messageID) -> taskID for idempotency.
func (s *MemoryStore) RegisterMessageID(ctx context.Context, installationID, cloudID, userAccountID, messageID, taskID string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	key := installationID + "|" + cloudID + "|" + userAccountID + "|" + messageID
	if existing, exists := s.msgKeys[key]; exists {
		return existing, false, nil
	}
	s.msgKeys[key] = taskID
	return "", true, nil
}

// GetTaskScoped retrieves a task only if it belongs to scope.
func (s *MemoryStore) GetTaskScoped(ctx context.Context, scope Scope, taskID string) (*TaskRecord, error) {
	if !scope.IsValid() {
		return nil, ErrTenantMismatch
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	task, exists := s.tasks[taskID]
	if !exists {
		return nil, ErrNotFound
	}
	if !scope.Matches(task.InstallationID, task.CloudID, task.UserAccountID) {
		return nil, ErrTenantMismatch
	}
	tCopy := *task
	return &tCopy, nil
}

// UpdateTaskStatusScoped updates a task's status only if it belongs to scope.
func (s *MemoryStore) UpdateTaskStatusScoped(ctx context.Context, scope Scope, taskID string, state string, msg *a2a.Message) (*TaskRecord, error) {
	if !scope.IsValid() {
		return nil, ErrTenantMismatch
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	task, exists := s.tasks[taskID]
	if !exists {
		return nil, ErrNotFound
	}
	if !scope.Matches(task.InstallationID, task.CloudID, task.UserAccountID) {
		return nil, ErrTenantMismatch
	}
	task.State = state
	if msg != nil {
		task.StatusMessage = msg
	}
	task.UpdatedAt = time.Now().UTC()

	tCopy := *task
	return &tCopy, nil
}

// CancelTaskScoped cancels an active task only if it belongs to scope.
func (s *MemoryStore) CancelTaskScoped(ctx context.Context, scope Scope, taskID string) (*TaskRecord, error) {
	if !scope.IsValid() {
		return nil, ErrTenantMismatch
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	task, exists := s.tasks[taskID]
	if !exists {
		return nil, ErrNotFound
	}
	if !scope.Matches(task.InstallationID, task.CloudID, task.UserAccountID) {
		return nil, ErrTenantMismatch
	}
	if a2a.IsTerminal(task.State) {
		return nil, fmt.Errorf("%w: current state is %s", ErrTaskNotCancelable, task.State)
	}
	task.State = a2a.TaskStateCanceled
	task.StatusMessage = a2a.MakeMessage("ROLE_AGENT", "Task was canceled by request.", task.ID, task.ContextID)
	task.UpdatedAt = time.Now().UTC()

	tCopy := *task
	return &tCopy, nil
}

// GetActiveTaskForContextScoped returns the active task for contextID scoped to tenant & user.
func (s *MemoryStore) GetActiveTaskForContextScoped(ctx context.Context, scope Scope, contextID string) (*TaskRecord, error) {
	if !scope.IsValid() {
		return nil, ErrTenantMismatch
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, task := range s.tasks {
		if task.ContextID == contextID && !a2a.IsTerminal(task.State) &&
			scope.Matches(task.InstallationID, task.CloudID, task.UserAccountID) {
			tCopy := *task
			return &tCopy, nil
		}
	}
	return nil, ErrNotFound
}

// GetTasksForContextScoped returns all tasks for contextID owned by scope.
func (s *MemoryStore) GetTasksForContextScoped(ctx context.Context, scope Scope, contextID string) ([]*TaskRecord, error) {
	if !scope.IsValid() {
		return nil, ErrTenantMismatch
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	var results []*TaskRecord
	for _, task := range s.tasks {
		if task.ContextID == contextID && scope.Matches(task.InstallationID, task.CloudID, task.UserAccountID) {
			tCopy := *task
			results = append(results, &tCopy)
		}
	}
	return results, nil
}

// GetEventsScoped retrieves SSE events for taskID only if the task belongs to scope.
func (s *MemoryStore) GetEventsScoped(ctx context.Context, scope Scope, taskID string) ([]a2a.StreamResponse, error) {
	if !scope.IsValid() {
		return nil, ErrTenantMismatch
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	task, exists := s.tasks[taskID]
	if !exists {
		return nil, ErrNotFound
	}
	if !scope.Matches(task.InstallationID, task.CloudID, task.UserAccountID) {
		return nil, ErrTenantMismatch
	}
	history := s.events[taskID]
	res := make([]a2a.StreamResponse, len(history))
	for i, r := range history {
		res[i] = r.Payload
	}
	return res, nil
}

// ListTasksScoped retrieves all tasks owned by scope ordered newest-first by UpdatedAt.
func (s *MemoryStore) ListTasksScoped(ctx context.Context, scope Scope) ([]*TaskRecord, error) {
	if !scope.IsValid() {
		return nil, ErrTenantMismatch
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	var results []*TaskRecord
	for _, task := range s.tasks {
		if scope.Matches(task.InstallationID, task.CloudID, task.UserAccountID) {
			cp := *task
			results = append(results, &cp)
		}
	}
	// Sort newest-first deterministically
	for i := 0; i < len(results); i++ {
		for j := i + 1; j < len(results); j++ {
			if results[j].UpdatedAt.After(results[i].UpdatedAt) {
				results[i], results[j] = results[j], results[i]
			}
		}
	}
	return results, nil
}

// GetAuditLogScoped retrieves audit entries for taskID owned by scope.
func (s *MemoryStore) GetAuditLogScoped(ctx context.Context, scope Scope, taskID string) ([]*AuditRecord, error) {
	if !scope.IsValid() {
		return nil, ErrTenantMismatch
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	if task, exists := s.tasks[taskID]; exists {
		if !scope.Matches(task.InstallationID, task.CloudID, task.UserAccountID) {
			return nil, ErrTenantMismatch
		}
	}
	var results []*AuditRecord
	for _, entry := range s.audits {
		if entry.TaskID == taskID {
			if !scope.Matches(entry.InstallationID, entry.CloudID, entry.UserAccountID) {
				return nil, ErrTenantMismatch
			}
			aCopy := *entry
			results = append(results, &aCopy)
		}
	}
	return results, nil
}

// UpsertInstallation persists or reactivates a site installation. If the same cloudId
// previously had another active installationId, that prior record is marked inactive (ADR-014).
func (s *MemoryStore) UpsertInstallation(ctx context.Context, inst *InstallationRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().UTC()
	if inst.CloudID != "" {
		for id, existing := range s.installations {
			if existing.CloudID == inst.CloudID && id != inst.InstallationID && existing.Active {
				existing.Active = false
				t := now
				existing.UninstalledAt = &t
			}
		}
	}

	copyRec := *inst
	if copyRec.InstalledAt.IsZero() {
		copyRec.InstalledAt = now
	}
	copyRec.UninstalledAt = nil
	s.installations[inst.InstallationID] = &copyRec
	return nil
}

// GetInstallation retrieves an installation record by installationID.
func (s *MemoryStore) GetInstallation(ctx context.Context, installationID string) (*InstallationRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	rec, exists := s.installations[installationID]
	if !exists {
		return nil, ErrNotFound
	}
	copyRec := *rec
	return &copyRec, nil
}

// MarkUninstalled marks an installation as inactive while preserving audit history.
func (s *MemoryStore) MarkUninstalled(ctx context.Context, installationID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	rec, exists := s.installations[installationID]
	if !exists {
		return ErrNotFound
	}
	now := time.Now().UTC()
	rec.Active = false
	rec.UninstalledAt = &now
	return nil
}

func sampleScopeKey(scope Scope) string {
	return fmt.Sprintf("%s|%s|%s", scope.InstallationID, scope.CloudID, scope.UserAccountID)
}

// UpsertSampleScoped stores or updates the caller's sample incident record in memory.
func (s *MemoryStore) UpsertSampleScoped(ctx context.Context, scope Scope, rec *SampleRecord) error {
	if !scope.IsValid() {
		return ErrTenantMismatch
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	copyRec := *rec
	copyRec.InstallationID = scope.InstallationID
	copyRec.CloudID = scope.CloudID
	copyRec.UserAccountID = scope.UserAccountID
	copyRec.UpdatedAt = time.Now().UTC()
	s.samples[sampleScopeKey(scope)] = &copyRec
	return nil
}

// GetSampleScoped returns the caller's persisted sample incident record from memory.
func (s *MemoryStore) GetSampleScoped(ctx context.Context, scope Scope) (*SampleRecord, error) {
	if !scope.IsValid() {
		return nil, ErrTenantMismatch
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	rec, exists := s.samples[sampleScopeKey(scope)]
	if !exists {
		return nil, ErrNotFound
	}
	copyRec := *rec
	return &copyRec, nil
}

// Ping confirms the in-memory store is ready.
func (s *MemoryStore) Ping(ctx context.Context) error {
	return ctx.Err()
}

// Close is a no-op for in-memory storage.
func (s *MemoryStore) Close() error {
	return nil
}
