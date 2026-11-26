// Package a2a provides A2A 1.0 JSON-RPC 2.0 protocol structures, task lifecycle states,
// error definitions, and message handling conforming to the Atlassian Rovo Agent Connector specification.
//
// In the Quorum incident response architecture, the A2A package forms the ingress boundary that translates
// external Atlassian Rovo Agent Connector JSON-RPC requests into internal task lifecycles, and formats
// deterministic diagnostic findings into spec-compliant SSE streams and JSON-RPC envelopes.
package a2a

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
)

// Standard JSON-RPC 2.0 and Atlassian A2A 1.0 Error Codes.
// These error codes are defined by the JSON-RPC 2.0 specification (RFC 4627)
// and the Atlassian Remote Agents A2A 1.0 protocol specification.
const (
	// ErrCodeParseError (-32700): Invalid JSON was received by the server.
	ErrCodeParseError = -32700

	// ErrCodeInvalidRequest (-32600): The JSON sent is not a valid JSON-RPC 2.0 Request object.
	ErrCodeInvalidRequest = -32600

	// ErrCodeMethodNotFound (-32601): The requested method does not exist or is not available.
	ErrCodeMethodNotFound = -32601

	// ErrCodeInvalidParams (-32602): Invalid method parameter(s).
	ErrCodeInvalidParams = -32602

	// ErrCodeInternalError (-32603): Internal JSON-RPC error.
	ErrCodeInternalError = -32603

	// ErrCodeUnauthorized (-32000): Authentication or authorization failure (e.g., invalid FIT token).
	ErrCodeUnauthorized = -32000

	// ErrCodeTaskNotFound (-32001): The requested task ID was not found in the task store.
	ErrCodeTaskNotFound = -32001

	// ErrCodeTaskNotCancelable (-32002): The task is in a terminal state (COMPLETED, FAILED, CANCELED, REJECTED)
	// and cannot be canceled.
	ErrCodeTaskNotCancelable = -32002

	// ErrCodeUnsupportedOperation (-32004): The requested operation cannot be performed on the target resource,
	// such as attempting to SubscribeToTask on an already terminal task.
	ErrCodeUnsupportedOperation = -32004
)

// Supported A2A JSON-RPC 2.0 Method Names.
const (
	MethodSendMessage          = "SendMessage"
	MethodSendStreamingMessage = "SendStreamingMessage"
	MethodGetTask              = "GetTask"
	MethodSubscribeToTask      = "SubscribeToTask"
	MethodCancelTask           = "CancelTask"
)

// A2A Task State Constants.
// A task begins at TASK_STATE_SUBMITTED, transitions to TASK_STATE_WORKING,
// may enter TASK_STATE_INPUT_REQUIRED (when human approval or acknowledgment is needed),
// and concludes in one of the terminal states: COMPLETED, FAILED, CANCELED, or REJECTED.
const (
	TaskStateSubmitted     = "TASK_STATE_SUBMITTED"
	TaskStateWorking       = "TASK_STATE_WORKING"
	TaskStateInputRequired = "TASK_STATE_INPUT_REQUIRED"
	TaskStateCompleted     = "TASK_STATE_COMPLETED"
	TaskStateFailed        = "TASK_STATE_FAILED"
	TaskStateCanceled      = "TASK_STATE_CANCELED"
	TaskStateRejected      = "TASK_STATE_REJECTED"
)

// IsTerminal returns true if the task state represents an immutable terminal lifecycle state.
// Terminal tasks cannot be canceled, subscribed to, or restarted. Any subsequent user action
// in the same context creates a new task ID.
func IsTerminal(state string) bool {
	switch state {
	case TaskStateCompleted, TaskStateFailed, TaskStateCanceled, TaskStateRejected:
		return true
	default:
		return false
	}
}

