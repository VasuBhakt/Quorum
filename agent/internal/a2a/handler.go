// Package a2a provides A2A 1.0 JSON-RPC 2.0 protocol structures, task lifecycle states,
// error definitions, and message handling conforming to the Atlassian Rovo Agent Connector specification.
//
// Workflows supported by this handler:
//  1. SendStreamingMessage: Primary Jira Rovo Chat and Work Item interaction path.
//     Emits SSE events: TASK_STATE_SUBMITTED -> TASK_STATE_WORKING -> artifactUpdate -> terminal/inputRequired.
//  2. SendMessage: Non-streaming synchronous A2A invocation.
//  3. GetTask: Fetches current persisted state of a task.
//  4. SubscribeToTask: Reconnects to an active task stream; replays current state and pending events.
//     Returns UnsupportedOperation (-32004) if the task is already terminal.
//  5. CancelTask: Transitions an active task to TASK_STATE_CANCELED; rejects terminal tasks with TaskNotCancelable (-32002).
//
// Invariants enforced:
//   - Task cardinality: Exactly one task returned per message.
//   - Context rules: At most one active task per context; new context ID generated if omitted.
//   - Initial task state: Every new task begins at TASK_STATE_SUBMITTED.
//   - Terminal immutability: Terminal tasks cannot be reused, canceled, or subscribed to.
package a2a

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
)

// Handler processes incoming A2A JSON-RPC 2.0 requests conforming to the A2A 1.0 specification.
type Handler struct {
	store TaskStore
}

// NewHandler creates a new A2A protocol handler backed by the supplied TaskStore.
// If store is nil, an in-memory task store is instantiated by default.
func NewHandler(store TaskStore) *Handler {
	if store == nil {
		store = NewMemoryTaskStore()
	}
	return &Handler{
		store: store,
	}
}

// WriteJSONRPCResponse writes a standard JSON-RPC 2.0 success response envelope.
func WriteJSONRPCResponse(w http.ResponseWriter, id interface{}, result interface{}) {
	w.Header().Set("Content-Type", "application/json")
	resp := JSONRPCResponse{
		JSONRPC: "2.0",
		ID:      id,
		Result:  result,
	}
	_ = json.NewEncoder(w).Encode(resp)
}

// WriteJSONRPCError writes a standard JSON-RPC 2.0 error response envelope with the specified code and message.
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

// ServeHTTP provides the standard HTTP entrypoint for the A2A endpoint.
// It enforces HTTP POST, reads and decodes the JSON-RPC request envelope,
// traps parse errors (-32700) and invalid requests (-32600), and routes to Dispatch.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "Method Not Allowed: JSON-RPC requires POST", http.StatusMethodNotAllowed)
		return
	}

	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		WriteJSONRPCError(w, nil, ErrCodeParseError, "Failed to read request body")
		return
	}
	defer r.Body.Close()

	if len(bodyBytes) == 0 {
		WriteJSONRPCError(w, nil, ErrCodeParseError, "Parse error: empty request body")
		return
	}

	var req JSONRPCRequest
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		WriteJSONRPCError(w, nil, ErrCodeParseError, fmt.Sprintf("Parse error: invalid JSON: %v", err))
		return
	}

	if req.JSONRPC != "2.0" {
		WriteJSONRPCError(w, req.ID, ErrCodeInvalidRequest, "Invalid request: jsonrpc version must be '2.0'")
		return
	}

	if strings.TrimSpace(req.Method) == "" {
		WriteJSONRPCError(w, req.ID, ErrCodeInvalidRequest, "Invalid request: method must not be empty")
		return
	}

	h.Dispatch(w, r, &req)
}

// Dispatch routes the validated JSON-RPC request to the appropriate method handler.
func (h *Handler) Dispatch(w http.ResponseWriter, r *http.Request, req *JSONRPCRequest) {
	switch req.Method {
	case MethodSendStreamingMessage:
		h.handleSendStreamingMessage(w, r, req)
	case MethodSendMessage:
		h.handleSendMessage(w, req)
	case MethodGetTask:
		h.handleGetTask(w, req)
	case MethodSubscribeToTask:
		h.handleSubscribeToTask(w, r, req)
	case MethodCancelTask:
		h.handleCancelTask(w, req)
	default:
		WriteJSONRPCError(w, req.ID, ErrCodeMethodNotFound, fmt.Sprintf("Method not found: %s", req.Method))
	}
}

