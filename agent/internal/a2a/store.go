// Package a2a provides A2A 1.0 JSON-RPC 2.0 protocol structures, task lifecycle states,
// error definitions, and message handling conforming to the Atlassian Rovo Agent Connector specification.
package a2a

import (
	"errors"
	"fmt"
	"sync"
)

var (
	ErrTaskNotFound      = errors.New("task not found")
	ErrTaskNotCancelable = errors.New("task is in terminal state and cannot be canceled")
	ErrTerminalSubscribe = errors.New("cannot subscribe to task in terminal state")
)

// TaskStore provides thread-safe persistence and retrieval of A2A tasks and their event streams.
type TaskStore interface {
	SaveTask(task *Task)
	GetTask(taskID string) (*Task, bool)
	UpdateStatus(taskID string, state string, msg *Message) (*Task, error)
	CancelTask(taskID string) (*Task, error)
	AppendEvent(taskID string, event StreamResponse)
	GetEvents(taskID string) []StreamResponse
}

// MemoryTaskStore is an in-memory implementation of TaskStore.
type MemoryTaskStore struct {
	mu     sync.RWMutex
	tasks  map[string]*Task
	events map[string][]StreamResponse
}

// NewMemoryTaskStore creates a new empty in-memory store.
func NewMemoryTaskStore() *MemoryTaskStore {
	return &MemoryTaskStore{
		tasks:  make(map[string]*Task),
		events: make(map[string][]StreamResponse),
	}
}

// SaveTask persists or overwrites a task object.
func (s *MemoryTaskStore) SaveTask(task *Task) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// Clone to avoid concurrent mutation
	tCopy := *task
	s.tasks[task.ID] = &tCopy
}

// GetTask retrieves a task by ID.
func (s *MemoryTaskStore) GetTask(taskID string) (*Task, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	task, exists := s.tasks[taskID]
	if !exists {
		return nil, false
	}
	tCopy := *task
	return &tCopy, true
}

// UpdateStatus transitions task state and appends to event history.
func (s *MemoryTaskStore) UpdateStatus(taskID string, state string, msg *Message) (*Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	task, exists := s.tasks[taskID]
	if !exists {
		return nil, ErrTaskNotFound
	}

	task.Status.State = state
	if msg != nil {
		task.Status.Message = msg
	}

	tCopy := *task
	return &tCopy, nil
}

// CancelTask cancels an active task. Returns ErrTaskNotCancelable if already terminal.
func (s *MemoryTaskStore) CancelTask(taskID string) (*Task, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	task, exists := s.tasks[taskID]
	if !exists {
		return nil, ErrTaskNotFound
	}

	if IsTerminal(task.Status.State) {
		return nil, fmt.Errorf("%w: current state is %s", ErrTaskNotCancelable, task.Status.State)
	}

	task.Status.State = TaskStateCanceled
	task.Status.Message = MakeMessage("ROLE_AGENT", "Task was canceled by request.", task.ID, task.ContextID)

	tCopy := *task
	return &tCopy, nil
}

// AppendEvent stores an SSE event emitted during task execution for replay on reconnect.
func (s *MemoryTaskStore) AppendEvent(taskID string, event StreamResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.events[taskID] = append(s.events[taskID], event)
}

// GetEvents retrieves all historical SSE events recorded for taskID.
func (s *MemoryTaskStore) GetEvents(taskID string) []StreamResponse {
	s.mu.RLock()
	defer s.mu.RUnlock()

	events := s.events[taskID]
	res := make([]StreamResponse, len(events))
	copy(res, events)
	return res
}
