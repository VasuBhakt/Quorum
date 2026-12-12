package a2a_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"quorum/agent/internal/a2a"
	"quorum/agent/internal/auth"
)

// Helper to decode JSON-RPC response body
func decodeResponse(t *testing.T, body *bytes.Buffer) a2a.JSONRPCResponse {
	t.Helper()
	var resp a2a.JSONRPCResponse
	if err := json.NewDecoder(body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode JSON-RPC response: %v | Body: %s", err, body.String())
	}
	return resp
}

// ----------------------------------------------------------------------------
// 1. JSON-RPC Envelope, Parse, and Protocol Tests
// ----------------------------------------------------------------------------

func TestHandler_ParseErrors(t *testing.T) {
	handler := a2a.NewHandler(nil)

	tests := []struct {
		name         string
		payload      string
		expectedCode int
	}{
		{
			name:         "malformed JSON syntax",
			payload:      `{"jsonrpc": "2.0", "method": "GetTask", "id": 1, `,
			expectedCode: a2a.ErrCodeParseError,
		},
		{
			name:         "empty body",
			payload:      "",
			expectedCode: a2a.ErrCodeParseError,
		},
		{
			name:         "invalid jsonrpc version",
			payload:      `{"jsonrpc": "1.0", "method": "GetTask", "id": 1, "params": {}}`,
			expectedCode: a2a.ErrCodeInvalidRequest,
		},
		{
			name:         "missing method",
			payload:      `{"jsonrpc": "2.0", "id": 1, "params": {}}`,
			expectedCode: a2a.ErrCodeInvalidRequest,
		},
		{
			name:         "unknown method",
			payload:      `{"jsonrpc": "2.0", "method": "NonExistentMethod", "id": 1, "params": {}}`,
			expectedCode: a2a.ErrCodeMethodNotFound,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(tc.payload))

			handler.ServeHTTP(w, r)

			resp := decodeResponse(t, w.Body)
			if resp.Error == nil {
				t.Fatalf("expected error code %d, got success result: %+v", tc.expectedCode, resp.Result)
			}
			if resp.Error.Code != tc.expectedCode {
				t.Errorf("expected error code %d, got %d (msg: %s)", tc.expectedCode, resp.Error.Code, resp.Error.Message)
			}
		})
	}
}

func TestHandler_HTTPMethodNotAllowed(t *testing.T) {
	handler := a2a.NewHandler(nil)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodGet, "/a2a/json-rpc", nil)

	handler.ServeHTTP(w, r)

	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("expected 405 Method Not Allowed, got %d", w.Code)
	}
}

// ----------------------------------------------------------------------------
// 2. Method: SendMessage (Synchronous)
// ----------------------------------------------------------------------------

func TestHandler_SendMessage(t *testing.T) {
	t.Run("valid SendMessage creates new context and task starting at SUBMITTED", func(t *testing.T) {
		store := a2a.NewMemoryTaskStore()
		handler := a2a.NewHandler(store)

		payload := `{
			"jsonrpc": "2.0",
			"id": "req-send-1",
			"method": "SendMessage",
			"params": {
				"message": {
					"messageId": "msg-001",
					"role": "ROLE_USER",
					"parts": [{"text": "@Quorum investigate"}]
				}
			}
		}`

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(payload))
		handler.ServeHTTP(w, r)

		resp := decodeResponse(t, w.Body)
		if resp.Error != nil {
			t.Fatalf("unexpected error: %+v", resp.Error)
		}

		resBytes, _ := json.Marshal(resp.Result)
		var streamRes a2a.StreamResponse
		_ = json.Unmarshal(resBytes, &streamRes)

		if streamRes.Task == nil {
			t.Fatal("expected task in result")
		}
		if streamRes.Task.ID == "" {
			t.Error("expected non-empty task ID")
		}
		if streamRes.Task.ContextID == "" {
			t.Error("expected auto-generated context ID")
		}
		if streamRes.Task.Status.State != a2a.TaskStateCompleted {
			t.Errorf("expected final completed state, got %s", streamRes.Task.Status.State)
		}

		// Verify task is stored in task store
		saved, found := store.GetTask(streamRes.Task.ID)
		if !found {
			t.Fatalf("expected task %s to be persisted in store", streamRes.Task.ID)
		}
		if saved.ContextID != streamRes.Task.ContextID {
			t.Errorf("context ID mismatch: %s vs %s", saved.ContextID, streamRes.Task.ContextID)
		}
	})

	t.Run("missing params returns ErrCodeInvalidParams (-32602)", func(t *testing.T) {
		handler := a2a.NewHandler(nil)
		payload := `{"jsonrpc": "2.0", "id": "err-1", "method": "SendMessage"}`

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(payload))
		handler.ServeHTTP(w, r)

		resp := decodeResponse(t, w.Body)
		if resp.Error == nil || resp.Error.Code != a2a.ErrCodeInvalidParams {
			t.Fatalf("expected ErrCodeInvalidParams (-32602), got %+v", resp.Error)
		}
	})

	t.Run("empty message parts returns ErrCodeInvalidParams (-32602)", func(t *testing.T) {
		handler := a2a.NewHandler(nil)
		payload := `{
			"jsonrpc": "2.0",
			"id": "err-2",
			"method": "SendMessage",
			"params": {
				"message": {
					"messageId": "msg-empty",
					"parts": []
				}
			}
		}`

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(payload))
		handler.ServeHTTP(w, r)

		resp := decodeResponse(t, w.Body)
		if resp.Error == nil || resp.Error.Code != a2a.ErrCodeInvalidParams {
			t.Fatalf("expected ErrCodeInvalidParams (-32602), got %+v", resp.Error)
		}
	})
}

// ----------------------------------------------------------------------------
// 3. Method: SendStreamingMessage (Server-Sent Events)
// ----------------------------------------------------------------------------

