package sample_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"quorum/agent/internal/a2a"
	"quorum/agent/internal/auth"
	"quorum/agent/internal/panel"
	"quorum/agent/internal/sample"
	"quorum/agent/internal/store"
)

type fakeJiraState struct {
	mu          sync.Mutex
	nextNum     int
	issues      map[string]*fakeJiraIssue
	forbidWrite bool
	attachCalls int
	createCalls int
	updateCalls int
}

type fakeJiraIssue struct {
	key         string
	id          string
	projectKey  string
	issueType   string
	summary     string
	description map[string]interface{}
	attachments map[string][]byte
}

func newFakeJiraServer() (*fakeJiraState, *httptest.Server) {
	st := &fakeJiraState{
		nextNum: 100,
		issues:  make(map[string]*fakeJiraIssue),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok-alice" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		st.mu.Lock()
		defer st.mu.Unlock()

		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/rest/api/3/project/search"):
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"values": []map[string]string{
					{"key": "ITO", "name": "IT Operations", "projectTypeKey": "service_desk"},
					{"key": "CX", "name": "Core Experience", "projectTypeKey": "product_discovery"},
				},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/project/CX":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"issueTypes": []map[string]interface{}{
					{"name": "Sub-task", "subtask": true},
					{"name": "Idea", "subtask": false},
				},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/rest/api/3/project/ITO":
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"issueTypes": []map[string]interface{}{
					{"name": "Incident", "subtask": false},
					{"name": "Task", "subtask": false},
				},
			})

		case r.Method == http.MethodPost && r.URL.Path == "/rest/api/3/issue":
			if st.forbidWrite {
				http.Error(w, `{"errorMessages":["missing Create Issues permission"]}`, http.StatusForbidden)
				return
			}
			var req struct {
				Fields struct {
					Project struct {
						Key string `json:"key"`
					} `json:"project"`
					IssueType struct {
						Name string `json:"name"`
					} `json:"issuetype"`
					Summary     string                 `json:"summary"`
					Description map[string]interface{} `json:"description"`
				} `json:"fields"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			st.nextNum++
			st.createCalls++
			key := req.Fields.Project.Key + "-" + itoa(st.nextNum)
			id := "10" + itoa(st.nextNum)
			st.issues[key] = &fakeJiraIssue{
				key:         key,
				id:          id,
				projectKey:  req.Fields.Project.Key,
				issueType:   req.Fields.IssueType.Name,
				summary:     req.Fields.Summary,
				description: req.Fields.Description,
				attachments: make(map[string][]byte),
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]string{"id": id, "key": key})

		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/rest/api/3/issue/") && !strings.Contains(r.URL.Path, "/attachments"):
			key := strings.TrimPrefix(r.URL.Path, "/rest/api/3/issue/")
			iss, ok := st.issues[key]
			if !ok {
				http.Error(w, `{"errorMessages":["Issue does not exist"]}`, http.StatusNotFound)
				return
			}
			var atts []map[string]string
			for fname := range iss.attachments {
				atts = append(atts, map[string]string{"filename": fname})
			}
			_ = json.NewEncoder(w).Encode(map[string]interface{}{
				"key": key,
				"fields": map[string]interface{}{
					"summary":    iss.summary,
					"attachment": atts,
				},
			})

		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/rest/api/3/issue/"):
			key := strings.TrimPrefix(r.URL.Path, "/rest/api/3/issue/")
			iss, ok := st.issues[key]
			if !ok {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			st.updateCalls++
			var req struct {
				Fields struct {
					Summary     string                 `json:"summary"`
					Description map[string]interface{} `json:"description"`
				} `json:"fields"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			iss.summary = req.Fields.Summary
			iss.description = req.Fields.Description
			w.WriteHeader(http.StatusNoContent)

		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/attachments"):
			if r.Header.Get("X-Atlassian-Token") != "no-check" {
				http.Error(w, "XSRF check failed", http.StatusForbidden)
				return
			}
			trimmed := strings.TrimPrefix(r.URL.Path, "/rest/api/3/issue/")
			key := strings.TrimSuffix(trimmed, "/attachments")
			iss, ok := st.issues[key]
			if !ok {
				http.Error(w, "not found", http.StatusNotFound)
				return
			}
			mr, err := r.MultipartReader()
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			part, err := mr.NextPart()
			if err != nil || part.FormName() != "file" {
				http.Error(w, "expected multipart field named file", http.StatusBadRequest)
				return
			}
			data, _ := io.ReadAll(part)
			iss.attachments[part.FileName()] = data
			st.attachCalls++
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode([]map[string]string{{"filename": part.FileName()}})

		default:
			http.Error(w, "unexpected route "+r.Method+" "+r.URL.Path, http.StatusNotFound)
		}
	}))
	return st, srv
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

