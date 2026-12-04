// Package main provides the headless end-to-end verification runner for Quorum (P3-08).
//
// In default self-contained mode (`go run ./agent/cmd/e2e`), it boots an in-process HTTP
// A2A server backed by SQLite, fixtures/default/, all 3 specialists, CorrelationEngine,
// ApprovalStore, SimulatedExecutor, and AuditBridge, then drives the complete lifecycle
// over HTTP SSE + JSON-RPC:
//
//	SendStreamingMessage (investigate) -> INPUT_REQUIRED -> plain-language rejection ->
//	APPROVE <CODE> ACK notify-db-owner-notice -> Simulated Rollback -> GetTask -> Audit check.
//
// With -url, it targets an external running Quorum server (e.g. local or Render staging).
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"quorum/agent/internal/a2a"
	"quorum/agent/internal/auth"
	"quorum/agent/internal/config"
	"quorum/agent/internal/correlation"
	"quorum/agent/internal/inputs"
	"quorum/agent/internal/orchestrator"
	"quorum/agent/internal/remediation"
	"quorum/agent/internal/specialists"
	"quorum/agent/internal/store"
)

var reApproveCmd = regexp.MustCompile(`APPROVE (CONFIRM-[A-F0-9]+)(?: ACK ([^\s` + "`" + `]+))?`)

type storeAuditBridge struct {
	s store.Store
}

func (b *storeAuditBridge) AppendAudit(ctx context.Context, entry orchestrator.AuditEntry) error {
	return b.s.AppendAudit(ctx, &store.AuditRecord{
		ID:             entry.ID,
		InstallationID: entry.InstallationID,
		CloudID:        entry.CloudID,
		UserAccountID:  entry.UserAccountID,
		ContextID:      entry.ContextID,
		TaskID:         entry.TaskID,
		EventType:      entry.EventType,
		ActorID:        entry.ActorID,
		Details:        entry.Details,
		CreatedAt:      entry.CreatedAt,
	})
}

