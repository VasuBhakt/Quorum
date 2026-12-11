package orchestrator_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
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

type stubInputProvider struct {
	bundle *inputs.InputBundle
}

func (s *stubInputProvider) Fetch(_ context.Context, req inputs.IssueRequest) (*inputs.InputBundle, error) {
	cp := *s.bundle
	if req.IssueKey != "" {
		cp.IssueKey = req.IssueKey
	}
	return &cp, nil
}

type progressMockSpecialist struct {
	id   string
	role specialists.Role
	fn   func(context.Context, specialists.Input) (specialists.Result, error)
}

func (m *progressMockSpecialist) ID() string             { return m.id }
func (m *progressMockSpecialist) Role() specialists.Role { return m.role }
func (m *progressMockSpecialist) Investigate(ctx context.Context, in specialists.Input) (specialists.Result, error) {
	return m.fn(ctx, in)
}

func TestSupervisorRunWithProgress(t *testing.T) {
	sup := orchestrator.NewSupervisor(orchestrator.SupervisorConfig{
		PerSpecialistTimeout: 2 * time.Second,
		MaxConcurrent:        2,
	})

	specs := []specialists.Specialist{
		&progressMockSpecialist{
			id:   "spec-alpha",
			role: specialists.RoleTelemetry,
			fn: func(ctx context.Context, in specialists.Input) (specialists.Result, error) {
				return specialists.Result{
					Findings: []specialists.Finding{{ID: "f1", Claim: "alpha finding"}},
				}, nil
			},
		},
		&progressMockSpecialist{
			id:   "spec-beta",
			role: specialists.RoleLogs,
			fn: func(ctx context.Context, in specialists.Input) (specialists.Result, error) {
				return specialists.Result{
					Unknowns: []string{"beta unknown"},
				}, nil
			},
		},
	}

	var mu sync.Mutex
	stagesBySpec := make(map[string][]orchestrator.ProgressStage)

	report := sup.RunWithProgress(context.Background(), specialists.Input{TaskID: "t-prog-1"}, specs, func(ev orchestrator.ProgressEvent) {
		mu.Lock()
		defer mu.Unlock()
		stagesBySpec[ev.SpecialistID] = append(stagesBySpec[ev.SpecialistID], ev.Stage)
	})

	if !report.AllSucceeded {
		t.Fatalf("expected AllSucceeded=true, got false")
	}

	for _, id := range []string{"spec-alpha", "spec-beta"} {
		stages := stagesBySpec[id]
		if len(stages) != 3 {
			t.Fatalf("expected 3 progress stages for %s, got %v", id, stages)
		}
		if stages[0] != orchestrator.StageStarted || stages[1] != orchestrator.StagePartial || stages[2] != orchestrator.StageCompleted {
			t.Fatalf("unexpected stage order for %s: %v", id, stages)
		}
	}
}

func TestInvestigationRunner_StreamsSpecialistProgressToSSE(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)

	sup := orchestrator.NewSupervisor(orchestrator.SupervisorConfig{
		PerSpecialistTimeout: 2 * time.Second,
		MaxConcurrent:        3,
	})

	specs := []specialists.Specialist{
		specialists.NewTelemetrySpecialist(specialists.DefaultTelemetryConfig()),
		specialists.NewLogsSpecialist(specialists.DefaultLogsConfig()),
		specialists.NewRunbookSpecialist(specialists.DefaultRunbookConfig()),
	}

	provider := &stubInputProvider{
		bundle: &inputs.InputBundle{
			IssueKey:    "INC-42",
			Service:     "checkout-api",
			Deployment:  "release-2.8.1",
			DeployedAt:  time.Date(2026, 12, 1, 9, 12, 0, 0, time.UTC),
			Attachments: map[string][]byte{},
		},
	}

	runner := orchestrator.NewInvestigationRunner(store, sup, specs, nil, provider)
	handler.SetStreamRunner(runner.Run)

	reqBody := map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      "req-sse-1",
		"method":  "SendStreamingMessage",
		"params": map[string]interface{}{
			"message": map[string]interface{}{
				"messageId": "msg-sse-1",
				"role":      "ROLE_USER",
				"parts": []map[string]interface{}{
					{"text": "Investigate INC-42"},
				},
			},
		},
	}
	raw, _ := json.Marshal(reqBody)

	req := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()

	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d: %s", rec.Code, rec.Body.String())
	}

	body := rec.Body.String()
	requiredSubstrings := []string{
		a2a.TaskStateSubmitted,
		a2a.TaskStateWorking,
		"[started] Specialist telemetry-specialist",
		"[started] Specialist logs-specialist",
		"[started] Specialist runbook-specialist",
		"[partial] Specialist",
		"[completed] Specialist telemetry-specialist",
		"[completed] Specialist logs-specialist",
		"[completed] Specialist runbook-specialist",
		`"artifactUpdate"`,
		a2a.TaskStateCompleted,
	}
	for _, sub := range requiredSubstrings {
		if !strings.Contains(body, sub) {
			t.Errorf("SSE stream missing expected substring %q\nStream body:\n%s", sub, body)
		}
	}
}

