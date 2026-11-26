// Package a2a provides A2A 1.0 JSON-RPC 2.0 protocol structures, task lifecycle states,
// error definitions, and message handling conforming to the Atlassian Rovo Agent Connector specification.
//
// This file (sse.go) implements the per-task SSE event broker and HTTP stream writer:
//   - Persists every emitted event to TaskStore before fan-out
//   - Guarantees the initial Task snapshot is always the first SSE event
//   - Sends periodic SSE keepalive comments so proxies/Render do not drop idle streams
//   - Handles client disconnects cleanly without aborting background task work
//   - Supports SubscribeToTask resume with zero missed or duplicate events
package a2a

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// StreamConfig holds configurable runtime parameters for SSE streaming.
type StreamConfig struct {
	// KeepaliveInterval controls how often ": keepalive\n\n" is flushed on idle streams.
	// Set to 0 to disable periodic keepalives.
	KeepaliveInterval time.Duration

	// SubscriberBufferSize is the per-subscriber channel capacity for live events.
	SubscriberBufferSize int
}

// DefaultStreamConfig returns safe production defaults matching config.Load().
func DefaultStreamConfig() StreamConfig {
	return StreamConfig{
		KeepaliveInterval:    15 * time.Second,
		SubscriberBufferSize: 64,
	}
}

// StreamEvent wraps a persisted StreamResponse with its 1-based sequence number
// and whether it closes the active HTTP stream (terminal state or INPUT_REQUIRED).
type StreamEvent struct {
	Seq      int
	Payload  StreamResponse
	Terminal bool
}

type subscriber struct {
	id uint64
	ch chan StreamEvent
}

// SSEBroker coordinates per-task event persistence and live fan-out to SSE subscribers.
// Keeping sequence tracking and subscriber registration under one mutex guarantees that
// SubscribeToTask never misses or duplicates events across the history/live boundary.
type SSEBroker struct {
	store     TaskStore
	cfg       StreamConfig
	mu        sync.Mutex
	nextSubID uint64
	seq       map[string]int
	subs      map[string]map[uint64]*subscriber
}

// NewSSEBroker creates a new SSEBroker backed by store and cfg.
func NewSSEBroker(store TaskStore, cfg StreamConfig) *SSEBroker {
	if cfg.SubscriberBufferSize <= 0 {
		cfg.SubscriberBufferSize = 64
	}
	return &SSEBroker{
		store: store,
		cfg:   cfg,
		seq:   make(map[string]int),
		subs:  make(map[string]map[uint64]*subscriber),
	}
}

// isStreamClosingEvent returns true when an SSE payload transitions a task into a
// terminal state or TASK_STATE_INPUT_REQUIRED (where Jira stops polling and waits for chat).
func isStreamClosingEvent(res StreamResponse) bool {
	if res.StatusUpdate != nil {
		s := res.StatusUpdate.Status.State
		return IsTerminal(s) || s == TaskStateInputRequired
	}
	if res.Task != nil {
		return IsTerminal(res.Task.Status.State)
	}
	return false
}

// Publish persists res to the task's event log and broadcasts it to all live subscribers.
// Returns the 1-based sequence number assigned to the event.
func (b *SSEBroker) Publish(taskID string, res StreamResponse) int {
	closing := isStreamClosingEvent(res)

	b.mu.Lock()
	defer b.mu.Unlock()

	b.store.AppendEvent(taskID, res)
	seq, ok := b.seq[taskID]
	if !ok {
		seq = len(b.store.GetEvents(taskID)) - 1
	}
	seq++
	b.seq[taskID] = seq

	ev := StreamEvent{
		Seq:      seq,
		Payload:  res,
		Terminal: closing,
	}

	taskSubs := b.subs[taskID]
	for id, sub := range taskSubs {
		select {
		case sub.ch <- ev:
		default:
			// Slow consumer: drop subscription rather than blocking task execution.
			close(sub.ch)
			delete(taskSubs, id)
		}
		if closing {
			close(sub.ch)
			delete(taskSubs, id)
		}
	}
	if len(taskSubs) == 0 {
		delete(b.subs, taskID)
	}

	return seq
}