func main() {
	targetURL := flag.String("url", "", "Optional external Quorum /a2a/json-rpc URL (defaults to in-process E2E server)")
	issueKey := flag.String("issue", "INC-1", "Jira issue key to investigate")
	fixtureDir := flag.String("fixtures", filepath.Join("fixtures", "default"), "Path to default fixture directory")
	fitToken := flag.String("fit", os.Getenv("QUORUM_E2E_FIT"), "Optional Bearer FIT token when targeting -url")
	oauthToken := flag.String("oauth", os.Getenv("QUORUM_E2E_OAUTH"), "Optional x-forge-oauth-user token when targeting -url")
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("[E2E FAIL] config.Load: %v", err)
	}

	var (
		endpointURL string
		sqlStore    *store.SQLiteStore
		srv         *httptest.Server
	)

	if strings.TrimSpace(*targetURL) != "" {
		endpointURL = strings.TrimSpace(*targetURL)
		log.Printf("[E2E] Targeting external Quorum endpoint: %s (issue=%s)", endpointURL, *issueKey)
	} else {
		var err error
		sqlStore, err = store.NewSQLiteStore(":memory:")
		if err != nil {
			log.Fatalf("[E2E FAIL] SQLiteStore(:memory:): %v", err)
		}
		defer sqlStore.Close()

		taskStore := store.NewA2AAdapter(sqlStore, "inst-e2e", "cloud-e2e", "user-e2e")
		handler := a2a.NewHandlerWithConfig(taskStore, a2a.StreamConfig{
			KeepaliveInterval:    cfg.SSEKeepaliveInterval,
			SubscriberBufferSize: cfg.SSESubscriberBufferSize,
		})

		sup := orchestrator.NewSupervisor(orchestrator.SupervisorConfig{
			PerSpecialistTimeout: cfg.SpecialistTimeout,
			MaxConcurrent:        cfg.MaxConcurrentSpecialists,
		})
		specs := []specialists.Specialist{
			specialists.NewTelemetrySpecialist(specialists.TelemetryConfig{
				MinPreSamples:      cfg.TelemetryMinPreSamples,
				MinPostSamples:     cfg.TelemetryMinPostSamples,
				MinErrorRateDelta:  cfg.TelemetryMinErrorDelta,
				MinSustainedPoints: cfg.TelemetryMinSustainedPoints,
				PreWindow:          cfg.TelemetryPreWindow,
				PostWindow:         cfg.TelemetryPostWindow,
			}),
			specialists.NewLogsSpecialist(specialists.LogsConfig{
				MinPostErrors:           cfg.LogsMinPostErrors,
				MinSignatureCount:       cfg.LogsMinSignatureCount,
				MinShare:                cfg.LogsMinShare,
				MaxMalformedLineSamples: cfg.LogsMaxMalformedLineSamples,
				MaxMalformedRate:        cfg.LogsMaxMalformedRate,
			}),
			specialists.NewRunbookSpecialist(specialists.RunbookConfig{
				BlockingChecks: cfg.RunbookBlockingChecks,
				AdvisoryChecks: cfg.RunbookAdvisoryChecks,
				AllowedActions: cfg.RunbookAllowedActions,
			}),
		}

		provider := inputs.NewFixtureAdapter(*fixtureDir, cfg.MaxAttachmentBytes)
		approvalStore := remediation.NewApprovalStore(cfg.ApprovalTTL)
		runner := orchestrator.NewInvestigationRunner(taskStore, sup, specs, nil, provider).
			WithCorrelationEngine(correlation.NewEngine(correlation.Config{OnsetTolerance: cfg.CorrelationOnsetTolerance})).
			WithApprovalStore(approvalStore).
			WithAuditSink(&storeAuditBridge{s: sqlStore})
		handler.SetStreamRunner(runner.Run)

		caller := &auth.CallerIdentity{
			InstallationID: "inst-e2e",
			CloudID:        "cloud-e2e",
			UserAccountID:  "user-e2e",
		}
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handler.ServeHTTP(w, r.WithContext(auth.WithCaller(r.Context(), caller)))
		}))
		defer srv.Close()
		endpointURL = srv.URL
		log.Printf("[E2E] Booted in-process Quorum A2A + SQLite server at %s", endpointURL)
	}

	contextID := fmt.Sprintf("ctx-e2e-%d", time.Now().UnixNano())

	// Step 1: Investigate -> expect TASK_STATE_INPUT_REQUIRED + approval command
	log.Printf("[E2E 1/4] Sending investigation request for %s...", *issueKey)
	sse1, err := callStreaming(endpointURL, *fitToken, *oauthToken, "e2e-msg-1", contextID, "Investigate "+*issueKey)
	if err != nil {
		log.Fatalf("[E2E FAIL] Step 1 SSE error: %v", err)
	}
	assertContains(sse1, a2a.TaskStateSubmitted, "Step 1")
	assertContains(sse1, a2a.TaskStateWorking, "Step 1")
	assertContains(sse1, "supported", "Step 1")
	assertContains(sse1, "eligible", "Step 1")
	assertContains(sse1, a2a.TaskStateInputRequired, "Step 1")

	m := reApproveCmd.FindStringSubmatch(sse1)
	if len(m) < 2 {
		log.Fatalf("[E2E FAIL] Could not locate APPROVE CONFIRM-... command in SSE output:\n%s", sse1)
	}
	approveCmd := m[0]
	taskID := extractTaskID(sse1)
	if taskID == "" {
		log.Fatalf("[E2E FAIL] Could not extract taskId from SSE output")
	}
	log.Printf("[E2E 1/4] OK: task=%s paused in INPUT_REQUIRED (command=%q)", taskID, approveCmd)

	// Step 2: Plain-language bypass attempt -> must stay in INPUT_REQUIRED
	log.Printf("[E2E 2/4] Verifying plain-language reply cannot bypass approval gate...")
	sse2, err := callStreaming(endpointURL, *fitToken, *oauthToken, "e2e-msg-2", contextID, "yes go ahead and roll it back")
	if err != nil {
		log.Fatalf("[E2E FAIL] Step 2 SSE error: %v", err)
	}
	assertContains(sse2, a2a.TaskStateInputRequired, "Step 2")
	assertContains(sse2, "Approval not accepted", "Step 2")
	log.Printf("[E2E 2/4] OK: plain-language bypass rejected")

	// Step 3: Exact typed APPROVE + ACK -> simulated rollback -> TASK_STATE_COMPLETED
	log.Printf("[E2E 3/4] Sending typed approval command (%s)...", approveCmd)
	sse3, err := callStreaming(endpointURL, *fitToken, *oauthToken, "e2e-msg-3", contextID, approveCmd)
	if err != nil {
		log.Fatalf("[E2E FAIL] Step 3 SSE error: %v", err)
	}
	assertContains(sse3, "Simulated Remediation Complete", "Step 3")
	assertContains(sse3, "release-2.8.0", "Step 3")
	assertContains(sse3, a2a.TaskStateCompleted, "Step 3")
	log.Printf("[E2E 3/4] OK: simulated rollback completed")

	// Step 4: Verify final persisted state via GetTask + SQLite audit timeline
	log.Printf("[E2E 4/4] Verifying GetTask final state & audit timeline...")
	taskState, err := callGetTask(endpointURL, *fitToken, *oauthToken, taskID)
	if err != nil {
		log.Fatalf("[E2E FAIL] GetTask error: %v", err)
	}
	if taskState != a2a.TaskStateCompleted {
		log.Fatalf("[E2E FAIL] expected GetTask state=%s, got %s", a2a.TaskStateCompleted, taskState)
	}

	if sqlStore != nil {
		records, err := sqlStore.GetAuditLogScoped(
			context.Background(),
			store.Scope{InstallationID: "inst-e2e", CloudID: "cloud-e2e", UserAccountID: "user-e2e"},
			taskID,
		)
		if err != nil {
			log.Fatalf("[E2E FAIL] GetAuditLogScoped: %v", err)
		}
		seen := make(map[string]bool)
		for _, r := range records {
			seen[r.EventType] = true
		}
		for _, reqType := range []string{
			orchestrator.AuditEventAssignment,
			orchestrator.AuditEventDispatch,
			orchestrator.AuditEventFinding,
			orchestrator.AuditEventDiagnosis,
			orchestrator.AuditEventProposal,
			orchestrator.AuditEventApproval,
			orchestrator.AuditEventAction,
			orchestrator.AuditEventOutcome,
		} {
			if !seen[reqType] {
				log.Fatalf("[E2E FAIL] SQLite audit timeline missing %q", reqType)
			}
		}
		log.Printf("[E2E 4/4] OK: GetTask=%s and SQLite audit timeline has %d immutable entries", taskState, len(records))
	} else {
		log.Printf("[E2E 4/4] OK: GetTask=%s", taskState)
	}

	fmt.Println("PASS: Quorum headless end-to-end verification succeeded.")
}

