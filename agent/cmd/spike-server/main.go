package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"quorum/agent/internal/auth"
	"quorum/agent/internal/config"
)

var (
	appConfig        *config.Config
	fitValidator     *auth.FITValidator
	jiraUserResolver *auth.JiraUserResolver
)

// JSON-RPC 2.0 Request
type JSONRPCRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      interface{}     `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type InboundMessagePart struct {
	Text      string `json:"text"`
	MediaType string `json:"mediaType,omitempty"`
}

type InboundMessage struct {
	MessageID string               `json:"messageId"`
	ContextID string               `json:"contextId"`
	TaskID    string               `json:"taskId"`
	Role      string               `json:"role"`
	Parts     []InboundMessagePart `json:"parts"`
}

type InboundParams struct {
	Tenant  string         `json:"tenant"`
	Message InboundMessage `json:"message"`
}

// JSON-RPC 2.0 Response
type JSONRPCResponse struct {
	JSONRPC string      `json:"jsonrpc"`
	ID      interface{} `json:"id"`
	Result  interface{} `json:"result,omitempty"`
	Error   interface{} `json:"error,omitempty"`
}

// A2A 1.0 Data Structures (strictly matching a2a.proto)
type Part struct {
	Text      string                 `json:"text"`
	MediaType string                 `json:"mediaType,omitempty"`
	Metadata  map[string]interface{} `json:"metadata,omitempty"`
}

type Message struct {
	MessageID string `json:"messageId"`
	ContextID string `json:"contextId,omitempty"`
	TaskID    string `json:"taskId,omitempty"`
	Role      string `json:"role"`
	Parts     []Part `json:"parts"`
}

type TaskStatus struct {
	State   string   `json:"state"`
	Message *Message `json:"message,omitempty"`
}

type Task struct {
	ID        string     `json:"id"`
	ContextID string     `json:"contextId,omitempty"`
	Status    TaskStatus `json:"status"`
}

type StatusUpdateEvent struct {
	TaskID    string     `json:"taskId"`
	ContextID string     `json:"contextId,omitempty"`
	Status    TaskStatus `json:"status"`
}

type Artifact struct {
	ArtifactID  string `json:"artifactId"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Parts       []Part `json:"parts"`
}

type ArtifactUpdateEvent struct {
	TaskID    string    `json:"taskId"`
	ContextID string    `json:"contextId,omitempty"`
	Artifact  *Artifact `json:"artifact"`
	Append    bool      `json:"append,omitempty"`
	LastChunk bool      `json:"lastChunk,omitempty"`
}

type StreamResponse struct {
	Task           *Task                `json:"task,omitempty"`
	Message        *Message             `json:"message,omitempty"`
	StatusUpdate   *StatusUpdateEvent   `json:"statusUpdate,omitempty"`
	ArtifactUpdate *ArtifactUpdateEvent `json:"artifactUpdate,omitempty"`
}

func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func makeMessage(role, text, taskID, contextID string) *Message {
	return &Message{
		MessageID: newUUID(),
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

func main() {
	var err error
	appConfig, err = config.Load()
	if err != nil {
		log.Fatalf("Failed loading configuration: %v", err)
	}

	keySet := auth.NewCachedKeySet(appConfig.JWKSURL, appConfig.JWKSCacheTTL, nil)
	fitValidator = auth.NewFITValidator(appConfig.ForgeAppID, keySet, appConfig.SkipFITVerification)
	jiraUserResolver = auth.NewJiraUserResolver(appConfig.HTTPClientTimeout)

	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","service":"quorum-spike-agent"}`))
	})

	mux.HandleFunc("POST /a2a/json-rpc", handleA2A)

	log.Printf("==========================================================")
	log.Printf("  QUORUM A2A Spike Server (A2A 1.0 + FIT JWKS Verification)")
	log.Printf("  Listening on http://localhost:%s/a2a/json-rpc", appConfig.Port)
	log.Printf("  Expected Forge App: %s", appConfig.ForgeAppID)
	log.Printf("==========================================================")

	server := &http.Server{
		Addr:    ":" + appConfig.Port,
		Handler: mux,
	}

	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("Server failed: %v", err)
	}
}

