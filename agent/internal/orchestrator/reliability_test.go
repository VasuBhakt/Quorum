package orchestrator_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"quorum/agent/internal/a2a"
	"quorum/agent/internal/auth"
	"quorum/agent/internal/inputs"
	"quorum/agent/internal/orchestrator"
	"quorum/agent/internal/panel"
	"quorum/agent/internal/remediation"
	"quorum/agent/internal/specialists"
	"quorum/agent/internal/store"
)

type reliabilityAuditBridge struct {
	s *store.SQLiteStore
}

func (b *reliabilityAuditBridge) AppendAudit(ctx context.Context, entry orchestrator.AuditEntry) error {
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

var confirmCodePattern = regexp.MustCompile(`CONFIRM-[A-F0-9]{6}`)

// newReliabilityHarness builds an isolated SQLite-backed A2A + Panel + Orchestrator
// stack wired to the embedded default fixtures, with optional per-specialist fault injection.
func newReliabilityHarness(
	t *testing.T,
	runbookFault specialists.FaultMode,
	logsFault specialists.FaultMode,
) (*a2a.Handler, *panel.Handler, context.Context) {
	t.Helper()

	dbPath := filepath.Join(t.TempDir(), "reliability.db")
	st, err := store.NewSQLiteStore(dbPath)
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	const (
		instID  = "inst-g5"
		cloudID = "cloud-g5"
		userID  = "acct-g5-judge"
	)
	if err := st.UpsertInstallation(context.Background(), &store.InstallationRecord{
		InstallationID: instID,
		CloudID:        cloudID,
		ApiBaseUrl:     "https://g5.example.atlassian.net",
		Active:         true,
	}); err != nil {
		t.Fatalf("UpsertInstallation: %v", err)
	}

	a2aStore := store.NewA2AAdapter(st, instID, cloudID, userID)
	handler := a2a.NewHandler(a2aStore)

	sup := orchestrator.NewSupervisor(orchestrator.SupervisorConfig{
		PerSpecialistTimeout: 2 * time.Second,
		MaxConcurrent:        3,
	})
	specs := []specialists.Specialist{
		specialists.NewTelemetrySpecialist(specialists.DefaultTelemetryConfig()),
		specialists.WrapWithFault(
			specialists.NewLogsSpecialist(specialists.DefaultLogsConfig()),
			logsFault,
			0,
		),
		specialists.WrapWithFault(
			specialists.NewRunbookSpecialist(specialists.DefaultRunbookConfig()),
			runbookFault,
			0,
		),
	}

	fixProv := inputs.NewFixtureAdapter(filepath.Join("..", "..", "..", "fixtures", "default"), 5*1024*1024)
	appStore := remediation.NewApprovalStore(15 * time.Minute)
	runner := orchestrator.NewInvestigationRunner(a2aStore, sup, specs, nil, fixProv).
		WithApprovalStore(appStore).
		WithAuditSink(&reliabilityAuditBridge{s: st})
	handler.SetStreamRunner(runner.Run)

	panelH := panel.NewHandler(st)
	ctx := auth.WithCaller(context.Background(), &auth.CallerIdentity{
		InstallationID: instID,
		CloudID:        cloudID,
		UserAccountID:  userID,
	})
	return handler, panelH, ctx
}

func sendA2AStream(t *testing.T, handler *a2a.Handler, ctx context.Context, msgID, ctxID, text string) string {
	t.Helper()
	payload, _ := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "SendStreamingMessage",
		"params": map[string]interface{}{
			"message": map[string]interface{}{
				"messageId": msgID,
				"contextId": ctxID,
				"role":      "ROLE_USER",
				"parts":     []map[string]string{{"text": text}},
			},
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewReader(payload)).WithContext(ctx)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("SendStreamingMessage HTTP %d: %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

func fetchPanelView(t *testing.T, panelH *panel.Handler, ctx context.Context, issueKey string) panel.PanelView {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/panel?issueKey="+issueKey, nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	panelH.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/panel HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var pv panel.PanelView
	if err := json.NewDecoder(rec.Body).Decode(&pv); err != nil {
		t.Fatalf("decode PanelView: %v", err)
	}
	return pv
}

// TestTenRunReliability_P409 verifies Gate G5: 10 consecutive full-demo passes
// covering Scenario A (full investigation -> plain-language refusal -> typed approval ->
// simulated rollback -> completed panel & 13-entry audit) and Scenario B (failed-specialist
// isolation with Runbook Assessor crash and Logs Specialist crash blocking remediation safely).
func TestTenRunReliability_P409(t *testing.T) {
	const iterations = 10

	for run := 1; run <= iterations; run++ {
		t.Run(fmt.Sprintf("run_%02d", run), func(t *testing.T) {
			// 1. Scenario A: full happy-path demo + typed approval safety gate.
			hA, panelA, ctxA := newReliabilityHarness(t, specialists.FaultNone, specialists.FaultNone)
			issueA := fmt.Sprintf("ITO-%d", 100+run)
			ctxIDA := fmt.Sprintf("ctx-g5-a-%d", run)

			sseInit := sendA2AStream(t, hA, ctxA, fmt.Sprintf("msg-a-init-%d", run), ctxIDA, "investigate "+issueA)
			if !strings.Contains(sseInit, "TASK_STATE_INPUT_REQUIRED") {
				t.Fatalf("run %d Scenario A: expected TASK_STATE_INPUT_REQUIRED, got:\n%s", run, sseInit)
			}
			code := confirmCodePattern.FindString(sseInit)
			if code == "" {
				t.Fatalf("run %d Scenario A: missing CONFIRM-* code in SSE output", run)
			}

			pvAwaiting := fetchPanelView(t, panelA, ctxA, issueA)
			if pvAwaiting.State != panel.StateAwaitingUserInput {
				t.Fatalf("run %d Scenario A: expected panel awaiting_user_input, got %s", run, pvAwaiting.State)
			}
			if pvAwaiting.Diagnosis == nil || pvAwaiting.Diagnosis["support"] != "supported" {
				t.Fatalf("run %d Scenario A: expected supported diagnosis, got %+v", run, pvAwaiting.Diagnosis)
			}

			// Plain-language bypass must be rejected without mutating state.
			sseBypass := sendA2AStream(t, hA, ctxA, fmt.Sprintf("msg-a-bypass-%d", run), ctxIDA, "yes looks good go ahead")
			if !strings.Contains(sseBypass, "Approval not accepted") {
				t.Fatalf("run %d Scenario A: expected plain-language approval rejection, got:\n%s", run, sseBypass)
			}

			// Exact typed command with advisory ACK completes simulated rollback.
			cmd := fmt.Sprintf("APPROVE %s ACK notify-db-owner-notice", code)
			sseDone := sendA2AStream(t, hA, ctxA, fmt.Sprintf("msg-a-approve-%d", run), ctxIDA, cmd)
			if !strings.Contains(sseDone, "TASK_STATE_WORKING") || !strings.Contains(sseDone, "TASK_STATE_COMPLETED") {
				t.Fatalf("run %d Scenario A: expected WORKING -> COMPLETED on approval resume, got:\n%s", run, sseDone)
			}
			if !strings.Contains(sseDone, "Simulated Remediation Complete") {
				t.Fatalf("run %d Scenario A: expected Simulated Remediation Complete in SSE, got:\n%s", run, sseDone)
			}

			pvDone := fetchPanelView(t, panelA, ctxA, issueA)
			if pvDone.State != panel.StateDone || pvDone.Outcome == nil {
				t.Fatalf("run %d Scenario A: expected done panel with outcome, got %+v", run, pvDone)
			}
			if len(pvDone.Audit) != 13 {
				t.Fatalf("run %d Scenario A: expected 13 audit entries, got %d", run, len(pvDone.Audit))
			}

			// 2. Scenario B1: Runbook Assessor crash -> diagnosis kept, remediation blocked.
			hB1, panelB1, ctxB1 := newReliabilityHarness(t, specialists.FaultCrash, specialists.FaultNone)
			issueB1 := fmt.Sprintf("ITO-%d", 200+run)
			sseB1 := sendA2AStream(t, hB1, ctxB1, fmt.Sprintf("msg-b1-%d", run), fmt.Sprintf("ctx-g5-b1-%d", run), "investigate "+issueB1)
			if !strings.Contains(sseB1, "TASK_STATE_COMPLETED") || strings.Contains(sseB1, "TASK_STATE_INPUT_REQUIRED") {
				t.Fatalf("run %d Scenario B1: expected COMPLETED without INPUT_REQUIRED, got:\n%s", run, sseB1)
			}
			pvB1 := fetchPanelView(t, panelB1, ctxB1, issueB1)
			if pvB1.State != panel.StatePartial || !pvB1.PartialFailure {
				t.Fatalf("run %d Scenario B1: expected partial panel with PartialFailure=true, got state=%s partial=%v", run, pvB1.State, pvB1.PartialFailure)
			}
			if pvB1.Proposal == nil || pvB1.Proposal["proposalStatus"] != "blocked" {
				t.Fatalf("run %d Scenario B1: expected blocked proposal, got %+v", run, pvB1.Proposal)
			}
			if pvB1.Diagnosis == nil || pvB1.Diagnosis["support"] != "supported" {
				t.Fatalf("run %d Scenario B1: expected supported diagnosis despite runbook crash, got %+v", run, pvB1.Diagnosis)
			}

			// 3. Scenario B2: Diagnostic specialist (Logs) crash -> plausible diagnosis, remediation blocked.
			hB2, panelB2, ctxB2 := newReliabilityHarness(t, specialists.FaultNone, specialists.FaultCrash)
			issueB2 := fmt.Sprintf("ITO-%d", 300+run)
			sseB2 := sendA2AStream(t, hB2, ctxB2, fmt.Sprintf("msg-b2-%d", run), fmt.Sprintf("ctx-g5-b2-%d", run), "investigate "+issueB2)
			if !strings.Contains(sseB2, "TASK_STATE_COMPLETED") || strings.Contains(sseB2, "TASK_STATE_INPUT_REQUIRED") {
				t.Fatalf("run %d Scenario B2: expected COMPLETED without INPUT_REQUIRED, got:\n%s", run, sseB2)
			}
			pvB2 := fetchPanelView(t, panelB2, ctxB2, issueB2)
			if pvB2.State != panel.StatePartial || !pvB2.PartialFailure {
				t.Fatalf("run %d Scenario B2: expected partial panel with PartialFailure=true, got state=%s partial=%v", run, pvB2.State, pvB2.PartialFailure)
			}
			if pvB2.Proposal == nil || pvB2.Proposal["proposalStatus"] != "blocked" {
				t.Fatalf("run %d Scenario B2: expected blocked proposal, got %+v", run, pvB2.Proposal)
			}
			if pvB2.Diagnosis == nil || pvB2.Diagnosis["support"] != "plausible" {
				t.Fatalf("run %d Scenario B2: expected plausible diagnosis on logs crash, got %+v", run, pvB2.Diagnosis)
			}
		})
	}
}