func TestInvestigationRunner_SurfacesAccessIssuesAndRemembersContextIssueKey(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)

	sup := orchestrator.NewSupervisor(orchestrator.SupervisorConfig{
		PerSpecialistTimeout: 2 * time.Second,
		MaxConcurrent:        3,
	})
	specs := []specialists.Specialist{
		specialists.NewTelemetrySpecialist(specialists.DefaultTelemetryConfig()),
		specialists.NewLogsSpecialist(specialists.DefaultLogsConfig()),
		specialists.NewRunbookSpecialist(specialists.DefaultRunbookConfig()),
	}

	provider := &stubInputProvider{
		bundle: &inputs.InputBundle{
			Attachments: map[string][]byte{},
			AccessIssues: []inputs.AccessIssue{
				{
					Type:    inputs.AccessPermissionDenied,
					Source:  "jira:attachment",
					Locator: "logs.jsonl",
					Message: "permission denied reading attachment (HTTP 403)",
				},
			},
			Unknowns: []string{"deployment version missing"},
		},
	}

	runner := orchestrator.NewInvestigationRunner(store, sup, specs, nil, provider)
	handler.SetStreamRunner(runner.Run)

	// 1. Initial message mentions CX-77
	req1, _ := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      "req-follow-1",
		"method":  "SendStreamingMessage",
		"params": map[string]interface{}{
			"message": map[string]interface{}{
				"messageId": "msg-follow-1",
				"contextId": "ctx-remember-1",
				"role":      "ROLE_USER",
				"parts":     []map[string]string{{"text": "@Quorum check CX-77"}},
			},
		},
	})
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewReader(req1)))

	body1 := rec1.Body.String()
	for _, want := range []string{"permission_denied", "logs.jsonl", "deployment version missing", "CX-77"} {
		if !strings.Contains(body1, want) {
			t.Errorf("initial stream missing %q\n%s", want, body1)
		}
	}

	// 2. Follow-up message in same contextId omits CX-77; runner should recall it from context
	req2, _ := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      "req-follow-2",
		"method":  "SendStreamingMessage",
		"params": map[string]interface{}{
			"message": map[string]interface{}{
				"messageId": "msg-follow-2",
				"contextId": "ctx-remember-1",
				"role":      "ROLE_USER",
				"parts":     []map[string]string{{"text": "check again please"}},
			},
		},
	})
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewReader(req2)))

	if !strings.Contains(rec2.Body.String(), "CX-77") {
		t.Errorf("expected follow-up task in ctx-remember-1 to recall issueKey CX-77; got:\n%s", rec2.Body.String())
	}
}

