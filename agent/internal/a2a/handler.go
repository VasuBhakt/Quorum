// Package a2a provides A2A 1.0 JSON-RPC 2.0 protocol structures, task lifecycle states,
// error definitions, and message handling conforming to the Atlassian Rovo Agent Connector specification.
package a2a

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
)

// Handler processes incoming A2A JSON-RPC 2.0 requests conforming to A2A 1.0 specification.
type Handler struct {
	store TaskStore
}

// NewHandler creates a new A2A handler backed by the supplied TaskStore.
func NewHandler(store TaskStore) *Handler {
	if store == nil {
		store = NewMemoryTaskStore()
	}
	return &Handler{
		store: store,
	}
}

// WriteJSONRPCResponse writes a standard JSON-RPC 2.0 success response.
func WriteJSONRPCResponse(w http.ResponseWriter, id interface{}, result interface{}) {
	w.Header().Set("Content-Type", "application/json")
	resp := JSONRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	}
	_ = json.NewEncoder(w).Encode(resp)
}

// WriteJSONRPCError writes a standard JSON-RPC 2.0 error response with the given code and message.
func WriteJSONRPCError(w http.ResponseWriter, id interface{}, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	resp := JSONRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Error: &JSONRPCError{
			Code:    code,
			Message: message,
		},
	}
	_ = json.NewEncoder(w).Encode(resp)
}

// Dispatch routes the parsed JSON-RPC request to the appropriate method handler.
func (h *Handler) Dispatch(w http.ResponseWriter, r *http.Request, req *JSONRPCRequest) {
	switch req.Method {
	case "SendStreamingMessage":
		h.handleSendStreamingMessage(w, r, req)
	case "SendMessage":
		h.handleSendMessage(w, req)
	case "GetTask":
		h.handleGetTask(w, req)
	case "SubscribeToTask":
		h.handleSubscribeToTask(w, r, req)
	case "CancelTask":
		h.handleCancelTask(w, req)
	default:
		WriteJSONRPCError(w, req.ID, ErrCodeMethodNotFound, fmt.Sprintf("Method not found: %s", req.Method))
	}
}

