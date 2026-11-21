package a2a_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"quorum/agent/internal/a2a"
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
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(`{
			"jsonrpc": "2.0", "id": "sub-active", "method": "SubscribeToTask", "params": {"id": "active-sub"}
		}`))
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