func TestInvestigationRunner_OnDiskDefaultFixture(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)

	sup := orchestrator.NewSupervisor(orchestrator.SupervisorConfig{
		PerSpecialistTimeout: 2 * time.Second,
		MaxConcurrent:        3,
	})
	specs := []specialists.Specialist{
		specialists.NewTelemetrySpecialist(specialists.DefaultTelemetryConfig()),
		specialists.NewLogsSpecialist(specialists.DefaultLogsConfig()),
		specialists.NewRunbookSpecialist(specialists.DefaultRunbookConfig()),
	}

	fixtureDir := filepath.Join("..", "..", "..", "fixtures", "default")
	provider := inputs.NewFixtureAdapter(fixtureDir, 5*1024*1024)
	runner := orchestrator.NewInvestigationRunner(store, sup, specs, nil, provider)
	handler.SetStreamRunner(runner.Run)

	reqBytes, _ := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      "req-fixture-1",
		"method":  "SendStreamingMessage",
		"params": map[string]interface{}{
			"message": map[string]interface{}{
				"messageId": "msg-fixture-1",
				"role":      "ROLE_USER",
				"parts":     []map[string]string{{"text": "Investigate INC-1 using default fixture"}},
			},
		},
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewReader(reqBytes)))

	body := rec.Body.String()
	for _, want := range []string{
		"checkout-api",
		"release-2.8.1",
		"H-deploy-associated-regression",
		"Diagnosis Support",
		"supported",
		"Remediation Proposal",
		"eligible",
		"notify-db-owner-notice",
		"runbook.md",
		"Runbook assessment",
		"[UUID]",
		a2a.TaskStateCompleted,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("default fixture SSE stream missing %q\n%s", want, body)
		}
	}
}

func TestInvestigationRunner_ApprovalGate_INPUT_REQUIRED(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)

	sup := orchestrator.NewSupervisor(orchestrator.SupervisorConfig{
		PerSpecialistTimeout: 2 * time.Second,
		MaxConcurrent:        3,
	})
	specs := []specialists.Specialist{
		specialists.NewTelemetrySpecialist(specialists.DefaultTelemetryConfig()),
		specialists.NewLogsSpecialist(specialists.DefaultLogsConfig()),
		specialists.NewRunbookSpecialist(specialists.DefaultRunbookConfig()),
	}

	fixtureDir := filepath.Join("..", "..", "..", "fixtures", "default")
	provider := inputs.NewFixtureAdapter(fixtureDir, 5*1024*1024)
	approvalStore := remediation.NewApprovalStore(15 * time.Minute)
	runner := orchestrator.NewInvestigationRunner(store, sup, specs, nil, provider).
		WithApprovalStore(approvalStore)
	handler.SetStreamRunner(runner.Run)

	caller := &auth.CallerIdentity{
		InstallationID: "inst-1",
		CloudID:        "cloud-1",
		UserAccountID:  "user-1",
	}
	sendStream := func(msgID, text string) string {
		raw, _ := json.Marshal(map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      "rpc-" + msgID,
			"method":  "SendStreamingMessage",
			"params": map[string]interface{}{
				"message": map[string]interface{}{
					"messageId": msgID,
					"contextId": "ctx-gate-1",
					"role":      "ROLE_USER",
					"parts":     []map[string]string{{"text": text}},
				},
			},
		})
		req := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewReader(raw))
		req = req.WithContext(auth.WithCaller(req.Context(), caller))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec.Body.String()
	}

	// 1. Initial investigation pauses at TASK_STATE_INPUT_REQUIRED
	body1 := sendStream("m-gate-1", "Investigate INC-1")
	if !strings.Contains(body1, a2a.TaskStateInputRequired) || !strings.Contains(body1, "APPROVE CONFIRM-") {
		t.Fatalf("expected INPUT_REQUIRED with CONFIRM code, got:\n%s", body1)
	}

	active, ok := store.GetActiveTaskForContext("ctx-gate-1")
	if !ok || active.Status.State != a2a.TaskStateInputRequired {
		t.Fatalf("expected active task in INPUT_REQUIRED, got %+v (ok=%v)", active, ok)
	}
	ch, ok := approvalStore.GetChallenge(active.ID)
	if !ok {
		t.Fatalf("expected challenge issued for task %s", active.ID)
	}

	// 2. Plain-language reply must NOT bypass the gate
	body2 := sendStream("m-gate-2", "yes please roll it back now")
	if !strings.Contains(body2, a2a.TaskStateInputRequired) || !strings.Contains(body2, "Approval not accepted") {
		t.Fatalf("expected plain-language reply to remain in INPUT_REQUIRED, got:\n%s", body2)
	}

	// 3. Exact typed APPROVE + ACK executes simulated rollback and completes the task
	body3 := sendStream("m-gate-3", "APPROVE "+ch.Code+" ACK notify-db-owner-notice")
	for _, want := range []string{a2a.TaskStateCompleted, "Simulated Remediation Complete", "release-2.8.0", "SIMULATED PASS", "executionOutcome"} {
		if !strings.Contains(body3, want) {
			t.Errorf("expected simulated outcome substring %q after APPROVE+ACK, got:\n%s", want, body3)
		}
	}
}