// JSONRPCRequest represents an incoming JSON-RPC 2.0 request envelope.
type JSONRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      interface{}     `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

// JSONRPCError defines the structured error response in JSON-RPC 2.0.
type JSONRPCError struct {
	Code    int         `json:"code"`
	Message string      `json:"message"`
	Data    interface{} `json:"data,omitempty"`
}

// JSONRPCResponse represents an outgoing JSON-RPC 2.0 response envelope.
type JSONRPCResponse struct {
	JSONRPC string        `json:"jsonrpc"`
	ID      interface{}   `json:"id"`
	Result  interface{}   `json:"result,omitempty"`
	Error   *JSONRPCError `json:"error,omitempty"`
}

// Part represents a single content component of an A2A message (e.g., text, attachment locator, or structured data).
type Part struct {
	Text      string                 `json:"text,omitempty"`
	Data      map[string]interface{} `json:"data,omitempty"`
	MediaType string                 `json:"mediaType,omitempty"`
	Filename  string                 `json:"filename,omitempty"`
	Metadata  map[string]interface{} `json:"metadata,omitempty"`
}

// Message represents an A2A message exchanged between user, agent, or system.
type Message struct {
	MessageID        string                 `json:"messageId"`
	ContextID        string                 `json:"contextId,omitempty"`
	TaskID           string                 `json:"taskId,omitempty"`
	Role             string                 `json:"role"`
	Parts            []Part                 `json:"parts"`
	Metadata         map[string]interface{} `json:"metadata,omitempty"`
	Extensions       []string               `json:"extensions,omitempty"`
	ReferenceTaskIDs []string               `json:"referenceTaskIds,omitempty"`
}

// TaskStatus encapsulates the current lifecycle state and the latest explanatory message for a task.
type TaskStatus struct {
	State   string   `json:"state"`
	Message *Message `json:"message,omitempty"`
}

// TaskOwner binds a task to its verified tenant installation, Jira cloud site, and user account.
// Tagged json:"-" so internal ownership metadata is never serialized into A2A wire responses.
type TaskOwner struct {
	InstallationID string `json:"-"`
	CloudID        string `json:"-"`
	UserAccountID  string `json:"-"`
}

// Task represents the canonical A2A task entity tracked by Quorum and Jira Rovo.
type Task struct {
	ID        string                 `json:"id"`
	ContextID string                 `json:"contextId,omitempty"`
	Status    TaskStatus             `json:"status"`
	Artifacts []Artifact             `json:"artifacts,omitempty"`
	Metadata  map[string]interface{} `json:"metadata,omitempty"`
	Owner     *TaskOwner             `json:"-"`
}

// StatusUpdateEvent is emitted over SSE when task state advances.
type StatusUpdateEvent struct {
	TaskID    string     `json:"taskId"`
	ContextID string     `json:"contextId,omitempty"`
	Status    TaskStatus `json:"status"`
}

// Artifact represents an output document or report generated by specialists.
type Artifact struct {
	ArtifactID  string `json:"artifactId"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Parts       []Part `json:"parts"`
}

// ArtifactUpdateEvent is emitted over SSE when artifact content is delivered.
type ArtifactUpdateEvent struct {
	TaskID    string    `json:"taskId"`
	ContextID string    `json:"contextId,omitempty"`
	Artifact  *Artifact `json:"artifact"`
	Append    bool      `json:"append,omitempty"`
	LastChunk bool      `json:"lastChunk,omitempty"`
}

// StreamResponse represents the polymorphic payload emitted in SSE data chunks.
type StreamResponse struct {
	Task           *Task                `json:"task,omitempty"`
	Message        *Message             `json:"message,omitempty"`
	StatusUpdate   *StatusUpdateEvent   `json:"statusUpdate,omitempty"`
	ArtifactUpdate *ArtifactUpdateEvent `json:"artifactUpdate,omitempty"`
}

// Configuration models optional caller preferences in InboundMessageParams.
type Configuration struct {
	AcceptedOutputModes []string `json:"acceptedOutputModes,omitempty"`
	ReturnImmediately   bool     `json:"returnImmediately,omitempty"`
}

// InboundMessageParams models the params payload for SendMessage and SendStreamingMessage.
type InboundMessageParams struct {
	Tenant        string                 `json:"tenant,omitempty"`
	Message       Message                `json:"message"`
	Configuration *Configuration         `json:"configuration,omitempty"`
	Metadata      map[string]interface{} `json:"metadata,omitempty"`
}

// TaskIDParams models params for GetTask, SubscribeToTask, and CancelTask.
// Jira may supply the identifier under either "id" or "taskId".
type TaskIDParams struct {
	ID     string `json:"id,omitempty"`
	TaskID string `json:"taskId,omitempty"`
}

// GetID extracts the task ID whether supplied as "id" or "taskId".
func (p *TaskIDParams) GetID() string {
	if p.ID != "" {
		return p.ID
	}
	return p.TaskID
}

// NewUUID generates a standard RFC 4122 v4 UUID string without external dependencies.
func NewUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// MakeMessage creates an agent response message helper with a newly generated messageId.
func MakeMessage(role, text, taskID, contextID string) *Message {
	return &Message{
		MessageID: NewUUID(),
		ContextID: contextID,
		TaskID:    taskID,
		Role:      role,
		Parts: []Part{
			{
				Text:      text,
				MediaType: "text/markdown",
			},
		},
	}
}
