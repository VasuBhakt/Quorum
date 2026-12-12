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
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"

	"quorum/agent/internal/auth"
)

// StreamRunner executes a streaming task asynchronously, emitting updates via publish.
// Defaulting to the Phase 1 investigation flow, it can be overridden in tests or wired
// to the Phase 3 orchestrator without changing the A2A transport layer.
type StreamRunner func(ctx context.Context, taskID, contextID string, params InboundMessageParams, publish func(StreamResponse))

// Handler processes incoming A2A JSON-RPC 2.0 requests conforming to the A2A 1.0 specification.
type Handler struct {
	store  TaskStore
	broker *SSEBroker
	runner StreamRunner
}

// NewHandler creates a new A2A protocol handler backed by the supplied TaskStore
// and default SSE streaming configuration.
func NewHandler(store TaskStore) *Handler {
	return NewHandlerWithConfig(store, DefaultStreamConfig())
}

// NewHandlerWithConfig creates a new A2A protocol handler with explicit SSE configuration.
func NewHandlerWithConfig(store TaskStore, streamCfg StreamConfig) *Handler {
	if store == nil {
		store = NewMemoryTaskStore()
	}
	h := &Handler{
		store:  store,
		broker: NewSSEBroker(store, streamCfg),
	}
	h.runner = h.defaultStreamRunner
	return h
}

// SetStreamRunner overrides the asynchronous task execution callback (used for orchestration and tests).
func (h *Handler) SetStreamRunner(runner StreamRunner) {
	if runner != nil {
		h.runner = runner
	}
}

// Broker returns the underlying SSEBroker for event inspection or external publishing.
func (h *Handler) Broker() *SSEBroker {
	return h.broker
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
	log.Printf("[A2A ERR] id=%v code=%d message=%s", id, code, message)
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
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			resp := JSONRPCResponse{
				JSONRPC: "2.0",
				ID:      nil,
				Error:   &JSONRPCError{Code: ErrCodeInvalidRequest, Message: "Request body exceeds maximum allowed size"},
			}
			_ = json.NewEncoder(w).Encode(resp)
			return
		}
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
	log.Printf("[A2A DISPATCH] method=%s id=%v", req.Method, req.ID)
	switch req.Method {
	case MethodSendStreamingMessage:
		h.handleSendStreamingMessage(w, r, req)
	case MethodSendMessage:
		h.handleSendMessage(w, r, req)
	case MethodGetTask:
		h.handleGetTask(w, r, req)
	case MethodSubscribeToTask:
		h.handleSubscribeToTask(w, r, req)
	case MethodCancelTask:
		h.handleCancelTask(w, r, req)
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
	if _, ok := w.(http.Flusher); !ok {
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

	// 2. Identity & Context Resolution
	callerOwner := callerOwnerFromRequest(r)
	if err := verifyPayloadIdentity(params, callerOwner); err != nil {
		WriteJSONRPCError(w, req.ID, ErrCodeUnauthorized, err.Error())
		return
	}

	contextID := strings.TrimSpace(params.Message.ContextID)
	if contextID == "" {
		contextID = fmt.Sprintf("ctx-%s", NewUUID()[:8])
	} else if err := h.verifyContextOwnership(contextID, callerOwner); err != nil {
		WriteJSONRPCError(w, req.ID, ErrCodeUnauthorized, err.Error())
		return
	}

	// 3. Idempotency Pre-Check (P1-07): if messageId was already processed for this caller,
	// return/stream the existing task and dispatch nothing new.
	messageID := strings.TrimSpace(params.Message.MessageID)
	if messageID != "" {
		if existingTaskID, found := h.store.GetTaskByMessageID(callerOwner, messageID); found {
			h.replayIdempotentStream(w, r, req.ID, existingTaskID, callerOwner)
			return
		}
	}

	// 4. Context Cardinality & Active Task Verification (one active task per context)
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

	// Atomic idempotency registration with resolved taskID (prevents concurrent duplicate dispatch)
	if messageID != "" {
		if existingTaskID, isNew := h.store.RegisterMessageID(callerOwner, messageID, taskID); !isNew {
			h.replayIdempotentStream(w, r, req.ID, existingTaskID, callerOwner)
			return
		}
	}

	// 4. Create initial TASK_STATE_SUBMITTED snapshot (AGENTS.md Rule 4) unless resuming an
	// active TASK_STATE_INPUT_REQUIRED task (whose state & metadata must be preserved).
	resumingInputRequired := hasActive && activeTask.Status.State == TaskStateInputRequired
	log.Printf("[A2A STREAM] taskId=%s contextId=%s resumingInputRequired=%v", taskID, contextID, resumingInputRequired)
	var sub *subscriber
	if resumingInputRequired {
		sub = h.broker.SubscribeNew(taskID)
		resumedTask := sanitizeOutboundTask(activeTask)
		// Emit WORKING with a fresh status message on continuation so A2A clients
		// (e.g. Rovo Chat) do not render the previous turn's INPUT_REQUIRED message.
		resumedTask.Status = TaskStatus{
			State:   TaskStateWorking,
			Message: MakeMessage("ROLE_AGENT", "Processing approval response...", taskID, contextID),
		}
		h.broker.Publish(taskID, StreamResponse{Task: resumedTask})
	} else {
		initialTask := &Task{
			ID:        taskID,
			ContextID: contextID,
			Status: TaskStatus{
				State:   TaskStateSubmitted,
				Message: MakeMessage("ROLE_AGENT", "Task acknowledged. Starting Quorum investigation...", taskID, contextID),
			},
			Owner: callerOwner,
		}
		h.store.SaveTask(initialTask)
		sub = h.broker.SubscribeNew(taskID)
		h.broker.Publish(taskID, StreamResponse{Task: initialTask})
	}

	// 5. Run investigation asynchronously so client disconnects do not abort task work
	// and SubscribeToTask can reconnect seamlessly without duplicating work.
	runCtx := context.Background()
	if caller, ok := auth.CallerFromContext(r.Context()); ok {
		runCtx = auth.WithCaller(runCtx, caller)
	}
	if tok := auth.UserOAuthTokenFromContext(r.Context()); tok != "" {
		runCtx = auth.WithUserOAuthToken(runCtx, tok)
	}

	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("[A2A PANIC] Task %s panicked: %v", taskID, rec)
				failMsg := MakeMessage("ROLE_AGENT", "Internal specialist error.", taskID, contextID)
				_, _ = h.store.UpdateStatus(taskID, TaskStateFailed, failMsg)
				h.broker.Publish(taskID, StreamResponse{
					StatusUpdate: &StatusUpdateEvent{
						TaskID:    taskID,
						ContextID: contextID,
						Status:    TaskStatus{State: TaskStateFailed, Message: failMsg},
					},
				})
			}
		}()

		h.runner(runCtx, taskID, contextID, params, func(res StreamResponse) {
			h.broker.Publish(taskID, res)
		})
	}()

	// 6. Stream live events + keepalives until terminal state / INPUT_REQUIRED / client disconnect
	_ = h.broker.StreamToHTTP(w, r, req.ID, taskID, nil, nil, sub)
}