func TestHandler_SendStreamingMessage(t *testing.T) {
	t.Run("normal investigation lifecycle streams SUBMITTED -> WORKING -> artifact -> COMPLETED", func(t *testing.T) {
		store := a2a.NewMemoryTaskStore()
		handler := a2a.NewHandler(store)

		payload := `{
			"jsonrpc": "2.0",
			"id": "stream-1",
			"method": "SendStreamingMessage",
			"params": {
				"message": {
					"messageId": "msg-stream-1",
					"contextId": "ctx-test-stream",
					"parts": [{"text": "@Quorum investigate release-2.8.1"}]
				}
			}
		}`

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(payload))
		handler.ServeHTTP(w, r)

		if w.Header().Get("Content-Type") != "text/event-stream" {
			t.Errorf("expected Content-Type text/event-stream, got %s", w.Header().Get("Content-Type"))
		}

		body := w.Body.String()
		if !strings.Contains(body, "TASK_STATE_SUBMITTED") {
			t.Errorf("expected stream to contain TASK_STATE_SUBMITTED")
		}
		if !strings.Contains(body, "TASK_STATE_WORKING") {
			t.Errorf("expected stream to contain TASK_STATE_WORKING")
		}
		if !strings.Contains(body, "evidence-brief-001") {
			t.Errorf("expected stream to contain evidence brief artifact")
		}
		if !strings.Contains(body, "TASK_STATE_COMPLETED") {
			t.Errorf("expected stream to contain TASK_STATE_COMPLETED")
		}
	})

	t.Run("gated request pauses at TASK_STATE_INPUT_REQUIRED", func(t *testing.T) {
		store := a2a.NewMemoryTaskStore()
		handler := a2a.NewHandler(store)

		payload := `{
			"jsonrpc": "2.0",
			"id": "stream-gate",
			"method": "SendStreamingMessage",
			"params": {
				"message": {
					"messageId": "msg-gate-1",
					"contextId": "ctx-gate-1",
					"taskId": "task-gate-1",
					"parts": [{"text": "@Quorum pause at gate"}]
				}
			}
		}`

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(payload))
		handler.ServeHTTP(w, r)

		body := w.Body.String()
		if !strings.Contains(body, "TASK_STATE_INPUT_REQUIRED") {
			t.Errorf("expected stream to contain TASK_STATE_INPUT_REQUIRED")
		}

		task, found := store.GetTask("task-gate-1")
		if !found {
			t.Fatal("expected task-gate-1 to be saved")
		}
		if task.Status.State != a2a.TaskStateInputRequired {
			t.Errorf("expected stored state TASK_STATE_INPUT_REQUIRED, got %s", task.Status.State)
		}
	})
}

// ----------------------------------------------------------------------------
// 4. Method: GetTask
// ----------------------------------------------------------------------------

func TestHandler_GetTask(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)

	task := &a2a.Task{
		ID:        "task-find-me",
		ContextID: "ctx-1",
		Status: a2a.TaskStatus{
			State: a2a.TaskStateWorking,
		},
	}
	store.SaveTask(task)

	t.Run("found with id parameter", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(`{
			"jsonrpc": "2.0", "id": 1, "method": "GetTask", "params": {"id": "task-find-me"}
		}`))
		handler.ServeHTTP(w, r)

		resp := decodeResponse(t, w.Body)
		if resp.Error != nil {
			t.Fatalf("unexpected error: %+v", resp.Error)
		}
	})

	t.Run("found with taskId parameter", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(`{
			"jsonrpc": "2.0", "id": 2, "method": "GetTask", "params": {"taskId": "task-find-me"}
		}`))
		handler.ServeHTTP(w, r)

		resp := decodeResponse(t, w.Body)
		if resp.Error != nil {
			t.Fatalf("unexpected error: %+v", resp.Error)
		}
	})

	t.Run("not found returns ErrCodeTaskNotFound (-32001)", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(`{
			"jsonrpc": "2.0", "id": 3, "method": "GetTask", "params": {"id": "task-missing"}
		}`))
		handler.ServeHTTP(w, r)

		resp := decodeResponse(t, w.Body)
		if resp.Error == nil || resp.Error.Code != a2a.ErrCodeTaskNotFound {
			t.Errorf("expected ErrCodeTaskNotFound (-32001), got %+v", resp.Error)
		}
	})

	t.Run("missing id in params returns ErrCodeInvalidParams (-32602)", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(`{
			"jsonrpc": "2.0", "id": 4, "method": "GetTask", "params": {}
		}`))
		handler.ServeHTTP(w, r)

		resp := decodeResponse(t, w.Body)
		if resp.Error == nil || resp.Error.Code != a2a.ErrCodeInvalidParams {
			t.Errorf("expected ErrCodeInvalidParams (-32602), got %+v", resp.Error)
		}
	})
}

// ----------------------------------------------------------------------------
// 5. Method: CancelTask
// ----------------------------------------------------------------------------

func TestHandler_CancelTask(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)

	activeTask := &a2a.Task{
		ID:        "active-for-cancel",
		ContextID: "ctx-cancel",
		Status: a2a.TaskStatus{
			State: a2a.TaskStateWorking,
		},
	}
	terminalTask := &a2a.Task{
		ID:        "terminal-completed",
		ContextID: "ctx-cancel",
		Status: a2a.TaskStatus{
			State: a2a.TaskStateCompleted,
		},
	}
	store.SaveTask(activeTask)
	store.SaveTask(terminalTask)

	t.Run("canceling active task succeeds", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(`{
			"jsonrpc": "2.0", "id": "c1", "method": "CancelTask", "params": {"id": "active-for-cancel"}
		}`))
		handler.ServeHTTP(w, r)

		resp := decodeResponse(t, w.Body)
		if resp.Error != nil {
			t.Fatalf("unexpected error: %+v", resp.Error)
		}

		resBytes, _ := json.Marshal(resp.Result)
		var canceledTask a2a.Task
		_ = json.Unmarshal(resBytes, &canceledTask)
		if canceledTask.Status.State != a2a.TaskStateCanceled {
			t.Errorf("expected TASK_STATE_CANCELED, got %s", canceledTask.Status.State)
		}
	})

	t.Run("canceling terminal task returns ErrCodeTaskNotCancelable (-32002)", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(`{
			"jsonrpc": "2.0", "id": "c2", "method": "CancelTask", "params": {"id": "terminal-completed"}
		}`))
		handler.ServeHTTP(w, r)

		resp := decodeResponse(t, w.Body)
		if resp.Error == nil || resp.Error.Code != a2a.ErrCodeTaskNotCancelable {
			t.Errorf("expected ErrCodeTaskNotCancelable (-32002), got %+v", resp.Error)
		}
	})

	t.Run("canceling missing task returns ErrCodeTaskNotFound (-32001)", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(`{
			"jsonrpc": "2.0", "id": "c3", "method": "CancelTask", "params": {"id": "not-here"}
		}`))
		handler.ServeHTTP(w, r)

		resp := decodeResponse(t, w.Body)
		if resp.Error == nil || resp.Error.Code != a2a.ErrCodeTaskNotFound {
			t.Errorf("expected ErrCodeTaskNotFound (-32001), got %+v", resp.Error)
		}
	})
}