func (h *Handler) handleSendStreamingMessage(w http.ResponseWriter, r *http.Request, req *JSONRPCRequest) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		WriteJSONRPCError(w, req.ID, ErrCodeInternalError, "Streaming unsupported by transport")
		return
	}

	var params InboundMessageParams
	if len(req.Params) > 0 {
		_ = json.Unmarshal(req.Params, &params)
	}

	contextID := params.Message.ContextID
	if contextID == "" {
		contextID = fmt.Sprintf("ctx-%s", NewUUID()[:8])
	}

	taskID := params.Message.TaskID
	if taskID == "" {
		taskID = fmt.Sprintf("task-%s", NewUUID()[:8])
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	sendEvent := func(res StreamResponse) {
		h.store.AppendEvent(taskID, res)
		payload := JSONRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  res,
		}
		data, _ := json.Marshal(payload)
		fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
	}

	// 1. Initial TASK_STATE_SUBMITTED snapshot
	initialTask := &Task{
		ID:        taskID,
		ContextID: contextID,
		Status: TaskStatus{
			State:   TaskStateSubmitted,
			Message: MakeMessage("ROLE_AGENT", "Task acknowledged. Starting Quorum investigation...", taskID, contextID),
		},
	}
	h.store.SaveTask(initialTask)
	sendEvent(StreamResponse{Task: initialTask})

	// 2. Transition to TASK_STATE_WORKING
	workingMsg := MakeMessage("ROLE_AGENT", "### 🔍 Quorum Specialists Active\nInvestigating metrics step-change, error log signatures, and rollback runbooks in parallel...", taskID, contextID)
	_, _ = h.store.UpdateStatus(taskID, TaskStateWorking, workingMsg)
	sendEvent(StreamResponse{
		StatusUpdate: &StatusUpdateEvent{
			TaskID:    taskID,
			ContextID: contextID,
			Status: TaskStatus{
				State:   TaskStateWorking,
				Message: workingMsg,
			},
		},
	})

	// 3. Emit Evidence Brief Artifact
	sendEvent(StreamResponse{
		ArtifactUpdate: &ArtifactUpdateEvent{
			TaskID:    taskID,
			ContextID: contextID,
			Artifact: &Artifact{
				ArtifactID:  "evidence-brief-001",
				Name:        "Quorum Diagnostic Consensus Brief",
				Description: "Evidence correlation for deployment release-2.8.1",
				Parts: []Part{
					{
						Text: "## Specialist Consensus Findings\n\n" +
							"| Specialist | Finding | Confidence | Quorum Vote |\n" +
							"|---|---|---|---|\n" +
							"| **Telemetry** | Error rate jumped 0.4% -> 7.9% post-deploy | High (p < 0.001) | SUPPORTED |\n" +
							"| **Logs** | Database connection timeout signature dominates 88% errors | High | SUPPORTED |\n" +
							"| **Runbook** | Procedure `checkout-rollback` verified; DB check passed | Ready | N/A (Recovery) |\n\n" +
							"> **Quorum Rule Result:** 2 agreeing diagnostic specialists, 0 contradictions -> **DIAGNOSIS: SUPPORTED**",
						MediaType: "text/markdown",
					},
				},
			},
		},
	})

	// Check if this request triggers INPUT_REQUIRED (e.g. testing approval gates)
	isInputRequired := false
	for _, p := range params.Message.Parts {
		if strings.Contains(strings.ToLower(p.Text), "pause") || strings.Contains(strings.ToLower(p.Text), "approve") || strings.Contains(strings.ToLower(p.Text), "gate") {
			isInputRequired = true
			break
		}
	}

	if isInputRequired {
		inputReqMsg := MakeMessage("ROLE_AGENT", "### 🛡️ Remediation Gated: Action Required\n\n"+
			"Quorum proposes a controlled, simulated rollback to `release-2.8.0`.\n\n"+
			"**Prerequisites:**\n"+
			"- [x] `db-compatibility-check`: Satisfied (blocking)\n"+
			"- [ ] `notify-db-owner-notice`: Advisory notice acknowledged\n\n"+
			"To execute simulated remediation, reply in this chat:\n"+
			"`CONFIRM-RECOVERY-8f4b`", taskID, contextID)

		_, _ = h.store.UpdateStatus(taskID, TaskStateInputRequired, inputReqMsg)
		sendEvent(StreamResponse{
			StatusUpdate: &StatusUpdateEvent{
				TaskID:    taskID,
				ContextID: contextID,
				Status: TaskStatus{
					State:   TaskStateInputRequired,
					Message: inputReqMsg,
				},
			},
		})
		log.Printf("[A2A] Task %s entered TASK_STATE_INPUT_REQUIRED", taskID)
		return
	}

	// 4. Terminal TASK_STATE_COMPLETED
	completedMsg := MakeMessage("ROLE_AGENT", "Quorum investigation complete. Ready for next action.", taskID, contextID)
	_, _ = h.store.UpdateStatus(taskID, TaskStateCompleted, completedMsg)
	sendEvent(StreamResponse{
		StatusUpdate: &StatusUpdateEvent{
			TaskID:    taskID,
			ContextID: contextID,
			Status: TaskStatus{
				State:   TaskStateCompleted,
				Message: completedMsg,
			},
		},
	})
	log.Printf("[A2A] Task %s reached TASK_STATE_COMPLETED", taskID)
}