func TestInvestigationRunner_AgentSessionNestedIssueKey(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)
	sup := orchestrator.NewSupervisor(orchestrator.SupervisorConfig{PerSpecialistTimeout: 2 * time.Second, MaxConcurrent: 3})
	specs := []specialists.Specialist{
		specialists.NewTelemetrySpecialist(specialists.DefaultTelemetryConfig()),
		specialists.NewLogsSpecialist(specialists.DefaultLogsConfig()),
		specialists.NewRunbookSpecialist(specialists.DefaultRunbookConfig()),
	}

	fixtureDir := filepath.Join("..", "..", "..", "fixtures", "default")
	provider := inputs.NewFixtureAdapter(fixtureDir, 5*1024*1024)
	runner := orchestrator.NewInvestigationRunner(store, sup, specs, nil, provider)
	handler.SetStreamRunner(runner.Run)

	// Simulate Agent session invocation where issue key is inside nested metadata URL rather than text
	reqBytes, _ := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      "rpc-sess-1",
		"method":  "SendStreamingMessage",
		"params": map[string]interface{}{
			"message": map[string]interface{}{
				"messageId": "m-sess-1",
				"role":      "ROLE_USER",
				"parts":     []map[string]string{{"text": "Investigate assigned work item"}},
				"metadata": map[string]interface{}{
					"workItem": map[string]interface{}{
						"url": "https://one-atlas-rixp.atlassian.net/browse/ITO-9642",
					},
				},
			},
		},
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewReader(reqBytes)))
	if !strings.Contains(rec.Body.String(), "ITO-9642") {
		t.Fatalf("expected nested issueKey ITO-9642 extracted into brief, got:\n%s", rec.Body.String())
	}
}