// ----------------------------------------------------------------------------
// 6. Method: SubscribeToTask
// ----------------------------------------------------------------------------

func TestHandler_SubscribeToTask(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)

	terminalCompleted := &a2a.Task{
		ID:        "term-completed",
		ContextID: "ctx-sub",
		Status:    a2a.TaskStatus{State: a2a.TaskStateCompleted},
	}
	terminalCanceled := &a2a.Task{
		ID:        "term-canceled",
		ContextID: "ctx-sub",
		Status:    a2a.TaskStatus{State: a2a.TaskStateCanceled},
	}
	terminalFailed := &a2a.Task{
		ID:        "term-failed",
		ContextID: "ctx-sub",
		Status:    a2a.TaskStatus{State: a2a.TaskStateFailed},
	}
	activeTask := &a2a.Task{
		ID:        "active-sub",
		ContextID: "ctx-sub",
		Status:    a2a.TaskStatus{State: a2a.TaskStateWorking},
	}

	store.SaveTask(terminalCompleted)
	store.SaveTask(terminalCanceled)
	store.SaveTask(terminalFailed)
	store.SaveTask(activeTask)

	// Append mock historical events for active task
	store.AppendEvent(activeTask.ID, a2a.StreamResponse{
		StatusUpdate: &a2a.StatusUpdateEvent{
			TaskID:    activeTask.ID,
			ContextID: activeTask.ContextID,
			Status:    a2a.TaskStatus{State: a2a.TaskStateWorking},
		},
	})

	terminalCases := []struct {
		taskID string
		state  string
	}{
		{"term-completed", a2a.TaskStateCompleted},
		{"term-canceled", a2a.TaskStateCanceled},
		{"term-failed", a2a.TaskStateFailed},
	}

	for _, tc := range terminalCases {
		t.Run("subscribe to "+tc.state+" returns ErrCodeUnsupportedOperation (-32004)", func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(`{
				"jsonrpc": "2.0", "id": "sub-term", "method": "SubscribeToTask", "params": {"id": "`+tc.taskID+`"}
			}`))
			handler.ServeHTTP(w, r)

			resp := decodeResponse(t, w.Body)
			if resp.Error == nil || resp.Error.Code != a2a.ErrCodeUnsupportedOperation {
				t.Errorf("expected ErrCodeUnsupportedOperation (-32004), got %+v", resp.Error)
			}
		})
	}

	t.Run("subscribe to active task streams current snapshot and events", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(`{
			"jsonrpc": "2.0", "id": "sub-active", "method": "SubscribeToTask", "params": {"id": "active-sub"}
		}`)).WithContext(ctx)
		handler.ServeHTTP(w, r)

		if w.Header().Get("Content-Type") != "text/event-stream" {
			t.Fatalf("expected text/event-stream, got %s", w.Header().Get("Content-Type"))
		}

		body := w.Body.String()
		if !strings.Contains(body, "active-sub") {
			t.Errorf("expected stream to contain task id active-sub")
		}
	})

	t.Run("subscribe to missing task returns ErrCodeTaskNotFound (-32001)", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(`{
			"jsonrpc": "2.0", "id": "sub-missing", "method": "SubscribeToTask", "params": {"id": "ghost-task"}
		}`))
		handler.ServeHTTP(w, r)

		resp := decodeResponse(t, w.Body)
		if resp.Error == nil || resp.Error.Code != a2a.ErrCodeTaskNotFound {
			t.Errorf("expected ErrCodeTaskNotFound (-32001), got %+v", resp.Error)
		}
	})
}

// ----------------------------------------------------------------------------
// 7. Context Cardinality and Lifecycle Invariants
// ----------------------------------------------------------------------------

func TestHandler_ContextRules(t *testing.T) {
	t.Run("enforce at most one active task per context", func(t *testing.T) {
		store := a2a.NewMemoryTaskStore()
		handler := a2a.NewHandler(store)

		// Create an initial active task in context ctx-single
		activeTask := &a2a.Task{
			ID:        "task-active-1",
			ContextID: "ctx-single",
			Status:    a2a.TaskStatus{State: a2a.TaskStateWorking},
		}
		store.SaveTask(activeTask)

		// Attempt to launch a second task in ctx-single
		payload := `{
			"jsonrpc": "2.0",
			"id": "conflict-1",
			"method": "SendMessage",
			"params": {
				"message": {
					"messageId": "msg-conflict",
					"contextId": "ctx-single",
					"taskId": "task-active-2",
					"parts": [{"text": "@Quorum start another job"}]
				}
			}
		}`

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(payload))
		handler.ServeHTTP(w, r)

		resp := decodeResponse(t, w.Body)
		if resp.Error == nil || resp.Error.Code != a2a.ErrCodeInvalidRequest {
			t.Fatalf("expected ErrCodeInvalidRequest (-32600) for context cardinality violation, got %+v", resp.Error)
		}
		if !strings.Contains(resp.Error.Message, "already has an active task") {
			t.Errorf("expected message mentioning existing active task, got %s", resp.Error.Message)
		}
	})

	t.Run("cannot reuse terminal task ID", func(t *testing.T) {
		store := a2a.NewMemoryTaskStore()
		handler := a2a.NewHandler(store)

		terminalTask := &a2a.Task{
			ID:        "task-dead",
			ContextID: "ctx-reuse",
			Status:    a2a.TaskStatus{State: a2a.TaskStateCompleted},
		}
		store.SaveTask(terminalTask)

		payload := `{
			"jsonrpc": "2.0",
			"id": "reuse-1",
			"method": "SendMessage",
			"params": {
				"message": {
					"messageId": "msg-reuse",
					"contextId": "ctx-reuse",
					"taskId": "task-dead",
					"parts": [{"text": "@Quorum retry dead task"}]
				}
			}
		}`

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(payload))
		handler.ServeHTTP(w, r)

		resp := decodeResponse(t, w.Body)
		if resp.Error == nil || resp.Error.Code != a2a.ErrCodeInvalidRequest {
			t.Fatalf("expected ErrCodeInvalidRequest (-32600) on terminal task reuse, got %+v", resp.Error)
		}
	})

	t.Run("retry after terminal task in same context creates new task starting at SUBMITTED", func(t *testing.T) {
		store := a2a.NewMemoryTaskStore()
		handler := a2a.NewHandler(store)

		terminalTask := &a2a.Task{
			ID:        "task-prior-terminal",
			ContextID: "ctx-retry",
			Status:    a2a.TaskStatus{State: a2a.TaskStateCompleted},
		}
		store.SaveTask(terminalTask)

		// User retries in same context ctx-retry without specifying dead task ID
		payload := `{
			"jsonrpc": "2.0",
			"id": "retry-success",
			"method": "SendMessage",
			"params": {
				"message": {
					"messageId": "msg-retry-new",
					"contextId": "ctx-retry",
					"parts": [{"text": "@Quorum re-investigate"}]
				}
			}
		}`

		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(payload))
		handler.ServeHTTP(w, r)

		resp := decodeResponse(t, w.Body)
		if resp.Error != nil {
			t.Fatalf("unexpected error: %+v", resp.Error)
		}

		resBytes, _ := json.Marshal(resp.Result)
		var streamRes a2a.StreamResponse
		_ = json.Unmarshal(resBytes, &streamRes)

		if streamRes.Task.ID == "task-prior-terminal" {
			t.Error("expected new task ID, got reused terminal task ID")
		}
		if streamRes.Task.ContextID != "ctx-retry" {
			t.Errorf("expected contextId ctx-retry, got %s", streamRes.Task.ContextID)
		}

		// Verify store holds both tasks for ctx-retry
		tasks := store.GetTasksForContext("ctx-retry")
		if len(tasks) != 2 {
			t.Errorf("expected 2 tasks in store for ctx-retry, got %d", len(tasks))
		}
	})
}