func (h *Handler) defaultStreamRunner(_ context.Context, taskID, contextID string, params InboundMessageParams, publish func(StreamResponse)) {
	// Transition to TASK_STATE_WORKING
	workingMsg := MakeMessage("ROLE_AGENT", "### 🔍 Quorum Specialists Active\nInvestigating metrics step-change, error log signatures, and rollback runbooks in parallel...", taskID, contextID)
	_, _ = h.store.UpdateStatus(taskID, TaskStateWorking, workingMsg)
	publish(StreamResponse{
		StatusUpdate: &StatusUpdateEvent{
			TaskID:    taskID,
			ContextID: contextID,
			Status: TaskStatus{
				State:   TaskStateWorking,
				Message: workingMsg,
			},
		},
	})

	// Emit Diagnostic Consensus Brief Artifact
	publish(StreamResponse{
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

	// Check if request gates on human approval (INPUT_REQUIRED)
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
		publish(StreamResponse{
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

	// Terminal state TASK_STATE_COMPLETED
	completedMsg := MakeMessage("ROLE_AGENT", "Quorum investigation complete. Ready for next action.", taskID, contextID)
	_, _ = h.store.UpdateStatus(taskID, TaskStateCompleted, completedMsg)
	publish(StreamResponse{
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
func (h *Handler) handleSendMessage(w http.ResponseWriter, r *http.Request, req *JSONRPCRequest) {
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

	// 2. Identity & Context Resolution
	callerOwner := callerOwnerFromRequest(r)
	if err := verifyPayloadIdentity(params, callerOwner); err != nil {
		WriteJSONRPCError(w, req.ID, ErrCodeUnauthorized, err.Error())
		return
	}

	contextID := strings.TrimSpace(params.Message.ContextID)
	if contextID == "" {
		contextID = fmt.Sprintf("ctx-%s", NewUUID()[:8])
	} else if err := h.verifyContextOwnership(contextID, callerOwner); err != nil {
		WriteJSONRPCError(w, req.ID, ErrCodeUnauthorized, err.Error())
		return
	}

	// 3. Idempotency Pre-Check (P1-07)
	messageID := strings.TrimSpace(params.Message.MessageID)
	if messageID != "" {
		if existingTaskID, found := h.store.GetTaskByMessageID(callerOwner, messageID); found {
			h.replayIdempotentSync(w, req.ID, existingTaskID, callerOwner)
			return
		}
	}

	// 4. Context Cardinality & Active Task Verification (one active task per context)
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

	// Atomic idempotency registration with resolved taskID
	if messageID != "" {
		if existingTaskID, isNew := h.store.RegisterMessageID(callerOwner, messageID, taskID); !isNew {
			h.replayIdempotentSync(w, req.ID, existingTaskID, callerOwner)
			return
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
		Owner: callerOwner,
	}
	h.store.SaveTask(task)

	// 5. Transition to Working -> Completed
	workingMsg := MakeMessage("ROLE_AGENT", "Quorum specialists investigating...", taskID, contextID)
	_, _ = h.store.UpdateStatus(taskID, TaskStateWorking, workingMsg)

	completedMsg := MakeMessage("ROLE_AGENT", "Quorum analysis complete.", taskID, contextID)
	finalTask, _ := h.store.UpdateStatus(taskID, TaskStateCompleted, completedMsg)

	// Return exactly one Task per message (AGENTS.md Rule 5)
	WriteJSONRPCResponse(w, req.ID, StreamResponse{Task: sanitizeOutboundTask(finalTask)})
}

// handleGetTask retrieves the current persisted snapshot of a task by ID.
func (h *Handler) handleGetTask(w http.ResponseWriter, r *http.Request, req *JSONRPCRequest) {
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

	if !isOwnedBy(task.Owner, callerOwnerFromRequest(r)) {
		WriteJSONRPCError(w, req.ID, ErrCodeUnauthorized, "Unauthorized: task belongs to another tenant or user")
		return
	}

	WriteJSONRPCResponse(w, req.ID, sanitizeOutboundTask(task))
}

// handleCancelTask transitions an active task to TASK_STATE_CANCELED.
// If the task does not exist, returns TaskNotFound (-32001).
// If the task is already in a terminal state, returns TaskNotCancelable (-32002).
func (h *Handler) handleCancelTask(w http.ResponseWriter, r *http.Request, req *JSONRPCRequest) {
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
	existing, found := h.store.GetTask(taskID)
	if !found {
		WriteJSONRPCError(w, req.ID, ErrCodeTaskNotFound, fmt.Sprintf("Task not found: %s", taskID))
		return
	}
	if !isOwnedBy(existing.Owner, callerOwnerFromRequest(r)) {
		WriteJSONRPCError(w, req.ID, ErrCodeUnauthorized, "Unauthorized: task belongs to another tenant or user")
		return
	}

	task, err := h.store.CancelTask(taskID)
	if err != nil {
		if err == ErrTaskNotFound {
			WriteJSONRPCError(w, req.ID, ErrCodeTaskNotFound, fmt.Sprintf("Task not found: %s", taskID))
			return
		}
		WriteJSONRPCError(w, req.ID, ErrCodeTaskNotCancelable, err.Error())
		return
	}

	// Notify any active SSE subscribers that the task reached terminal CANCELED state
	h.broker.Publish(taskID, StreamResponse{
		StatusUpdate: &StatusUpdateEvent{
			TaskID:    task.ID,
			ContextID: task.ContextID,
			Status:    task.Status,
		},
	})

	WriteJSONRPCResponse(w, req.ID, sanitizeOutboundTask(task))
}

// sanitizeOutboundTask returns a shallow copy of t whose Metadata omits internal-only
// keys (such as panelSnapshot) before serializing over A2A JSON-RPC or SSE.
func sanitizeOutboundTask(t *Task) *Task {
	if t == nil {
		return nil
	}
	cp := *t
	if len(t.Metadata) > 0 {
		cleanMeta := make(map[string]interface{}, len(t.Metadata))
		for k, v := range t.Metadata {
			if k == "panelSnapshot" {
				continue
			}
			cleanMeta[k] = v
		}
		if len(cleanMeta) > 0 {
			cp.Metadata = cleanMeta
		} else {
			cp.Metadata = nil
		}
	}
	return &cp
}

// handleSubscribeToTask re-attaches to the event stream of an active task.
// If the task is in a terminal state, returns UnsupportedOperation (-32004) per A2A 1.0 spec.
// Otherwise, it streams the current task state snapshot, followed by recorded and live updates.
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

	if _, ok := w.(http.Flusher); !ok {
		WriteJSONRPCError(w, req.ID, ErrCodeInternalError, "Streaming unsupported by underlying transport")
		return
	}

	taskID := strings.TrimSpace(params.GetID())
	existing, found := h.store.GetTask(taskID)
	if !found {
		WriteJSONRPCError(w, req.ID, ErrCodeTaskNotFound, fmt.Sprintf("Task not found: %s", taskID))
		return
	}
	if !isOwnedBy(existing.Owner, callerOwnerFromRequest(r)) {
		WriteJSONRPCError(w, req.ID, ErrCodeUnauthorized, "Unauthorized: task belongs to another tenant or user")
		return
	}

	task, history, sub, err := h.broker.SubscribeExisting(taskID)
	if err != nil {
		if errors.Is(err, ErrTaskNotFound) {
			WriteJSONRPCError(w, req.ID, ErrCodeTaskNotFound, fmt.Sprintf("Task not found: %s", taskID))
			return
		}
		if errors.Is(err, ErrTerminalSubscribe) {
			WriteJSONRPCError(w, req.ID, ErrCodeUnsupportedOperation, err.Error())
			return
		}
		WriteJSONRPCError(w, req.ID, ErrCodeInternalError, err.Error())
		return
	}

	_ = h.broker.StreamToHTTP(w, r, req.ID, taskID, sanitizeOutboundTask(task), history, sub)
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

func callerOwnerFromRequest(r *http.Request) *TaskOwner {
	if r == nil {
		return nil
	}
	caller, ok := auth.CallerFromContext(r.Context())
	if !ok {
		return nil
	}
	return &TaskOwner{
		InstallationID: caller.InstallationID,
		CloudID:        caller.CloudID,
		UserAccountID:  caller.UserAccountID,
	}
}

// isOwnedBy verifies tenant and user ownership. When a task has an owner recorded,
// the caller must be authenticated and match InstallationID, CloudID, and UserAccountID.
func isOwnedBy(owner, caller *TaskOwner) bool {
	if owner == nil || (owner.InstallationID == "" && owner.CloudID == "" && owner.UserAccountID == "") {
		return true
	}
	if caller == nil {
		return false
	}
	return owner.InstallationID == caller.InstallationID &&
		owner.CloudID == caller.CloudID &&
		owner.UserAccountID == caller.UserAccountID
}

// verifyPayloadIdentity enforces AGENTS.md Rule 8: when an initial A2A payload
// contains data.userAccountId, it must match the /myself-resolved authenticated caller.
func verifyPayloadIdentity(params InboundMessageParams, caller *TaskOwner) error {
	for _, p := range params.Message.Parts {
		if p.Data == nil {
			continue
		}
		if rawID, ok := p.Data["userAccountId"]; ok {
			payloadID, isStr := rawID.(string)
			if isStr && strings.TrimSpace(payloadID) != "" {
				if caller == nil || caller.UserAccountID != strings.TrimSpace(payloadID) {
					return errors.New("Unauthorized: authenticated caller does not match data.userAccountId")
				}
			}
		}
	}
	return nil
}

// verifyContextOwnership checks that all existing tasks in contextID belong to caller.
func (h *Handler) verifyContextOwnership(contextID string, caller *TaskOwner) error {
	tasks := h.store.GetTasksForContext(contextID)
	for _, t := range tasks {
		if !isOwnedBy(t.Owner, caller) {
			return errors.New("Unauthorized: context belongs to another tenant or user")
		}
	}
	return nil
}

func (h *Handler) replayIdempotentSync(w http.ResponseWriter, rpcID interface{}, existingTaskID string, callerOwner *TaskOwner) {
	existingTask, found := h.store.GetTask(existingTaskID)
	if !found {
		WriteJSONRPCError(w, rpcID, ErrCodeTaskNotFound, fmt.Sprintf("Idempotent task not found: %s", existingTaskID))
		return
	}
	if !isOwnedBy(existingTask.Owner, callerOwner) {
		WriteJSONRPCError(w, rpcID, ErrCodeUnauthorized, "Unauthorized: task belongs to another tenant or user")
		return
	}
	WriteJSONRPCResponse(w, rpcID, StreamResponse{Task: existingTask})
}

func (h *Handler) replayIdempotentStream(w http.ResponseWriter, r *http.Request, rpcID interface{}, existingTaskID string, callerOwner *TaskOwner) {
	existingTask, found := h.store.GetTask(existingTaskID)
	if !found {
		WriteJSONRPCError(w, rpcID, ErrCodeTaskNotFound, fmt.Sprintf("Idempotent task not found: %s", existingTaskID))
		return
	}
	if !isOwnedBy(existingTask.Owner, callerOwner) {
		WriteJSONRPCError(w, rpcID, ErrCodeUnauthorized, "Unauthorized: task belongs to another tenant or user")
		return
	}
	if IsTerminal(existingTask.Status.State) {
		_ = h.broker.StreamToHTTP(w, r, rpcID, existingTask.ID, sanitizeOutboundTask(existingTask), nil, nil)
		return
	}
	task, history, sub, err := h.broker.SubscribeExisting(existingTask.ID)
	if err != nil {
		WriteJSONRPCError(w, rpcID, ErrCodeInternalError, err.Error())
		return
	}
	_ = h.broker.StreamToHTTP(w, r, rpcID, existingTask.ID, sanitizeOutboundTask(task), history, sub)
}
