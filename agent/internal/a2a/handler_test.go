package a2a_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"quorum/agent/internal/a2a"
)

func TestHandler_MethodNotFound(t *testing.T) {
	handler := a2a.NewHandler(nil)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", nil)

	req := &a2a.JSONRPCRequest{
		JSONRPC: "2.0",
		ID:      "test-1",
		Method:  "UnknownMethod",
	}

	handler.Dispatch(w, r, req)

	var resp a2a.JSONRPCResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}

	if resp.Error == nil {
		t.Fatal("expected error, got nil")
	}
	if resp.Error.Code != a2a.ErrCodeMethodNotFound {
		t.Errorf("expected code %d, got %d", a2a.ErrCodeMethodNotFound, resp.Error.Code)
	}
}

func TestHandler_GetTask(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)

	task := &a2a.Task{
		ID:        "task-123",
		ContextID: "ctx-123",
		Status: a2a.TaskStatus{
			State: a2a.TaskStateWorking,
		},
	}
	store.SaveTask(task)

	t.Run("found", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", nil)
		req := &a2a.JSONRPCRequest{
			JSONRPC: "2.0",
			ID:      "test-get",
			Method:  "GetTask",
			Params:  json.RawMessage(`{"id":"task-123"}`),
		}

		handler.Dispatch(w, r, req)

		var resp a2a.JSONRPCResponse
		if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if resp.Error != nil {
			t.Fatalf("unexpected error: %+v", resp.Error)
		}

		resBytes, _ := json.Marshal(resp.Result)
		var gotTask a2a.Task
		_ = json.Unmarshal(resBytes, &gotTask)
		if gotTask.ID != "task-123" {
			t.Errorf("expected task-123, got %s", gotTask.ID)
		}
		if gotTask.Status.State != a2a.TaskStateWorking {
			t.Errorf("expected working, got %s", gotTask.Status.State)
		}
	})

	t.Run("not found", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", nil)
		req := &a2a.JSONRPCRequest{
			JSONRPC: "2.0",
			ID:      "test-get-missing",
			Method:  "GetTask",
			Params:  json.RawMessage(`{"id":"task-999"}`),
		}

		handler.Dispatch(w, r, req)

		var resp a2a.JSONRPCResponse
		_ = json.NewDecoder(w.Body).Decode(&resp)
		if resp.Error == nil || resp.Error.Code != a2a.ErrCodeTaskNotFound {
			t.Errorf("expected code %d, got %+v", a2a.ErrCodeTaskNotFound, resp.Error)
		}
	})
}

func TestHandler_CancelTask(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)

	activeTask := &a2a.Task{
		ID:        "active-task",
		ContextID: "ctx-1",
		Status: a2a.TaskStatus{
			State: a2a.TaskStateWorking,
		},
	}
	terminalTask := &a2a.Task{
		ID:        "terminal-task",
		ContextID: "ctx-1",
		Status: a2a.TaskStatus{
			State: a2a.TaskStateCompleted,
		},
	}
	store.SaveTask(activeTask)
	store.SaveTask(terminalTask)

	t.Run("cancel active task succeeds", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", nil)
		req := &a2a.JSONRPCRequest{
			JSONRPC: "2.0",
			ID:      "cancel-1",
			Method:  "CancelTask",
			Params:  json.RawMessage(`{"id":"active-task"}`),
		}

		handler.Dispatch(w, r, req)

		var resp a2a.JSONRPCResponse
		_ = json.NewDecoder(w.Body).Decode(&resp)
		if resp.Error != nil {
			t.Fatalf("unexpected error: %+v", resp.Error)
		}

		resBytes, _ := json.Marshal(resp.Result)
		var gotTask a2a.Task
		_ = json.Unmarshal(resBytes, &gotTask)
		if gotTask.Status.State != a2a.TaskStateCanceled {
			t.Errorf("expected TASK_STATE_CANCELED, got %s", gotTask.Status.State)
		}
	})

	t.Run("cancel terminal task returns ErrCodeTaskNotCancelable (-32002)", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", nil)
		req := &a2a.JSONRPCRequest{
			JSONRPC: "2.0",
			ID:      "cancel-2",
			Method:  "CancelTask",
			Params:  json.RawMessage(`{"id":"terminal-task"}`),
		}

		handler.Dispatch(w, r, req)

		var resp a2a.JSONRPCResponse
		_ = json.NewDecoder(w.Body).Decode(&resp)
		if resp.Error == nil || resp.Error.Code != a2a.ErrCodeTaskNotCancelable {
			t.Errorf("expected code %d, got %+v", a2a.ErrCodeTaskNotCancelable, resp.Error)
		}
	})
}

func TestHandler_SubscribeToTask(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)

	terminalTask := &a2a.Task{
		ID:        "completed-task",
		ContextID: "ctx-1",
		Status: a2a.TaskStatus{
			State: a2a.TaskStateCompleted,
		},
	}
	activeTask := &a2a.Task{
		ID:        "active-task-sub",
		ContextID: "ctx-1",
		Status: a2a.TaskStatus{
			State: a2a.TaskStateWorking,
		},
	}
	store.SaveTask(terminalTask)
	store.SaveTask(activeTask)

	t.Run("subscribe to terminal task returns ErrCodeUnsupportedOperation (-32004)", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", nil)
		req := &a2a.JSONRPCRequest{
			JSONRPC: "2.0",
			ID:      "sub-1",
			Method:  "SubscribeToTask",
			Params:  json.RawMessage(`{"id":"completed-task"}`),
		}

		handler.Dispatch(w, r, req)

		var resp a2a.JSONRPCResponse
		_ = json.NewDecoder(w.Body).Decode(&resp)
		if resp.Error == nil || resp.Error.Code != a2a.ErrCodeUnsupportedOperation {
			t.Errorf("expected code %d, got %+v", a2a.ErrCodeUnsupportedOperation, resp.Error)
		}
	})

	t.Run("subscribe to active task streams current snapshot", func(t *testing.T) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", nil)
		req := &a2a.JSONRPCRequest{
			JSONRPC: "2.0",
			ID:      "sub-2",
			Method:  "SubscribeToTask",
			Params:  json.RawMessage(`{"id":"active-task-sub"}`),
		}

		handler.Dispatch(w, r, req)

		body := w.Body.String()
		if !strings.Contains(body, "data: ") {
			t.Fatalf("expected SSE data chunk, got: %s", body)
		}
		if !strings.Contains(body, "active-task-sub") {
			t.Errorf("expected active-task-sub in stream, got: %s", body)
		}
	})
}

func TestHandler_SendStreamingMessage_InputRequired(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", nil)
	req := &a2a.JSONRPCRequest{
		JSONRPC: "2.0",
		ID:      "stream-gate",
		Method:  "SendStreamingMessage",
		Params: json.RawMessage(`{
			"message": {
				"messageId": "msg-1",
				"contextId": "ctx-gate",
				"taskId": "task-gate",
				"parts": [{"text": "@Quorum investigate and pause at gate"}]
			}
		}`),
	}

	handler.Dispatch(w, r, req)

	body := w.Body.String()
	if !strings.Contains(body, "TASK_STATE_INPUT_REQUIRED") {
		t.Errorf("expected stream to contain TASK_STATE_INPUT_REQUIRED, got: %s", body)
	}

	task, found := store.GetTask("task-gate")
	if !found {
		t.Fatal("expected task-gate in store")
	}
	if task.Status.State != a2a.TaskStateInputRequired {
		t.Errorf("expected stored state TASK_STATE_INPUT_REQUIRED, got %s", task.Status.State)
	}
}