// ----------------------------------------------------------------------------
// 8. P1-05: SSE Streamer, Keepalive, Disconnect, and SubscribeToTask Resume
// ----------------------------------------------------------------------------

// syncSSEWriter is a thread-safe http.ResponseWriter + http.Flusher for concurrent SSE tests.
type syncSSEWriter struct {
	mu      sync.Mutex
	headers http.Header
	code    int
	buf     bytes.Buffer
	flushes int
	onFlush func(current string)
}

func newSyncSSEWriter(onFlush func(string)) *syncSSEWriter {
	return &syncSSEWriter{
		headers: make(http.Header),
		onFlush: onFlush,
	}
}

func (s *syncSSEWriter) Header() http.Header { return s.headers }
func (s *syncSSEWriter) WriteHeader(code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.code = code
}
func (s *syncSSEWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}
func (s *syncSSEWriter) Flush() {
	s.mu.Lock()
	s.flushes++
	snapshot := s.buf.String()
	cb := s.onFlush
	s.mu.Unlock()
	if cb != nil {
		cb(snapshot)
	}
}
func (s *syncSSEWriter) BodyString() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func parseSSEEvents(t *testing.T, raw string) []a2a.StreamResponse {
	t.Helper()
	var events []a2a.StreamResponse
	for _, line := range strings.Split(raw, "\n") {
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		jsonPart := strings.TrimPrefix(line, "data: ")
		var resp a2a.JSONRPCResponse
		if err := json.Unmarshal([]byte(jsonPart), &resp); err != nil {
			t.Fatalf("invalid SSE JSON-RPC chunk %q: %v", jsonPart, err)
		}
		resBytes, _ := json.Marshal(resp.Result)
		var sr a2a.StreamResponse
		if err := json.Unmarshal(resBytes, &sr); err != nil {
			t.Fatalf("invalid StreamResponse %q: %v", string(resBytes), err)
		}
		events = append(events, sr)
	}
	return events
}

func TestSSE_NormalStreamOrderAndClose(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)

	payload := `{
		"jsonrpc": "2.0",
		"id": "sse-normal-1",
		"method": "SendStreamingMessage",
		"params": {
			"message": {
				"messageId": "msg-sse-1",
				"contextId": "ctx-sse-1",
				"taskId": "task-sse-1",
				"parts": [{"text": "@Quorum investigate CX-13"}]
			}
		}
	}`

	w := newSyncSSEWriter(nil)
	r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(payload))
	handler.ServeHTTP(w, r)

	events := parseSSEEvents(t, w.BodyString())
	if len(events) != 4 {
		t.Fatalf("expected 4 SSE events (Task, Working, Artifact, Completed), got %d", len(events))
	}
	if events[0].Task == nil || events[0].Task.Status.State != a2a.TaskStateSubmitted {
		t.Errorf("first event must be Task in TASK_STATE_SUBMITTED, got %+v", events[0])
	}
	if events[1].StatusUpdate == nil || events[1].StatusUpdate.Status.State != a2a.TaskStateWorking {
		t.Errorf("second event must be WORKING statusUpdate, got %+v", events[1])
	}
	if events[2].ArtifactUpdate == nil || events[2].ArtifactUpdate.Artifact == nil {
		t.Errorf("third event must be artifactUpdate, got %+v", events[2])
	}
	if events[3].StatusUpdate == nil || events[3].StatusUpdate.Status.State != a2a.TaskStateCompleted {
		t.Errorf("fourth event must be COMPLETED statusUpdate, got %+v", events[3])
	}
}

func TestSSE_KeepaliveHeartbeat(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandlerWithConfig(store, a2a.StreamConfig{
		KeepaliveInterval:    15 * time.Millisecond,
		SubscriberBufferSize: 16,
	})

	gate := make(chan struct{})
	handler.SetStreamRunner(func(_ context.Context, taskID, contextID string, _ a2a.InboundMessageParams, publish func(a2a.StreamResponse)) {
		<-gate
		msg := a2a.MakeMessage("ROLE_AGENT", "Done after keepalive", taskID, contextID)
		_, _ = store.UpdateStatus(taskID, a2a.TaskStateCompleted, msg)
		publish(a2a.StreamResponse{
			StatusUpdate: &a2a.StatusUpdateEvent{
				TaskID:    taskID,
				ContextID: contextID,
				Status:    a2a.TaskStatus{State: a2a.TaskStateCompleted, Message: msg},
			},
		})
	})

	keepaliveSeen := make(chan struct{})
	var once sync.Once
	w := newSyncSSEWriter(func(snapshot string) {
		if strings.Contains(snapshot, ": keepalive\n\n") {
			once.Do(func() { close(keepaliveSeen) })
		}
	})

	payload := `{
		"jsonrpc": "2.0",
		"id": "sse-ka-1",
		"method": "SendStreamingMessage",
		"params": {"message": {"messageId": "m-ka", "parts": [{"text": "check"}]}}
	}`
	r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(payload))

	done := make(chan struct{})
	go func() {
		handler.ServeHTTP(w, r)
		close(done)
	}()

	select {
	case <-keepaliveSeen:
		close(gate)
	case <-time.After(2 * time.Second):
		close(gate)
		t.Fatal("timed out waiting for SSE keepalive heartbeat")
	}

	<-done
	if !strings.Contains(w.BodyString(), "TASK_STATE_COMPLETED") {
		t.Errorf("expected stream to finish with TASK_STATE_COMPLETED after keepalive")
	}
}