// SubscribeNew registers a live subscriber for a newly created task before any events
// are published, ensuring the caller receives every event starting from event #1.
func (b *SSEBroker) SubscribeNew(taskID string) *subscriber {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.addSubscriberLocked(taskID)
}

// SubscribeExisting atomically snapshots the current task, its recorded event history,
// and registers a live subscriber for subsequent updates.
// Returns ErrTaskNotFound if missing, or ErrTerminalSubscribe if the task is terminal.
func (b *SSEBroker) SubscribeExisting(taskID string) (*Task, []StreamResponse, *subscriber, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	task, found := b.store.GetTask(taskID)
	if !found {
		return nil, nil, nil, ErrTaskNotFound
	}
	if IsTerminal(task.Status.State) {
		return nil, nil, nil, fmt.Errorf("%w: task %s is in state %s", ErrTerminalSubscribe, taskID, task.Status.State)
	}

	history := b.store.GetEvents(taskID)
	if _, ok := b.seq[taskID]; !ok {
		b.seq[taskID] = len(history)
	}
	sub := b.addSubscriberLocked(taskID)
	return task, history, sub, nil
}

func (b *SSEBroker) addSubscriberLocked(taskID string) *subscriber {
	b.nextSubID++
	sub := &subscriber{
		id: b.nextSubID,
		ch: make(chan StreamEvent, b.cfg.SubscriberBufferSize),
	}
	if b.subs[taskID] == nil {
		b.subs[taskID] = make(map[uint64]*subscriber)
	}
	b.subs[taskID][sub.id] = sub
	return sub
}

// Unsubscribe detaches a subscriber when its HTTP connection closes.
func (b *SSEBroker) Unsubscribe(taskID string, sub *subscriber) {
	if sub == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	if taskSubs, ok := b.subs[taskID]; ok {
		if _, exists := taskSubs[sub.id]; exists {
			delete(taskSubs, sub.id)
		}
		if len(taskSubs) == 0 {
			delete(b.subs, taskID)
		}
	}
}

// StreamToHTTP writes SSE headers, replays any initial task snapshot and history without
// duplicates, and then streams live events and periodic keepalives until a closing
// state is reached or the client disconnects.
func (b *SSEBroker) StreamToHTTP(
	w http.ResponseWriter,
	r *http.Request,
	rpcID interface{},
	taskID string,
	initialTask *Task,
	history []StreamResponse,
	sub *subscriber,
) error {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return fmt.Errorf("streaming unsupported by underlying transport")
	}
	defer b.Unsubscribe(taskID, sub)

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	writeEvent := func(res StreamResponse) {
		payload := JSONRPCResponse{
			JSONRPC: "2.0",
			ID:      rpcID,
			Result:  res,
		}
		data, _ := json.Marshal(payload)
		fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
	}

	// 1. When resuming or replaying idempotently, always emit current task snapshot first.
	// If the task is already terminal, close the stream immediately.
	if initialTask != nil {
		writeEvent(StreamResponse{Task: initialTask})
		if IsTerminal(initialTask.Status.State) {
			return nil
		}
	}

	// 2. Replay historical events recorded before subscription (skipping duplicate initial Task).
	lastSeq := len(history)
	for _, ev := range history {
		if initialTask != nil && ev.Task != nil {
			continue
		}
		writeEvent(ev)
		if isStreamClosingEvent(ev) {
			return nil
		}
	}

	// 3. Stream live events with periodic keepalives until terminal state or client disconnect.
	var keepaliveCh <-chan time.Time
	if b.cfg.KeepaliveInterval > 0 {
		ticker := time.NewTicker(b.cfg.KeepaliveInterval)
		defer ticker.Stop()
		keepaliveCh = ticker.C
	}

	for {
		select {
		case <-r.Context().Done():
			return nil
		case ev, open := <-sub.ch:
			if !open {
				return nil
			}
			if ev.Seq <= lastSeq {
				continue // Already replayed from history
			}
			lastSeq = ev.Seq
			writeEvent(ev.Payload)
			if ev.Terminal {
				return nil
			}
		case <-keepaliveCh:
			fmt.Fprint(w, ": keepalive\n\n")
			flusher.Flush()
		}
	}
}