func TestSampleService_LoadEmbeddedAndIdempotentReset(t *testing.T) {
	fakeJira, srv := newFakeJiraServer()
	defer srv.Close()

	memStore := store.NewMemoryStore()
	svc := sample.NewServiceWithClient(memStore, sample.Config{
		FixturesDir:         "/definitely/missing/path", // exercises embedded fallback
		PreferredIssueTypes: []string{"Incident", "Task", "Idea"},
	}, srv.Client())

	aliceScope := store.Scope{
		InstallationID: "inst-1",
		CloudID:        "cloud-1",
		UserAccountID:  "acct-alice",
	}
	ctx := context.Background()
	_ = memStore.UpsertInstallation(ctx, &store.InstallationRecord{
		InstallationID: aliceScope.InstallationID,
		CloudID:        aliceScope.CloudID,
		ApiBaseUrl:     srv.URL,
		Active:         true,
	})

	// 1. First Load creates a real Jira issue in CX with Idea issueType + all 4 attachments
	res1, err := svc.Load(ctx, aliceScope, srv.URL, "tok-alice", "CX")
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if res1.Status != "created" || res1.IssueKey != "CX-101" || len(res1.Attachments) != 4 {
		t.Fatalf("unexpected Load result: %+v", res1)
	}
	if fakeJira.issues["CX-101"].issueType != "Idea" {
		t.Fatalf("expected non-subtask issueType Idea for CX, got %s", fakeJira.issues["CX-101"].issueType)
	}
	if fakeJira.attachCalls != 4 {
		t.Fatalf("expected 4 attachment uploads, got %d", fakeJira.attachCalls)
	}

	// Simulate user running an investigation in INPUT_REQUIRED on CX-101
	_ = memStore.SaveTask(ctx, &store.TaskRecord{
		ID:             "task-sample-1",
		ContextID:      "ctx-sample-1",
		InstallationID: aliceScope.InstallationID,
		CloudID:        aliceScope.CloudID,
		UserAccountID:  aliceScope.UserAccountID,
		State:          a2a.TaskStateInputRequired,
		Metadata:       map[string]interface{}{"issueKey": "CX-101"},
	})
	// Simulate someone deleting 1 attachment in Jira and mutating summary
	fakeJira.mu.Lock()
	delete(fakeJira.issues["CX-101"].attachments, "checks.json")
	fakeJira.issues["CX-101"].summary = "corrupted summary"
	fakeJira.mu.Unlock()

	// 2. First Reset restores issue summary/ADF, uploads ONLY missing checks.json, cancels active task
	reset1, err := svc.Reset(ctx, aliceScope, srv.URL, "tok-alice", "")
	if err != nil {
		t.Fatalf("Reset #1 failed: %v", err)
	}
	if reset1.IssueKey != "CX-101" || len(reset1.Attachments) != 4 {
		t.Fatalf("unexpected Reset #1 result: %+v", reset1)
	}
	if fakeJira.attachCalls != 5 {
		t.Fatalf("expected exactly 1 missing attachment upload on Reset #1 (total 5), got %d", fakeJira.attachCalls)
	}
	taskAfter, _ := memStore.GetTaskScoped(ctx, aliceScope, "task-sample-1")
	if taskAfter.State != a2a.TaskStateCanceled {
		t.Fatalf("expected active sample task canceled on reset, got %s", taskAfter.State)
	}

	// Verify GET /api/panel returns Ready after reset (does not show stale canceled task)
	panelH := panel.NewHandler(memStore)
	pReq := httptest.NewRequest(http.MethodGet, "/api/panel?issueKey=CX-101", nil)
	pReq = pReq.WithContext(auth.WithCaller(pReq.Context(), &auth.CallerIdentity{
		InstallationID: aliceScope.InstallationID,
		CloudID:        aliceScope.CloudID,
		UserAccountID:  aliceScope.UserAccountID,
	}))
	pRec := httptest.NewRecorder()
	panelH.ServeHTTP(pRec, pReq)
	var pView panel.PanelView
	if err := json.NewDecoder(pRec.Body).Decode(&pView); err != nil {
		t.Fatalf("decode panel response: %v", err)
	}
	if pView.State != panel.StateReady {
		t.Fatalf("expected panel state Ready immediately after Reset, got %s", pView.State)
	}

	// 3. Repeat Reset #2 is idempotent: zero new issues or duplicate attachments
	reset2, err := svc.Reset(ctx, aliceScope, srv.URL, "tok-alice", "")
	if err != nil {
		t.Fatalf("Reset #2 failed: %v", err)
	}
	if reset2.IssueKey != "CX-101" || fakeJira.createCalls != 1 || fakeJira.attachCalls != 5 {
		t.Fatalf("Reset #2 should be idempotent (createCalls=%d attachCalls=%d issueKey=%s)",
			fakeJira.createCalls, fakeJira.attachCalls, reset2.IssueKey)
	}

	// 4. If issue was deleted from Jira (404), Reset recreates a fresh issue cleanly
	fakeJira.mu.Lock()
	delete(fakeJira.issues, "CX-101")
	fakeJira.mu.Unlock()
	reset3, err := svc.Reset(ctx, aliceScope, srv.URL, "tok-alice", "")
	if err != nil {
		t.Fatalf("Reset #3 after deletion failed: %v", err)
	}
	if reset3.Status != "created" || reset3.IssueKey != "CX-102" || len(reset3.Attachments) != 4 {
		t.Fatalf("expected recreation as CX-102 after 404, got %+v", reset3)
	}

	// 5. Isolation: User B cannot see Alice's sample record
	bobScope := store.Scope{InstallationID: "inst-1", CloudID: "cloud-1", UserAccountID: "acct-bob"}
	if _, err := memStore.GetSampleScoped(ctx, bobScope); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected ErrNotFound for Bob's sample scope, got %v", err)
	}
}