func TestSSE_ClientDisconnectCompletesBackgroundWork(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)

	workingSent := make(chan struct{})
	releaseCompletion := make(chan struct{})
	taskFinished := make(chan struct{})

	handler.SetStreamRunner(func(_ context.Context, taskID, contextID string, _ a2a.InboundMessageParams, publish func(a2a.StreamResponse)) {
		defer close(taskFinished)
		wMsg := a2a.MakeMessage("ROLE_AGENT", "Working", taskID, contextID)
		_, _ = store.UpdateStatus(taskID, a2a.TaskStateWorking, wMsg)
		publish(a2a.StreamResponse{
			StatusUpdate: &a2a.StatusUpdateEvent{
				TaskID:    taskID,
				ContextID: contextID,
				Status:    a2a.TaskStatus{State: a2a.TaskStateWorking, Message: wMsg},
			},
		})
		close(workingSent)

		<-releaseCompletion
		cMsg := a2a.MakeMessage("ROLE_AGENT", "Finished after disconnect", taskID, contextID)
		_, _ = store.UpdateStatus(taskID, a2a.TaskStateCompleted, cMsg)
		publish(a2a.StreamResponse{
			StatusUpdate: &a2a.StatusUpdateEvent{
				TaskID:    taskID,
				ContextID: contextID,
				Status:    a2a.TaskStatus{State: a2a.TaskStateCompleted, Message: cMsg},
			},
		})
	})

	ctx, cancel := context.WithCancel(context.Background())
	w := newSyncSSEWriter(nil)
	r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(`{
		"jsonrpc": "2.0",
		"id": "sse-disc-1",
		"method": "SendStreamingMessage",
		"params": {"message": {"messageId": "m-disc", "taskId": "task-disc-1", "contextId": "ctx-disc-1", "parts": [{"text": "run"}]}}
	}`)).WithContext(ctx)

	streamClosed := make(chan struct{})
	go func() {
		handler.ServeHTTP(w, r)
		close(streamClosed)
	}()

	<-workingSent
	// Simulate client dropping connection mid-stream
	cancel()

	select {
	case <-streamClosed:
	case <-time.After(2 * time.Second):
		t.Fatal("stream did not close promptly after client disconnect")
	}

	// Let background runner finish; verify store reaches COMPLETED despite disconnect
	close(releaseCompletion)
	<-taskFinished

	task, found := store.GetTask("task-disc-1")
	if !found || task.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("expected background task to finish in COMPLETED state, got %+v (found=%v)", task, found)
	}
	if len(store.GetEvents("task-disc-1")) != 3 {
		t.Errorf("expected all 3 events persisted in store, got %d", len(store.GetEvents("task-disc-1")))
	}
}

func TestSSE_SubscribeToTaskResumeNoDuplicateWork(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)

	var execCount int32
	workingPublished := make(chan struct{})
	resumeGate := make(chan struct{})

	handler.SetStreamRunner(func(_ context.Context, taskID, contextID string, _ a2a.InboundMessageParams, publish func(a2a.StreamResponse)) {
		atomic.AddInt32(&execCount, 1)

		wMsg := a2a.MakeMessage("ROLE_AGENT", "Working step", taskID, contextID)
		_, _ = store.UpdateStatus(taskID, a2a.TaskStateWorking, wMsg)
		publish(a2a.StreamResponse{
			StatusUpdate: &a2a.StatusUpdateEvent{
				TaskID:    taskID,
				ContextID: contextID,
				Status:    a2a.TaskStatus{State: a2a.TaskStateWorking, Message: wMsg},
			},
		})
		close(workingPublished)

		<-resumeGate

		publish(a2a.StreamResponse{
			ArtifactUpdate: &a2a.ArtifactUpdateEvent{
				TaskID:    taskID,
				ContextID: contextID,
				Artifact:  &a2a.Artifact{ArtifactID: "art-resume", Name: "Findings", Parts: []a2a.Part{{Text: "ok"}}},
			},
		})
		cMsg := a2a.MakeMessage("ROLE_AGENT", "All done", taskID, contextID)
		_, _ = store.UpdateStatus(taskID, a2a.TaskStateCompleted, cMsg)
		publish(a2a.StreamResponse{
			StatusUpdate: &a2a.StatusUpdateEvent{
				TaskID:    taskID,
				ContextID: contextID,
				Status:    a2a.TaskStatus{State: a2a.TaskStateCompleted, Message: cMsg},
			},
		})
	})

	// 1. Start initial SendStreamingMessage and disconnect after WORKING
	ctx1, cancel1 := context.WithCancel(context.Background())
	w1 := newSyncSSEWriter(nil)
	r1 := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(`{
		"jsonrpc": "2.0",
		"id": "init-1",
		"method": "SendStreamingMessage",
		"params": {"message": {"messageId": "m-res", "taskId": "task-res-1", "contextId": "ctx-res-1", "parts": [{"text": "go"}]}}
	}`)).WithContext(ctx1)

	done1 := make(chan struct{})
	go func() {
		handler.ServeHTTP(w1, r1)
		close(done1)
	}()

	<-workingPublished
	cancel1()
	<-done1

	// 2. Client reconnects with SubscribeToTask while task is still WORKING
	subReady := make(chan struct{})
	var subOnce sync.Once
	w2 := newSyncSSEWriter(func(snapshot string) {
		if strings.Contains(snapshot, "task-res-1") {
			subOnce.Do(func() { close(subReady) })
		}
	})
	r2 := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(`{
		"jsonrpc": "2.0",
		"id": "sub-res-1",
		"method": "SubscribeToTask",
		"params": {"id": "task-res-1"}
	}`))

	done2 := make(chan struct{})
	go func() {
		handler.ServeHTTP(w2, r2)
		close(done2)
	}()

	// Wait until SubscribeToTask has flushed initial Task + WORKING history, then unblock completion
	<-subReady
	close(resumeGate)

	select {
	case <-done2:
	case <-time.After(2 * time.Second):
		t.Fatal("SubscribeToTask stream did not close on terminal completion")
	}

	// Verify runner executed exactly once (zero duplicate work)
	if got := atomic.LoadInt32(&execCount); got != 1 {
		t.Fatalf("expected runner to execute once, got %d", got)
	}

	// Verify SubscribeToTask stream starts with Task snapshot (WORKING), replays history once,
	// then delivers live ArtifactUpdate and COMPLETED with zero duplicates.
	events := parseSSEEvents(t, w2.BodyString())
	if len(events) != 4 {
		t.Fatalf("expected 4 events on resumed stream (Task snapshot, Working history, Live Artifact, Live Completed), got %d: %+v", len(events), events)
	}
	if events[0].Task == nil || events[0].Task.ID != "task-res-1" {
		t.Errorf("first event of SubscribeToTask must be current Task snapshot, got %+v", events[0])
	}
	if events[1].StatusUpdate == nil || events[1].StatusUpdate.Status.State != a2a.TaskStateWorking {
		t.Errorf("second event should be WORKING statusUpdate, got %+v", events[1])
	}
	if events[2].ArtifactUpdate == nil || events[2].ArtifactUpdate.Artifact.ArtifactID != "art-resume" {
		t.Errorf("third event should be live artifactUpdate, got %+v", events[2])
	}
	if events[3].StatusUpdate == nil || events[3].StatusUpdate.Status.State != a2a.TaskStateCompleted {
		t.Errorf("fourth event should be live COMPLETED statusUpdate, got %+v", events[3])
	}
}