func handleA2A(w http.ResponseWriter, r *http.Request) {
	log.Printf("\n--- [INCOMING A2A REQUEST] %s %s ---", r.Method, r.URL.Path)

	logHeadersAndAuth(r)

	// Step 1: Validate Forge Invocation Token (FIT)
	verifiedFIT, err := fitValidator.Validate(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		log.Printf("[AUTH ERROR] FIT verification failed: %v", err)
		writeJSONRPCError(w, nil, -32000, fmt.Sprintf("Unauthorized: %v", err))
		return
	}

	log.Printf("[AUTH SUCCESS] FIT Verified! Tenant CloudID: %s | Installation: %s | Principal: %s",
		verifiedFIT.CloudID, verifiedFIT.InstallationID, verifiedFIT.Principal)

	// Step 2: If x-forge-oauth-user is present, resolve and cross-check user identity
	userOAuthToken := r.Header.Get("x-forge-oauth-user")
	if userOAuthToken != "" {
		jiraUser, err := jiraUserResolver.ResolveUser(r.Context(), verifiedFIT.ApiBaseUrl, userOAuthToken)
		if err != nil {
			log.Printf("[AUTH WARN] Could not resolve Jira user via GET /myself: %v", err)
		} else {
			log.Printf("[USER RESOLVED] Jira accountId: %s | Name: %s", jiraUser.AccountID, jiraUser.DisplayName)
		}
	} else {
		log.Printf("[AUTH INFO] x-forge-oauth-user header not present on this request")
	}

	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		log.Printf("[ERROR] Reading body: %v", err)
		http.Error(w, "Cannot read body", http.StatusBadRequest)
		return
	}
	defer r.Body.Close()

	saveCapturedRequest(r, bodyBytes)

	var req JSONRPCRequest
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		log.Printf("[ERROR] Invalid JSON-RPC: %v", err)
		writeJSONRPCError(w, nil, -32700, "Parse error")
		return
	}

	var params InboundParams
	_ = json.Unmarshal(req.Params, &params)

	contextID := params.Message.ContextID
	if contextID == "" {
		contextID = fmt.Sprintf("ctx-%s", newUUID()[:8])
	}

	taskID := params.Message.TaskID
	if taskID == "" {
		taskID = fmt.Sprintf("task-%s", newUUID()[:8])
	}

	log.Printf("[JSON-RPC] Method: %s | ID: %v | Context: %s | Task: %s", req.Method, req.ID, contextID, taskID)

	switch req.Method {
	case "SendStreamingMessage":
		handleStreamingMessage(w, req.ID, taskID, contextID)
	case "SendMessage":
		handleSendMessage(w, req.ID, taskID, contextID)
	case "GetTask":
		handleGetTask(w, req.ID, taskID, contextID)
	default:
		log.Printf("[WARN] Unknown method: %s", req.Method)
		writeJSONRPCError(w, req.ID, -32601, fmt.Sprintf("Method not found: %s", req.Method))
	}
}

func handleStreamingMessage(w http.ResponseWriter, reqID interface{}, taskID, contextID string) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	sendEvent := func(res StreamResponse) {
		payload := JSONRPCResponse{
			JSONRPC: "2.0",
			ID:      reqID,
			Result:  res,
		}
		data, _ := json.Marshal(payload)
		fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
		log.Printf("[SSE EVENT SENT] %s", string(data))
	}

	log.Printf("[STREAM START] Task %s initiated", taskID)

	// Event 1: Initial task snapshot
	sendEvent(StreamResponse{
		Task: &Task{
			ID:        taskID,
			ContextID: contextID,
			Status: TaskStatus{
				State:   "TASK_STATE_SUBMITTED",
				Message: makeMessage("ROLE_AGENT", "Task acknowledged. Starting Quorum investigation...", taskID, contextID),
			},
		},
	})
	time.Sleep(500 * time.Millisecond)

	// Event 2: Status update to WORKING
	sendEvent(StreamResponse{
		StatusUpdate: &StatusUpdateEvent{
			TaskID:    taskID,
			ContextID: contextID,
			Status: TaskStatus{
				State:   "TASK_STATE_WORKING",
				Message: makeMessage("ROLE_AGENT", "### 🔍 Quorum Specialists Active\nInvestigating metrics step-change, error log signatures, and rollback runbooks in parallel...", taskID, contextID),
			},
		},
	})
	time.Sleep(1 * time.Second)

	// Event 3: Diagnostic Artifact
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
	time.Sleep(1 * time.Second)

	// Event 4: Terminal status update (TASK_STATE_COMPLETED)
	sendEvent(StreamResponse{
		StatusUpdate: &StatusUpdateEvent{
			TaskID:    taskID,
			ContextID: contextID,
			Status: TaskStatus{
				State: "TASK_STATE_COMPLETED",
				Message: makeMessage("ROLE_AGENT", "### 🛡️ Remediation Gated: Action Required\n\n"+
					"Quorum proposes a controlled, simulated rollback to `release-2.8.0`.\n\n"+
					"**Prerequisites:**\n"+
					"- [x] `db-compatibility-check`: Satisfied (blocking)\n"+
					"- [ ] `notify-db-owner-notice`: Advisory notice acknowledged\n\n"+
					"To execute simulated remediation, reply in this chat:\n"+
					"`CONFIRM-RECOVERY-8f4b`", taskID, contextID),
			},
		},
	})

	log.Printf("[STREAM COMPLETE] Task %s reached COMPLETED state. Closing connection.", taskID)
}

