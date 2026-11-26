// Package a2a provides A2A 1.0 JSON-RPC 2.0 protocol structures, task lifecycle states,
// error definitions, and message handling conforming to the Atlassian Rovo Agent Connector specification.
package a2a

import (
	"errors"
	"fmt"
	"sync"
)

var (
	// ErrTaskNotFound is returned when querying or mutating a task ID that does not exist.
	ErrTaskNotFound = errors.New("task not found")

	// ErrTaskNotCancelable is returned when attempting to cancel an already-terminal task.
	ErrTaskNotCancelable = errors.New("task is in terminal state and cannot be canceled")

	// ErrTerminalSubscribe is returned when attempting to subscribe to an already-terminal task.
	ErrTerminalSubscribe = errors.New("cannot subscribe to task in terminal state")
)

// TaskStore provides thread-safe persistence and retrieval of A2A tasks and their event streams.
// In Phase 1, MemoryTaskStore implements this interface for protocol testing and transient operation.
// In P1-03, SQLite persistence is introduced behind this same interface contract.
type TaskStore interface {
	// SaveTask persists or updates a task record in the store.
	SaveTask(task *Task)

	// GetTask retrieves a task by its unique task ID. Returns (nil, false) if not found.
	GetTask(taskID string) (*Task, bool)

	// UpdateStatus atomically updates the task's state and optional explanatory message.
	UpdateStatus(taskID string, state string, msg *Message) (*Task, error)

	// CancelTask transitions an active task to TASK_STATE_CANCELED.
	// Returns ErrTaskNotFound if missing, or ErrTaskNotCancelable if already terminal.
	CancelTask(taskID string) (*Task, error)

	// AppendEvent appends an SSE event to the task's historical replay log.
	AppendEvent(taskID string, event StreamResponse)

	// GetEvents retrieves all historical SSE events recorded for taskID in chronological order.
	GetEvents(taskID string) []StreamResponse

	// GetActiveTaskForContext finds the currently active (non-terminal) task associated with contextID.
	// Returns (nil, false) if no active task exists for this context.
	GetActiveTaskForContext(contextID string) (*Task, bool)

	// GetTasksForContext retrieves all tasks (historical and active) associated with contextID.
	GetTasksForContext(contextID string) []*Task

	// GetTaskByMessageID looks up an existing taskID for (owner, messageID), if recorded.
	GetTaskByMessageID(owner *TaskOwner, messageID string) (string, bool)

	// RegisterMessageID atomically records (owner, messageID) -> taskID for idempotency.
	// If messageID was not seen before for this owner, returns ("", true).
	// If messageID was already recorded, returns (existingTaskID, false).
	RegisterMessageID(owner *TaskOwner, messageID, taskID string) (string, bool)
}

// MemoryTaskStore is an in-memory, thread-safe implementation of TaskStore.
type MemoryTaskStore struct {
	mu      sync.RWMutex
	tasks   map[string]*Task
	events  map[string][]StreamResponse
	msgKeys map[string]string
}

// NewMemoryTaskStore creates a new empty in-memory task store.
func NewMemoryTaskStore() *MemoryTaskStore {
	return &MemoryTaskStore{
		tasks:   make(map[string]*Task),
		events:  make(map[string][]StreamResponse),
		msgKeys: make(map[string]string),
	}
}

// SaveTask persists or overwrites a task object in memory.
// Clones the task struct to ensure thread safety against caller mutations.
func (s *MemoryTaskStore) SaveTask(task *Task) {
	s.mu.Lock()
	defer s.mu.Unlock()

	tCopy := *task
	s.tasks[task.ID] = &tCopy
}

// GetTask retrieves a task by ID. Returns a cloned copy to prevent data races.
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

// UpdateStatus transitions task state and records the explanatory message.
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

// AppendEvent stores an SSE event emitted during task execution for replay on client reconnection.
func (s *MemoryTaskStore) AppendEvent(taskID string, event StreamResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.events[taskID] = append(s.events[taskID], event)
}

// GetEvents retrieves a shallow copy of all historical SSE events recorded for taskID.
func (s *MemoryTaskStore) GetEvents(taskID string) []StreamResponse {
	s.mu.RLock()
	defer s.mu.RUnlock()

	events := s.events[taskID]
	res := make([]StreamResponse, len(events))
	copy(res, events)
	return res
}

// GetActiveTaskForContext searches for an active (non-terminal) task belonging to the specified contextID.
// In accordance with A2A protocol rules, at most one active task can exist per context.
func (s *MemoryTaskStore) GetActiveTaskForContext(contextID string) (*Task, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	for _, task := range s.tasks {
		if task.ContextID == contextID && !IsTerminal(task.Status.State) {
			tCopy := *task
			return &tCopy, true
		}
	}
	return nil, false
}

// GetTasksForContext returns all tasks associated with the given contextID in any lifecycle state.
func (s *MemoryTaskStore) GetTasksForContext(contextID string) []*Task {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var matched []*Task
	for _, task := range s.tasks {
		if task.ContextID == contextID {
			tCopy := *task
			matched = append(matched, &tCopy)
		}
	}
	return matched
}

// GetTaskByMessageID looks up an existing taskID for (owner, messageID), if recorded.
func (s *MemoryTaskStore) GetTaskByMessageID(owner *TaskOwner, messageID string) (string, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	var inst, cloud, user string
	if owner != nil {
		inst, cloud, user = owner.InstallationID, owner.CloudID, owner.UserAccountID
	}
	existing, exists := s.msgKeys[inst+"|"+cloud+"|"+user+"|"+messageID]
	return existing, exists
}

// RegisterMessageID atomically records (owner, messageID) -> taskID for idempotency.
func (s *MemoryTaskStore) RegisterMessageID(owner *TaskOwner, messageID, taskID string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	var inst, cloud, user string
	if owner != nil {
		inst, cloud, user = owner.InstallationID, owner.CloudID, owner.UserAccountID
	}
	key := inst + "|" + cloud + "|" + user + "|" + messageID
	if existing, exists := s.msgKeys[key]; exists {
		return existing, false
	}
	s.msgKeys[key] = taskID
	return "", true
}