// ----------------------------------------------------------------------------
// 9. P1-06: Caller Identity Mismatch, Cross-User & Cross-Tenant Isolation
// ----------------------------------------------------------------------------

func TestSecurity_IdentityMismatchFailsClosed(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)

	caller := &auth.CallerIdentity{
		InstallationID: "install-1",
		CloudID:        "cloud-1",
		UserAccountID:  "acct-bob",
	}

	payload := `{
		"jsonrpc": "2.0",
		"id": "spoof-1",
		"method": "SendMessage",
		"params": {
			"message": {
				"messageId": "msg-spoof",
				"taskId": "task-spoof",
				"parts": [
					{"text": "@Quorum investigate"},
					{"data": {"userAccountId": "acct-alice"}}
				]
			}
		}
	}`

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(payload))
	r = r.WithContext(auth.WithCaller(r.Context(), caller))

	handler.ServeHTTP(w, r)

	resp := decodeResponse(t, w.Body)
	if resp.Error == nil || resp.Error.Code != a2a.ErrCodeUnauthorized {
		t.Fatalf("expected ErrCodeUnauthorized (-32000) on identity mismatch, got %+v", resp.Error)
	}
	if _, found := store.GetTask("task-spoof"); found {
		t.Fatal("task should not have been created after identity mismatch")
	}
}

func TestSecurity_CrossUserAndCrossTenantAccessFailsClosed(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)

	alice := &auth.CallerIdentity{
		InstallationID: "install-1",
		CloudID:        "cloud-1",
		UserAccountID:  "acct-alice",
	}
	bobSameSite := &auth.CallerIdentity{
		InstallationID: "install-1",
		CloudID:        "cloud-1",
		UserAccountID:  "acct-bob",
	}
	otherTenant := &auth.CallerIdentity{
		InstallationID: "install-2",
		CloudID:        "cloud-2",
		UserAccountID:  "acct-alice",
	}

	// Alice creates an active task in ctx-alice
	store.SaveTask(&a2a.Task{
		ID:        "task-alice-1",
		ContextID: "ctx-alice",
		Status:    a2a.TaskStatus{State: a2a.TaskStateInputRequired},
		Owner: &a2a.TaskOwner{
			InstallationID: alice.InstallationID,
			CloudID:        alice.CloudID,
			UserAccountID:  alice.UserAccountID,
		},
	})

	callAs := func(caller *auth.CallerIdentity, body string) a2a.JSONRPCResponse {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(body))
		if caller != nil {
			r = r.WithContext(auth.WithCaller(r.Context(), caller))
		}
		handler.ServeHTTP(w, r)
		return decodeResponse(t, w.Body)
	}

	// 1. Bob (same site) cannot GetTask, SubscribeToTask, CancelTask, or follow-up on Alice's context
	for _, tc := range []struct {
		name string
		body string
	}{
		{"GetTask", `{"jsonrpc":"2.0","id":"1","method":"GetTask","params":{"id":"task-alice-1"}}`},
		{"SubscribeToTask", `{"jsonrpc":"2.0","id":"2","method":"SubscribeToTask","params":{"id":"task-alice-1"}}`},
		{"CancelTask", `{"jsonrpc":"2.0","id":"3","method":"CancelTask","params":{"id":"task-alice-1"}}`},
		{"ContextFollowUp", `{"jsonrpc":"2.0","id":"4","method":"SendMessage","params":{"message":{"messageId":"m","contextId":"ctx-alice","parts":[{"text":"APPROVE"}]}}}`},
	} {
		t.Run("bob_blocked_"+tc.name, func(t *testing.T) {
			resp := callAs(bobSameSite, tc.body)
			if resp.Error == nil || resp.Error.Code != a2a.ErrCodeUnauthorized {
				t.Fatalf("expected ErrCodeUnauthorized (-32000), got %+v", resp.Error)
			}
		})
	}

	// 2. Other tenant cannot GetTask even with same UserAccountID
	t.Run("other_tenant_blocked_GetTask", func(t *testing.T) {
		resp := callAs(otherTenant, `{"jsonrpc":"2.0","id":"5","method":"GetTask","params":{"id":"task-alice-1"}}`)
		if resp.Error == nil || resp.Error.Code != a2a.ErrCodeUnauthorized {
			t.Fatalf("expected ErrCodeUnauthorized (-32000), got %+v", resp.Error)
		}
	})

	// 3. Unauthenticated caller cannot access owned task
	t.Run("unauthenticated_blocked_GetTask", func(t *testing.T) {
		resp := callAs(nil, `{"jsonrpc":"2.0","id":"6","method":"GetTask","params":{"id":"task-alice-1"}}`)
		if resp.Error == nil || resp.Error.Code != a2a.ErrCodeUnauthorized {
			t.Fatalf("expected ErrCodeUnauthorized (-32000), got %+v", resp.Error)
		}
	})

	// 4. Alice herself succeeds
	t.Run("alice_allowed_GetTask", func(t *testing.T) {
		resp := callAs(alice, `{"jsonrpc":"2.0","id":"7","method":"GetTask","params":{"id":"task-alice-1"}}`)
		if resp.Error != nil {
			t.Fatalf("expected Alice to access her own task, got error %+v", resp.Error)
		}
	})
}