func TestSampleHandler_PermissionErrorsAndAuth(t *testing.T) {
	fakeJira, srv := newFakeJiraServer()
	defer srv.Close()

	sqlStore, err := store.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("NewSQLiteStore: %v", err)
	}
	defer sqlStore.Close()
	_ = sqlStore.UpsertInstallation(context.Background(), &store.InstallationRecord{
		InstallationID: "inst-1",
		CloudID:        "cloud-1",
		ApiBaseUrl:     srv.URL,
		Active:         true,
	})

	svc := sample.NewServiceWithClient(sqlStore, sample.Config{}, srv.Client())
	h := sample.NewHandler(svc, sqlStore)

	withCallerCtx := func(r *http.Request, token string) *http.Request {
		ctx := auth.WithCaller(r.Context(), &auth.CallerIdentity{
			InstallationID: "inst-1",
			CloudID:        "cloud-1",
			UserAccountID:  "acct-alice",
			ApiBaseUrl:     srv.URL,
		})
		if token != "" {
			ctx = auth.WithUserOAuthToken(ctx, token)
		}
		return r.WithContext(ctx)
	}

	// Missing user OAuth token fails closed with 403
	reqNoTok := withCallerCtx(httptest.NewRequest(http.MethodPost, "/api/sample/load", bytes.NewBufferString(`{}`)), "")
	recNoTok := httptest.NewRecorder()
	h.HandleLoad(recNoTok, reqNoTok)
	if recNoTok.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when user OAuth token missing, got %d (%s)", recNoTok.Code, recNoTok.Body.String())
	}

	// Jira 403 permission failure returns clear 403 error rather than falling back
	fakeJira.mu.Lock()
	fakeJira.forbidWrite = true
	fakeJira.mu.Unlock()

	req403 := withCallerCtx(httptest.NewRequest(http.MethodPost, "/api/sample/load", bytes.NewBufferString(`{"projectKey":"ITO"}`)), "tok-alice")
	rec403 := httptest.NewRecorder()
	h.HandleLoad(rec403, req403)
	if rec403.Code != http.StatusForbidden || !strings.Contains(rec403.Body.String(), "write:jira-work") {
		t.Fatalf("expected 403 with write:jira-work guidance, got %d (%s)", rec403.Code, rec403.Body.String())
	}

	// Successful SQLite load persistence round-trip
	fakeJira.mu.Lock()
	fakeJira.forbidWrite = false
	fakeJira.mu.Unlock()
	reqOK := withCallerCtx(httptest.NewRequest(http.MethodPost, "/api/sample/load", bytes.NewBufferString(`{"projectKey":"ITO"}`)), "tok-alice")
	recOK := httptest.NewRecorder()
	h.HandleLoad(recOK, reqOK)
	if recOK.Code != http.StatusOK {
		t.Fatalf("expected 200 on SQLite HandleLoad, got %d (%s)", recOK.Code, recOK.Body.String())
	}

	reqStatus := withCallerCtx(httptest.NewRequest(http.MethodGet, "/api/sample", nil), "tok-alice")
	recStatus := httptest.NewRecorder()
	h.HandleStatus(recStatus, reqStatus)
	if recStatus.Code != http.StatusOK || !strings.Contains(recStatus.Body.String(), "ITO-101") {
		t.Fatalf("expected GET /api/sample to include ITO-101 from SQLite, got %d (%s)", recStatus.Code, recStatus.Body.String())
	}
}