func callStreaming(url, fit, oauth, msgID, contextID, text string) (string, error) {
	payload, _ := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      "rpc-" + msgID,
		"method":  a2a.MethodSendStreamingMessage,
		"params": map[string]interface{}{
			"message": map[string]interface{}{
				"messageId": msgID,
				"contextId": contextID,
				"role":      "ROLE_USER",
				"parts":     []map[string]string{{"text": text}},
			},
		},
	})
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if fit != "" {
		req.Header.Set("Authorization", "Bearer "+fit)
	}
	if oauth != "" {
		req.Header.Set("x-forge-oauth-user", oauth)
	}

	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(raw))
	}
	return string(raw), nil
}

func callGetTask(url, fit, oauth, taskID string) (string, error) {
	payload, _ := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      "rpc-get-" + taskID,
		"method":  a2a.MethodGetTask,
		"params":  map[string]string{"id": taskID},
	})
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if fit != "" {
		req.Header.Set("Authorization", "Bearer "+fit)
	}
	if oauth != "" {
		req.Header.Set("x-forge-oauth-user", oauth)
	}

	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var rpcResp struct {
		Result struct {
			Status struct {
				State string `json:"state"`
			} `json:"status"`
		} `json:"result"`
		Error *a2a.JSONRPCError `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rpcResp); err != nil {
		return "", err
	}
	if rpcResp.Error != nil {
		return "", fmt.Errorf("JSON-RPC error %d: %s", rpcResp.Error.Code, rpcResp.Error.Message)
	}
	return rpcResp.Result.Status.State, nil
}

func extractTaskID(sse string) string {
	scanner := bufio.NewScanner(strings.NewReader(sse))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		jsonStr := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		var env struct {
			Result struct {
				Task *a2a.Task `json:"task"`
			} `json:"result"`
		}
		if err := json.Unmarshal([]byte(jsonStr), &env); err == nil && env.Result.Task != nil && env.Result.Task.ID != "" {
			return env.Result.Task.ID
		}
	}
	return ""
}

func assertContains(haystack, needle, label string) {
	if !strings.Contains(haystack, needle) {
		log.Fatalf("[E2E FAIL] %s: expected output to contain %q\nOutput:\n%s", label, needle, haystack)
	}
}