func TestSecurity_RequestBodyCap(t *testing.T) {
	handler := a2a.NewHandler(nil)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(strings.Repeat("x", 128)))
	r.Body = http.MaxBytesReader(w, r.Body, 32)

	handler.ServeHTTP(w, r)

	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 Request Entity Too Large, got %d", w.Code)
	}
}

// ----------------------------------------------------------------------------
// 10. P1-07: Message Idempotency
// ----------------------------------------------------------------------------

func TestIdempotency_SendMessageReplay(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)

	alice := &auth.CallerIdentity{
		InstallationID: "install-1",
		CloudID:        "cloud-1",
		UserAccountID:  "acct-alice",
	}

	payload := `{
		"jsonrpc": "2.0",
		"id": "idem-sync-1",
		"method": "SendMessage",
		"params": {
			"message": {
				"messageId": "msg-idem-sync-1",
				"contextId": "ctx-idem-sync",
				"parts": [{"text": "@Quorum investigate"}]
			}
		}
	}`

	call := func(caller *auth.CallerIdentity) a2a.StreamResponse {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(payload))
		r = r.WithContext(auth.WithCaller(r.Context(), caller))
		handler.ServeHTTP(w, r)
		resp := decodeResponse(t, w.Body)
		if resp.Error != nil {
			t.Fatalf("unexpected error: %+v", resp.Error)
		}
		b, _ := json.Marshal(resp.Result)
		var sr a2a.StreamResponse
		_ = json.Unmarshal(b, &sr)
		return sr
	}

	first := call(alice)
	second := call(alice)

	if first.Task == nil || second.Task == nil {
		t.Fatalf("expected tasks in both responses")
	}
	if first.Task.ID != second.Task.ID {
		t.Errorf("replay created a new task %s instead of returning existing %s", second.Task.ID, first.Task.ID)
	}
	if tasks := store.GetTasksForContext("ctx-idem-sync"); len(tasks) != 1 {
		t.Errorf("expected exactly 1 task in context after replay, got %d", len(tasks))
	}

	// Different user with the same messageId must NOT collide with Alice's task
	bob := &auth.CallerIdentity{
		InstallationID: "install-1",
		CloudID:        "cloud-1",
		UserAccountID:  "acct-bob",
	}
	bobPayload := strings.ReplaceAll(payload, "ctx-idem-sync", "ctx-idem-bob")
	wBob := httptest.NewRecorder()
	rBob := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(bobPayload))
	rBob = rBob.WithContext(auth.WithCaller(rBob.Context(), bob))
	handler.ServeHTTP(wBob, rBob)
	respBob := decodeResponse(t, wBob.Body)
	if respBob.Error != nil {
		t.Fatalf("expected Bob with own context to succeed, got %+v", respBob.Error)
	}
	bBob, _ := json.Marshal(respBob.Result)
	var srBob a2a.StreamResponse
	_ = json.Unmarshal(bBob, &srBob)
	if srBob.Task.ID == first.Task.ID {
		t.Errorf("Bob's task ID should be distinct from Alice's task ID")
	}
}

func TestIdempotency_SendStreamingMessageReplayDispatchesNothingNew(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)

	var execCount int32
	workingStarted := make(chan struct{})
	allowFinish := make(chan struct{})

	handler.SetStreamRunner(func(_ context.Context, taskID, contextID string, _ a2a.InboundMessageParams, publish func(a2a.StreamResponse)) {
		atomic.AddInt32(&execCount, 1)

		wMsg := a2a.MakeMessage("ROLE_AGENT", "Working", taskID, contextID)
		_, _ = store.UpdateStatus(taskID, a2a.TaskStateWorking, wMsg)
		publish(a2a.StreamResponse{
			StatusUpdate: &a2a.StatusUpdateEvent{
				TaskID:    taskID,
				ContextID: contextID,
				Status:    a2a.TaskStatus{State: a2a.TaskStateWorking, Message: wMsg},
			},
		})
		close(workingStarted)

		<-allowFinish

		cMsg := a2a.MakeMessage("ROLE_AGENT", "Done", taskID, contextID)
		_, _ = store.UpdateStatus(taskID, a2a.TaskStateCompleted, cMsg)
		publish(a2a.StreamResponse{
			StatusUpdate: &a2a.StatusUpdateEvent{
				TaskID:    taskID,
				ContextID: contextID,
				Status:    a2a.TaskStatus{State: a2a.TaskStateCompleted, Message: cMsg},
			},
		})
	})

	payload := `{
		"jsonrpc": "2.0",
		"id": "idem-stream-1",
		"method": "SendStreamingMessage",
		"params": {
			"message": {
				"messageId": "msg-idem-stream-1",
				"contextId": "ctx-idem-stream",
				"parts": [{"text": "@Quorum investigate"}]
			}
		}
	}`

	// 1. Initial call starts running
	w1 := newSyncSSEWriter(nil)
	r1 := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(payload))
	done1 := make(chan struct{})
	go func() {
		handler.ServeHTTP(w1, r1)
		close(done1)
	}()

	<-workingStarted

	// 2. Replay same messageId WHILE task is still WORKING -> attaches to existing stream, dispatches nothing new
	w2 := newSyncSSEWriter(nil)
	r2 := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(payload))
	done2 := make(chan struct{})
	go func() {
		handler.ServeHTTP(w2, r2)
		close(done2)
	}()

	// Unblock completion
	close(allowFinish)
	<-done1
	<-done2

	if got := atomic.LoadInt32(&execCount); got != 1 {
		t.Fatalf("expected runner to execute exactly once across replay, got %d", got)
	}

	// 3. Replay same messageId AFTER task is COMPLETED -> returns existing terminal task, still execCount == 1
	w3 := newSyncSSEWriter(nil)
	r3 := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(payload))
	handler.ServeHTTP(w3, r3)

	if got := atomic.LoadInt32(&execCount); got != 1 {
		t.Fatalf("expected runner to remain at 1 after terminal replay, got %d", got)
	}
	events3 := parseSSEEvents(t, w3.BodyString())
	if len(events3) != 1 || events3[0].Task == nil || events3[0].Task.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("expected terminal replay to emit single COMPLETED Task snapshot, got %+v", events3)
	}
}