func TestInvestigationRunner_MultiPartApprovalCommand(t *testing.T) {
	store := a2a.NewMemoryTaskStore()
	handler := a2a.NewHandler(store)
	sup := orchestrator.NewSupervisor(orchestrator.SupervisorConfig{PerSpecialistTimeout: 2 * time.Second, MaxConcurrent: 3})
	specs := []specialists.Specialist{
		specialists.NewTelemetrySpecialist(specialists.DefaultTelemetryConfig()),
		specialists.NewLogsSpecialist(specialists.DefaultLogsConfig()),
		specialists.NewRunbookSpecialist(specialists.DefaultRunbookConfig()),
	}

	fixtureDir := filepath.Join("..", "..", "..", "fixtures", "default")
	provider := inputs.NewFixtureAdapter(fixtureDir, 5*1024*1024)
	appStore := remediation.NewApprovalStore(15 * time.Minute)
	runner := orchestrator.NewInvestigationRunner(store, sup, specs, nil, provider).WithApprovalStore(appStore)
	handler.SetStreamRunner(runner.Run)

	// 1. Trigger investigation -> INPUT_REQUIRED
	req1, _ := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      "rpc-mp-1",
		"method":  "SendStreamingMessage",
		"params": map[string]interface{}{
			"message": map[string]interface{}{
				"messageId": "m-mp-1",
				"contextId": "ctx-mp-1",
				"role":      "ROLE_USER",
				"parts":     []map[string]string{{"text": "@Quorum investigate ITO-9642"}},
			},
		},
	})
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewReader(req1)))
	activeTask, ok := store.GetActiveTaskForContext("ctx-mp-1")
	if !ok || activeTask.Status.State != a2a.TaskStateInputRequired {
		t.Fatalf("expected INPUT_REQUIRED task, got %+v", activeTask)
	}
	ch, ok := appStore.GetChallenge(activeTask.ID)
	if !ok {
		t.Fatalf("expected challenge issued for task %s", activeTask.ID)
	}

	// 2. Send multi-part reply where Part[0] is context framing and Part[1] has @Quorum + NBSP + backticks
	cmd := fmt.Sprintf("`@Quorum\u00a0APPROVE %s ACK notify-db-owner-notice`", ch.Code)
	req2, _ := json.Marshal(map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      "rpc-mp-2",
		"method":  "SendStreamingMessage",
		"params": map[string]interface{}{
			"message": map[string]interface{}{
				"messageId": "m-mp-2",
				"contextId": "ctx-mp-1",
				"role":      "ROLE_USER",
				"parts": []map[string]string{
					{"text": "Issue context: ITO-9642"},
					{"text": cmd},
				},
			},
		},
	})
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewReader(req2)))
	if !strings.Contains(rec2.Body.String(), "TASK_STATE_COMPLETED") {
		t.Fatalf("expected TASK_STATE_COMPLETED after multi-part typed command, got:\n%s", rec2.Body.String())
	}
}