func (h *Handler) handleSendMessage(w http.ResponseWriter, req *JSONRPCRequest) {
	var params InboundMessageParams
	if len(req.Params) > 0 {
		_ = json.Unmarshal(req.Params, &params)
	}

	taskID := params.Message.TaskID
	if taskID == "" {
		taskID = fmt.Sprintf("task-%s", NewUUID()[:8])
	}
	contextID := params.Message.ContextID

	task := &Task{
		ID:        taskID,
		ContextID: contextID,
		Status: TaskStatus{
			State:   TaskStateCompleted,
			Message: MakeMessage("ROLE_AGENT", "Quorum analysis complete.", taskID, contextID),
		},
	}
	h.store.SaveTask(task)

	WriteJSONRPCResponse(w, req.ID, StreamResponse{Task: task})
}

func (h *Handler) handleGetTask(w http.ResponseWriter, req *JSONRPCRequest) {
	var params TaskIDParams
	if err := json.Unmarshal(req.Params, &params); err != nil || params.GetID() == "" {
		WriteJSONRPCError(w, req.ID, ErrCodeInvalidParams, "Invalid params: missing id")
		return
	}

	task, found := h.store.GetTask(params.GetID())
	if !found {
		WriteJSONRPCError(w, req.ID, ErrCodeTaskNotFound, fmt.Sprintf("Task not found: %s", params.GetID()))
		return
	}

	WriteJSONRPCResponse(w, req.ID, task)
}

func (h *Handler) handleCancelTask(w http.ResponseWriter, req *JSONRPCRequest) {
	var params TaskIDParams
	if err := json.Unmarshal(req.Params, &params); err != nil || params.GetID() == "" {
		WriteJSONRPCError(w, req.ID, ErrCodeInvalidParams, "Invalid params: missing id")
		return
	}

	task, err := h.store.CancelTask(params.GetID())
	if err != nil {
		if err == ErrTaskNotFound {
			WriteJSONRPCError(w, req.ID, ErrCodeTaskNotFound, fmt.Sprintf("Task not found: %s", params.GetID()))
			return
		}
		WriteJSONRPCError(w, req.ID, ErrCodeTaskNotCancelable, err.Error())
		return
	}

	WriteJSONRPCResponse(w, req.ID, task)
}

func (h *Handler) handleSubscribeToTask(w http.ResponseWriter, r *http.Request, req *JSONRPCRequest) {
	var params TaskIDParams
	if err := json.Unmarshal(req.Params, &params); err != nil || params.GetID() == "" {
		WriteJSONRPCError(w, req.ID, ErrCodeInvalidParams, "Invalid params: missing id")
		return
	}

	taskID := params.GetID()
	task, found := h.store.GetTask(taskID)
	if !found {
		WriteJSONRPCError(w, req.ID, ErrCodeTaskNotFound, fmt.Sprintf("Task not found: %s", taskID))
		return
	}

	// S4 Protocol Rule: subscribing to a task in terminal state returns UnsupportedOperation (-32004)
	if IsTerminal(task.Status.State) {
		WriteJSONRPCError(w, req.ID, ErrCodeUnsupportedOperation,
			fmt.Sprintf("Cannot subscribe to terminal task %s in state %s", taskID, task.Status.State))
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		WriteJSONRPCError(w, req.ID, ErrCodeInternalError, "Streaming unsupported by transport")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	// Step 1: Replay current task snapshot as first event per A2A 1.0 spec
	initialPayload := JSONRPCResponse{
		JSONRPC: "2.0",
		ID:      req.ID,
		Result:  StreamResponse{Task: task},
	}
	data, _ := json.Marshal(initialPayload)
	fmt.Fprintf(w, "data: %s\n\n", data)
	flusher.Flush()

	// Step 2: Stream remaining historical events if any
	events := h.store.GetEvents(taskID)
	for _, ev := range events {
		if ev.Task != nil {
			continue // Already sent initial task snapshot
		}
		p := JSONRPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  ev,
		}
		d, _ := json.Marshal(p)
		fmt.Fprintf(w, "data: %s\n\n", d)
		flusher.Flush()
	}
}