func TestHandler_SanitizesPanelSnapshotFromOutboundA2A(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)

	task := &a2a.Task{
		ID:        "task-panel-strip",
		ContextID: "ctx-panel-strip",
		Status: a2a.TaskStatus{
			State:   a2a.TaskStateInputRequired,
			Message: a2a.MakeMessage("ROLE_AGENT", "Approve?", "task-panel-strip", "ctx-panel-strip"),
		},
		Metadata: map[string]interface{}{
			"issueKey":      "ITO-9642",
			"proposalHash":  "abc123",
			"panelSnapshot": map[string]interface{}{"findings": []string{"ev-1"}},
		},
	}
	store.SaveTask(task)

	// 1. GetTask must strip internal panelSnapshot while preserving public metadata
	reqGet := `{"jsonrpc":"2.0","id":1,"method":"GetTask","params":{"id":"task-panel-strip"}}`
	wGet := httptest.NewRecorder()
	handler.ServeHTTP(wGet, httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(reqGet)))
	respGet := decodeResponse(t, wGet.Body)
	rawBytes, _ := json.Marshal(respGet.Result)
	if strings.Contains(string(rawBytes), "panelSnapshot") {
		t.Fatalf("expected GetTask response to omit internal panelSnapshot, got: %s", string(rawBytes))
	}
	if !strings.Contains(string(rawBytes), "ITO-9642") || !strings.Contains(string(rawBytes), "abc123") {
		t.Fatalf("expected GetTask response to preserve issueKey/proposalHash, got: %s", string(rawBytes))
	}

	// 2. Resuming INPUT_REQUIRED via SendStreamingMessage must also omit panelSnapshot on initial Task snapshot
	handler.SetStreamRunner(func(_ context.Context, taskID, contextID string, _ a2a.InboundMessageParams, publish func(a2a.StreamResponse)) {
		done := a2a.MakeMessage("ROLE_AGENT", "Approved", taskID, contextID)
		_, _ = store.UpdateStatus(taskID, a2a.TaskStateCompleted, done)
		publish(a2a.StreamResponse{
			StatusUpdate: &a2a.StatusUpdateEvent{
				TaskID:    taskID,
				ContextID: contextID,
				Status:    a2a.TaskStatus{State: a2a.TaskStateCompleted, Message: done},
			},
		})
	})

	reqStream := `{
		"jsonrpc":"2.0",
		"id":2,
		"method":"SendStreamingMessage",
		"params":{
			"message":{
				"messageId":"msg-approve-strip",
				"contextId":"ctx-panel-strip",
				"role":"ROLE_USER",
				"parts":[{"text":"APPROVE CONFIRM-123456"}]
			}
		}
	}`
	wStream := newSyncSSEWriter(nil)
	handler.ServeHTTP(wStream, httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(reqStream)))
	if strings.Contains(wStream.BodyString(), "panelSnapshot") {
		t.Fatalf("expected resumed SSE stream to omit internal panelSnapshot, got: %s", wStream.BodyString())
	}

	// 3. Underlying store must still retain panelSnapshot for GET /api/panel
	stored, ok := store.GetTask("task-panel-strip")
	if !ok || stored.Metadata["panelSnapshot"] == nil {
		t.Fatalf("expected backing store to retain panelSnapshot")
	}
}

func TestHandler_ResumeInputRequiredEmitsWorkingWithoutStaleMessage(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)

	staleText := "Approval not accepted: missing required advisory acknowledgement: notify-db-owner-notice"
	task := &a2a.Task{
		ID:        "task-resume-stale",
		ContextID: "ctx-resume-stale",
		Status: a2a.TaskStatus{
			State:   a2a.TaskStateInputRequired,
			Message: a2a.MakeMessage("ROLE_AGENT", staleText, "task-resume-stale", "ctx-resume-stale"),
		},
	}
	store.SaveTask(task)

	handler.SetStreamRunner(func(_ context.Context, taskID, contextID string, _ a2a.InboundMessageParams, publish func(a2a.StreamResponse)) {
		done := a2a.MakeMessage("ROLE_AGENT", "Simulated Remediation Complete", taskID, contextID)
		_, _ = store.UpdateStatus(taskID, a2a.TaskStateCompleted, done)
		publish(a2a.StreamResponse{
			StatusUpdate: &a2a.StatusUpdateEvent{
				TaskID:    taskID,
				ContextID: contextID,
				Status:    a2a.TaskStatus{State: a2a.TaskStateCompleted, Message: done},
			},
		})
	})

	reqStream := `{
		"jsonrpc":"2.0",
		"id":1,
		"method":"SendStreamingMessage",
		"params":{
			"message":{
				"messageId":"msg-resume-ok",
				"contextId":"ctx-resume-stale",
				"role":"ROLE_USER",
				"parts":[{"text":"APPROVE CONFIRM-123456 ACK notify-db-owner-notice"}]
			}
		}
	}`
	w := newSyncSSEWriter(nil)
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(reqStream)))

	events := parseSSEEvents(t, w.BodyString())
	if len(events) < 2 {
		t.Fatalf("expected at least 2 SSE events, got %d (%s)", len(events), w.BodyString())
	}
	if events[0].Task == nil {
		t.Fatalf("expected first event to be Task snapshot, got %+v", events[0])
	}
	if events[0].Task.Status.State != a2a.TaskStateWorking {
		t.Fatalf("expected resumed Task snapshot state WORKING, got %s", events[0].Task.Status.State)
	}
	if events[0].Task.Status.Message != nil && len(events[0].Task.Status.Message.Parts) > 0 {
		if strings.Contains(events[0].Task.Status.Message.Parts[0].Text, "Approval not accepted") {
			t.Fatalf("stale INPUT_REQUIRED message leaked into resumed stream: %s", events[0].Task.Status.Message.Parts[0].Text)
		}
	}
	last := events[len(events)-1]
	if last.StatusUpdate == nil || last.StatusUpdate.Status.State != a2a.TaskStateCompleted {
		t.Fatalf("expected final event to be COMPLETED, got %+v", last)
	}
}