func TestBringYourOwnIncident_P405(t *testing.T) {
	runScenario := func(
		t *testing.T,
		issueKey string,
		descADF interface{},
		attachments map[string][]byte,
	) (string, panel.PanelView) {
		t.Helper()
		var srvURL string
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/rest/api/3/issue/"+issueKey {
				var attMeta []map[string]interface{}
				for name, data := range attachments {
					attMeta = append(attMeta, map[string]interface{}{
						"filename": name,
						"size":     len(data),
						"content":  srvURL + "/att/" + name,
					})
				}
				_ = json.NewEncoder(w).Encode(map[string]interface{}{
					"key": issueKey,
					"fields": map[string]interface{}{
						"summary":     "BYO incident " + issueKey,
						"description": descADF,
						"attachment":  attMeta,
					},
				})
				return
			}
			if strings.HasPrefix(r.URL.Path, "/att/") {
				name := strings.TrimPrefix(r.URL.Path, "/att/")
				if data, ok := attachments[name]; ok {
					_, _ = w.Write(data)
					return
				}
			}
			http.NotFound(w, r)
		}))
		defer srv.Close()
		srvURL = srv.URL

		st := store.NewMemoryStore()
		_ = st.UpsertInstallation(context.Background(), &store.InstallationRecord{
			InstallationID: "inst-byo",
			CloudID:        "cloud-byo",
			ApiBaseUrl:     srv.URL,
			Active:         true,
		})
		a2aStore := store.NewA2AAdapter(st, "inst-byo", "cloud-byo", "acct-judge")
		handler := a2a.NewHandler(a2aStore)

		sup := orchestrator.NewSupervisor(orchestrator.SupervisorConfig{PerSpecialistTimeout: 2 * time.Second, MaxConcurrent: 3})
		specs := []specialists.Specialist{
			specialists.NewTelemetrySpecialist(specialists.DefaultTelemetryConfig()),
			specialists.NewLogsSpecialist(specialists.DefaultLogsConfig()),
			specialists.NewRunbookSpecialist(specialists.DefaultRunbookConfig()),
		}
		jiraProv := inputs.NewJiraAdapterWithClient(srv.Client(), 5*1024*1024)
		appStore := remediation.NewApprovalStore(15 * time.Minute)
		runner := orchestrator.NewInvestigationRunner(a2aStore, sup, specs, jiraProv, nil).
			WithApprovalStore(appStore)
		handler.SetStreamRunner(runner.Run)

		reqBytes, _ := json.Marshal(map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      "rpc-byo-" + issueKey,
			"method":  "SendStreamingMessage",
			"params": map[string]interface{}{
				"message": map[string]interface{}{
					"messageId": "m-byo-" + issueKey,
					"contextId": "ctx-byo-" + issueKey,
					"role":      "ROLE_USER",
					"parts":     []map[string]string{{"text": "@Quorum please investigate " + issueKey}},
				},
			},
		})
		req := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewReader(reqBytes))
		ctx := auth.WithCaller(req.Context(), &auth.CallerIdentity{
			InstallationID: "inst-byo",
			CloudID:        "cloud-byo",
			UserAccountID:  "acct-judge",
			ApiBaseUrl:     srv.URL,
		})
		ctx = auth.WithUserOAuthToken(ctx, "tok-judge")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req.WithContext(ctx))

		panelH := panel.NewHandler(st)
		pReq := httptest.NewRequest(http.MethodGet, "/api/panel?issueKey="+issueKey, nil).WithContext(ctx)
		pRec := httptest.NewRecorder()
		panelH.ServeHTTP(pRec, pReq)
		var pView panel.PanelView
		_ = json.NewDecoder(pRec.Body).Decode(&pView)
		return rec.Body.String(), pView
	}

	validMetrics := append([]byte{0xEF, 0xBB, 0xBF}, []byte(strings.Join([]string{
		"timestamp,service,error_rate,p95_ms,version",
		"2026-12-01T09:50:00Z,payments-api,0.002,90,v3.3.9",
		"2026-12-01T09:51:00Z,payments-api,0.003,95,v3.3.9",
		"2026-12-01T09:52:00Z,payments-api,0.002,92,v3.3.9",
		"2026-12-01T09:53:00Z,payments-api,0.002,91,v3.3.9",
		"2026-12-01T09:54:00Z,payments-api,0.003,94,v3.3.9",
		"2026-12-01T10:01:00Z,payments-api,0.080,410,v3.4.0",
		"2026-12-01T10:02:00Z,payments-api,0.085,420,v3.4.0",
		"2026-12-01T10:03:00Z,payments-api,0.082,415,v3.4.0",
		"2026-12-01T10:04:00Z,payments-api,0.088,430,v3.4.0",
		"2026-12-01T10:05:00Z,payments-api,0.084,425,v3.4.0",
	}, "\n"))...)

	validLogs := []byte(strings.Join([]string{
		`{"timestamp":"2026-12-01T09:52:00Z","level":"info","service":"payments-api","message":"ok"}`,
		`{"timestamp":"2026-12-01T10:01:00Z","level":"error","service":"payments-api","message":"gateway timeout id=11111111-1111-1111-1111-111111111111"}`,
		`{"timestamp":"2026-12-01T10:02:00Z","level":"error","service":"payments-api","message":"gateway timeout id=22222222-2222-2222-2222-222222222222"}`,
		`{"timestamp":"2026-12-01T10:03:00Z","level":"error","service":"payments-api","message":"gateway timeout id=33333333-3333-3333-3333-333333333333"}`,
		`{"timestamp":"2026-12-01T10:04:00Z","level":"error","service":"payments-api","message":"gateway timeout id=44444444-4444-4444-4444-444444444444"}`,
		`{"timestamp":"2026-12-01T10:05:00Z","level":"error","service":"payments-api","message":"gateway timeout id=55555555-5555-5555-5555-555555555555"}`,
	}, "\n"))

	validRunbook := []byte("# Payments Rollback\nApplies to: payments-api\n## Symptoms\n- Elevated 5xx errors\n## Diagnosis\n1. Check metrics\n## Rollback\n1. Revert v3.4.0 to v3.3.9\n## Preconditions\n- db-compatibility-check\n## Verification\n- Verify 5xx < 1%\n## Limitations\n- Simulated only\n")
	validChecks := []byte(`{"checks":[{"id":"db-compatibility-check","classification":"blocking","status":"satisfied","evidence":{"source":"checks.json","locator":"checks[0]","observedAt":"2026-12-01T10:02:00Z","basis":"verified"}}]}`)

	t.Run("valid BYO dataset with ADF bullets, BOM CSV, and case-variant filename succeeds", func(t *testing.T) {
		adfDesc := map[string]interface{}{
			"type": "doc",
			"content": []map[string]interface{}{
				{"type": "paragraph", "content": []map[string]string{{"type": "text", "text": "- service: payments-api"}}},
				{"type": "paragraph", "content": []map[string]string{{"type": "text", "text": "- deployment: v3.4.0"}}},
				{"type": "paragraph", "content": []map[string]string{{"type": "text", "text": "- deployed_at: 2026-12-01T10:00:00Z"}}},
			},
		}
		sseBody, pView := runScenario(t, "BYO-42", adfDesc, map[string][]byte{
			"Metrics.csv": validMetrics,
			"logs.jsonl":  validLogs,
			"runbook.md":  validRunbook,
			"checks.json": validChecks,
		})
		if !strings.Contains(sseBody, "TASK_STATE_INPUT_REQUIRED") {
			t.Fatalf("expected valid BYO dataset to reach INPUT_REQUIRED, got:\n%s", sseBody)
		}
		if pView.State != panel.StateAwaitingUserInput || pView.Service != "payments-api" {
			t.Fatalf("expected panel awaiting_user_input for payments-api, got %+v", pView)
		}
	})

	badCases := []struct {
		name        string
		desc        string
		attachments map[string][]byte
		wantSubstr  string
	}{
		{
			name:        "missing metrics.csv produces typed attachment message",
			desc:        "Quorum context\nservice: payments-api\ndeployment: v3.4.0\ndeployed_at: 2026-12-01T10:00:00Z",
			attachments: map[string][]byte{"logs.jsonl": validLogs, "runbook.md": validRunbook, "checks.json": validChecks},
			wantSubstr:  "attachment metrics.csv not present on issue",
		},
		{
			name:        "bad CSV header reports missing column error_rate",
			desc:        "Quorum context\nservice: payments-api\ndeployment: v3.4.0\ndeployed_at: 2026-12-01T10:00:00Z",
			attachments: map[string][]byte{"metrics.csv": []byte("timestamp,service,p95_ms\n2026-12-01T10:01:00Z,payments-api,100\n"), "logs.jsonl": validLogs, "runbook.md": validRunbook, "checks.json": validChecks},
			wantSubstr:  `missing required column \"error_rate\"`,
		},
		{
			name:        "malformed JSONL reports rate exceeded",
			desc:        "Quorum context\nservice: payments-api\ndeployment: v3.4.0\ndeployed_at: 2026-12-01T10:00:00Z",
			attachments: map[string][]byte{"metrics.csv": validMetrics, "logs.jsonl": []byte("{bad\n{bad2\n"), "runbook.md": validRunbook, "checks.json": validChecks},
			wantSubstr:  "exceeds threshold",
		},
		{
			name:        "invalid deployed_at reports RFC3339 error",
			desc:        "Quorum context\nservice: payments-api\ndeployment: v3.4.0\ndeployed_at: yesterday",
			attachments: map[string][]byte{"metrics.csv": validMetrics, "logs.jsonl": validLogs, "runbook.md": validRunbook, "checks.json": validChecks},
			wantSubstr:  "deployed_at is not valid RFC3339",
		},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			sseBody, pView := runScenario(t, "BYO-43", tc.desc, tc.attachments)
			if !strings.Contains(sseBody, tc.wantSubstr) {
				t.Fatalf("expected %q in SSE brief, got:\n%s", tc.wantSubstr, sseBody)
			}
			if pView.State != panel.StateProposalBlocked {
				t.Fatalf("expected panel state proposal_blocked on bad BYO input, got %s", pView.State)
			}
		})
	}
}