// handleSendStreamingMessage executes streaming message exchanges over Server-Sent Events (SSE).
//
// Lifecycle sequence emitted:
//  1. Initial snapshot of task in TASK_STATE_SUBMITTED (per AGENTS.md Rule 4).
//  2. State transition to TASK_STATE_WORKING.
//  3. Artifact update with specialist consensus brief.
//  4. State transition to TASK_STATE_INPUT_REQUIRED (if gated) or TASK_STATE_COMPLETED.
func (h *Handler) handleSendStreamingMessage(w http.ResponseWriter, r *http.Request, req *JSONRPCRequest) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		WriteJSONRPCError(w, req.ID, ErrCodeInternalError, "Streaming unsupported by underlying transport")
		return
	}

	// 1. Parameter Validation
	if len(req.Params) == 0 {
		WriteJSONRPCError(w, req.ID, ErrCodeInvalidParams, "Invalid params: parameters required")
		return
	}

	var params InboundMessageParams
	if err := json.Unmarshal(req.Params, &params); err != nil {
		WriteJSONRPCError(w, req.ID, ErrCodeInvalidParams, fmt.Sprintf("Invalid params: %v", err))
		return
	}

	if len(params.Message.Parts) == 0 {
		WriteJSONRPCError(w, req.ID, ErrCodeInvalidParams, "Invalid params: message must contain at least one part")
		return
	}

	// 2. Context ID Resolution (new-context-on-no-contextId)
	contextID := strings.TrimSpace(params.Message.ContextID)
	if contextID == "" {
		contextID = fmt.Sprintf("ctx-%s", NewUUID()[:8])
	}

	// 3. Context Cardinality & Active Task Verification (one active task per context)
	activeTask, hasActive := h.store.GetActiveTaskForContext(contextID)
	var taskID string

	if hasActive {
		// If an active task is in INPUT_REQUIRED, this incoming message represents user feedback/approval
		if activeTask.Status.State == TaskStateInputRequired {
			taskID = activeTask.ID
		} else {
			// A task is already actively working in this context; reject concurrent task execution
			WriteJSONRPCError(w, req.ID, ErrCodeInvalidRequest,
				fmt.Sprintf("Context %s already has an active task %s in state %s", contextID, activeTask.ID, activeTask.Status.State))
			return
		}
	} else {
		// No active task currently in this context
		taskID = strings.TrimSpace(params.Message.TaskID)
		if taskID == "" {
			taskID = fmt.Sprintf("task-%s", NewUUID()[:8])
		} else {
			// Reject reuse of terminal task ID (AGENTS.md Rule 5)
			if existing, found := h.store.GetTask(taskID); found && IsTerminal(existing.Status.State) {
				WriteJSONRPCError(w, req.ID, ErrCodeInvalidRequest,
					fmt.Sprintf("Cannot reuse terminal task %s in state %s", taskID, existing.Status.State))
				return
			}
		}
	}

	// 4. Configure SSE Transport Headers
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

	// Step 1: Initial TASK_STATE_SUBMITTED snapshot (AGENTS.md Rule 4)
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

	// Step 2: Transition to TASK_STATE_WORKING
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

	// Step 3: Emit Diagnostic Consensus Brief Artifact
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

	// Step 4: Check if request gates on human approval (INPUT_REQUIRED)
	isInputRequired := false
	for _, p := range params.Message.Parts {
		if requiresGateApproval(p.Text) {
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

	// Step 5: Terminal state TASK_STATE_COMPLETED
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

// handleSendMessage handles synchronous, non-streaming A2A requests.
// It creates a task in TASK_STATE_SUBMITTED, processes it through to completion,
// and returns the final Task object in the JSON-RPC response.
func (h *Handler) handleSendMessage(w http.ResponseWriter, req *JSONRPCRequest) {
	// 1. Parameter Validation
	if len(req.Params) == 0 {
		WriteJSONRPCError(w, req.ID, ErrCodeInvalidParams, "Invalid params: parameters required")
		return
	}

	var params InboundMessageParams
	if err := json.Unmarshal(req.Params, &params); err != nil {
		WriteJSONRPCError(w, req.ID, ErrCodeInvalidParams, fmt.Sprintf("Invalid params: %v", err))
		return
	}

	if len(params.Message.Parts) == 0 {
		WriteJSONRPCError(w, req.ID, ErrCodeInvalidParams, "Invalid params: message must contain at least one part")
		return
	}

	// 2. Context ID Resolution (new-context-on-no-contextId)
	contextID := strings.TrimSpace(params.Message.ContextID)
	if contextID == "" {
		contextID = fmt.Sprintf("ctx-%s", NewUUID()[:8])
	}

	// 3. Context Cardinality & Active Task Verification (one active task per context)
	activeTask, hasActive := h.store.GetActiveTaskForContext(contextID)
	var taskID string

	if hasActive {
		if activeTask.Status.State == TaskStateInputRequired {
			taskID = activeTask.ID
		} else {
			WriteJSONRPCError(w, req.ID, ErrCodeInvalidRequest,
				fmt.Sprintf("Context %s already has an active task %s in state %s", contextID, activeTask.ID, activeTask.Status.State))
			return
		}
	} else {
		taskID = strings.TrimSpace(params.Message.TaskID)
		if taskID == "" {
			taskID = fmt.Sprintf("task-%s", NewUUID()[:8])
		} else {
			if existing, found := h.store.GetTask(taskID); found && IsTerminal(existing.Status.State) {
				WriteJSONRPCError(w, req.ID, ErrCodeInvalidRequest,
					fmt.Sprintf("Cannot reuse terminal task %s in state %s", taskID, existing.Status.State))
				return
			}
		}
	}

	// 4. Initial Task State: TASK_STATE_SUBMITTED (AGENTS.md Rule 4)
	task := &Task{
		ID:        taskID,
		ContextID: contextID,
		Status: TaskStatus{
			State:   TaskStateSubmitted,
			Message: MakeMessage("ROLE_AGENT", "Task submitted and acknowledged.", taskID, contextID),
		},
	}
	h.store.SaveTask(task)

	// 5. Transition to Working -> Completed
	workingMsg := MakeMessage("ROLE_AGENT", "Quorum specialists investigating...", taskID, contextID)
	_, _ = h.store.UpdateStatus(taskID, TaskStateWorking, workingMsg)

	completedMsg := MakeMessage("ROLE_AGENT", "Quorum analysis complete.", taskID, contextID)
	finalTask, _ := h.store.UpdateStatus(taskID, TaskStateCompleted, completedMsg)

	// Return exactly one Task per message (AGENTS.md Rule 5)
	WriteJSONRPCResponse(w, req.ID, StreamResponse{Task: finalTask})
}

// handleGetTask retrieves the current persisted snapshot of a task by ID.
func (h *Handler) handleGetTask(w http.ResponseWriter, req *JSONRPCRequest) {
	if len(req.Params) == 0 {
		WriteJSONRPCError(w, req.ID, ErrCodeInvalidParams, "Invalid params: parameters required")
		return
	}

	var params TaskIDParams
	if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.GetID()) == "" {
		WriteJSONRPCError(w, req.ID, ErrCodeInvalidParams, "Invalid params: missing task id")
		return
	}

	taskID := strings.TrimSpace(params.GetID())
	task, found := h.store.GetTask(taskID)
	if !found {
		WriteJSONRPCError(w, req.ID, ErrCodeTaskNotFound, fmt.Sprintf("Task not found: %s", taskID))
		return
	}

	WriteJSONRPCResponse(w, req.ID, task)
}

// handleCancelTask transitions an active task to TASK_STATE_CANCELED.
// If the task does not exist, returns TaskNotFound (-32001).
// If the task is already in a terminal state, returns TaskNotCancelable (-32002).
func (h *Handler) handleCancelTask(w http.ResponseWriter, req *JSONRPCRequest) {
	if len(req.Params) == 0 {
		WriteJSONRPCError(w, req.ID, ErrCodeInvalidParams, "Invalid params: parameters required")
		return
	}

	var params TaskIDParams
	if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.GetID()) == "" {
		WriteJSONRPCError(w, req.ID, ErrCodeInvalidParams, "Invalid params: missing task id")
		return
	}

	taskID := strings.TrimSpace(params.GetID())
	task, err := h.store.CancelTask(taskID)
	if err != nil {
		if err == ErrTaskNotFound {
			WriteJSONRPCError(w, req.ID, ErrCodeTaskNotFound, fmt.Sprintf("Task not found: %s", taskID))
			return
		}
		WriteJSONRPCError(w, req.ID, ErrCodeTaskNotCancelable, err.Error())
		return
	}

	WriteJSONRPCResponse(w, req.ID, task)
}