func handleSendMessage(w http.ResponseWriter, reqID interface{}, taskID, contextID string) {
	w.Header().Set("Content-Type", "application/json")
	resp := JSONRPCResponse{
		JSONRPC: "2.0",
		ID:      reqID,
		Result: StreamResponse{
			Task: &Task{
				ID:        taskID,
				ContextID: contextID,
				Status: TaskStatus{
					State:   "TASK_STATE_COMPLETED",
					Message: makeMessage("ROLE_AGENT", "Quorum analysis complete.", taskID, contextID),
				},
			},
		},
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func handleGetTask(w http.ResponseWriter, reqID interface{}, taskID, contextID string) {
	w.Header().Set("Content-Type", "application/json")
	resp := JSONRPCResponse{
		JSONRPC: "2.0",
		ID:      reqID,
		Result: Task{
			ID:        taskID,
			ContextID: contextID,
			Status: TaskStatus{
				State:   "TASK_STATE_COMPLETED",
				Message: makeMessage("ROLE_AGENT", "Quorum analysis complete.", taskID, contextID),
			},
		},
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func writeJSONRPCError(w http.ResponseWriter, reqID interface{}, code int, message string) {
	w.Header().Set("Content-Type", "application/json")
	resp := JSONRPCResponse{
		JSONRPC: "2.0",
		ID:      reqID,
		Error: map[string]interface{}{
			"code":    code,
			"message": message,
		},
	}
	_ = json.NewEncoder(w).Encode(resp)
}

func logHeadersAndAuth(r *http.Request) {
	log.Printf("--- Headers ---")
	for name, values := range r.Header {
		if strings.EqualFold(name, "Authorization") {
			token := strings.TrimPrefix(values[0], "Bearer ")
			log.Printf("  Authorization: Bearer [len=%d, claims=%s]", len(token), decodeUnverifiedJWT(token))
		} else if strings.EqualFold(name, "x-forge-oauth-user") {
			log.Printf("  x-forge-oauth-user: [len=%d, claims=%s]", len(values[0]), decodeUnverifiedJWT(values[0]))
		} else {
			log.Printf("  %s: %s", name, strings.Join(values, ", "))
		}
	}
}

func decodeUnverifiedJWT(tokenStr string) string {
	parts := strings.Split(tokenStr, ".")
	if len(parts) < 2 {
		return "invalid-jwt-format"
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return fmt.Sprintf("base64-decode-error: %v", err)
	}
	var claims map[string]interface{}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return string(payload)
	}
	summary, _ := json.Marshal(claims)
	return string(summary)
}

func saveCapturedRequest(r *http.Request, body []byte) {
	headersMap := make(map[string]interface{})
	for k, v := range r.Header {
		if strings.EqualFold(k, "Authorization") || strings.EqualFold(k, "x-forge-oauth-user") {
			headersMap[k] = fmt.Sprintf("[REDACTED_TOKEN len=%d claims=%s]", len(v[0]), decodeUnverifiedJWT(v[0]))
		} else {
			headersMap[k] = strings.Join(v, ", ")
		}
	}

	record := map[string]interface{}{
		"timestamp": time.Now().UTC().Format(time.RFC3339),
		"method":    r.Method,
		"path":      r.URL.Path,
		"headers":   headersMap,
		"body":      json.RawMessage(body),
	}

	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return
	}

	_ = os.MkdirAll("docs", 0755)
	_ = os.WriteFile(filepath.Join("docs", "spike-raw-request.json"), data, 0644)
	log.Printf("[RECORDED] Request saved to docs/spike-raw-request.json")
}