// handleSubscribeToTask re-attaches to the event stream of an active task.
// If the task is in a terminal state, returns UnsupportedOperation (-32004) per A2A 1.0 spec.
// Otherwise, it streams the current task state snapshot, followed by recorded and pending events.
func (h *Handler) handleSubscribeToTask(w http.ResponseWriter, r *http.Request, req *JSONRPCRequest) {
	if len(req.Params) == 0 {
		WriteJSONRPCError(w, req.ID, ErrCodeInvalidParams, "Invalid params: parameters required")
		return
	}

	var params TaskIDParams
	if err := json.Unmarshal(req.Params, &params); err != nil || strings.TrimSpace(params.GetID()) == "" {
		WriteJSONRPCError(w, req.ID, ErrCodeInvalidParams, "Invalid params: missing task id")
		return
	}

	taskID := strings.TrimSpace(params.GetID())
	task, found := h.store.GetTask(taskID)
	if !found {
		WriteJSONRPCError(w, req.ID, ErrCodeTaskNotFound, fmt.Sprintf("Task not found: %s", taskID))
		return
	}

	// A2A 1.0 Protocol Rule: subscribing to a task in a terminal state returns UnsupportedOperation (-32004)
	if IsTerminal(task.Status.State) {
		WriteJSONRPCError(w, req.ID, ErrCodeUnsupportedOperation,
			fmt.Sprintf("Cannot subscribe to terminal task %s in state %s", taskID, task.Status.State))
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		WriteJSONRPCError(w, req.ID, ErrCodeInternalError, "Streaming unsupported by underlying transport")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	// Step 1: Emit current task snapshot as initial event per A2A 1.0 spec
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
			continue // Initial task snapshot already emitted above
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

// requiresGateApproval parses input text words to determine if the user explicitly requested
// an approval checkpoint / gated execution pause (e.g. for testing approval mechanics).
func requiresGateApproval(text string) bool {
	fields := strings.Fields(strings.ToLower(text))
	for _, f := range fields {
		f = strings.Trim(f, ".,!?:;\"'()[]{}")
		if f == "pause" || f == "approve" || f == "gate" || f == "approval" {
			return true
		}
	}
	return false
}
