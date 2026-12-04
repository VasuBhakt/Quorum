package orchestrator_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"quorum/agent/internal/a2a"
	"quorum/agent/internal/auth"
	"quorum/agent/internal/inputs"
	"quorum/agent/internal/orchestrator"
	"quorum/agent/internal/remediation"
	"quorum/agent/internal/specialists"
	"quorum/agent/internal/store"
)

type storeBackedAuditSink struct {
	s store.Store
}

func (b *storeBackedAuditSink) AppendAudit(ctx context.Context, entry orchestrator.AuditEntry) error {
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

func TestAuditTimeline_P307(t *testing.T) {
	memStore := store.NewMemoryStore()
	defer memStore.Close()
	a2aStore := store.NewA2AAdapter(memStore, "inst-1", "cloud-1", "user-1")
	handler := a2a.NewHandler(a2aStore)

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
	auditSink := &storeBackedAuditSink{s: memStore}

	runner := orchestrator.NewInvestigationRunner(a2aStore, sup, specs, nil, provider).
		WithApprovalStore(approvalStore).
		WithAuditSink(auditSink)
	handler.SetStreamRunner(runner.Run)

	caller := &auth.CallerIdentity{
		InstallationID: "inst-1",
		CloudID:        "cloud-1",
		UserAccountID:  "user-1",
	}

	send := func(msgID, text string) {
		raw, _ := json.Marshal(map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      "rpc-" + msgID,
			"method":  "SendStreamingMessage",
			"params": map[string]interface{}{
				"message": map[string]interface{}{
					"messageId": msgID,
					"contextId": "ctx-audit-1",
					"role":      "ROLE_USER",
					"parts":     []map[string]string{{"text": text}},
				},
			},
		})
		req := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewReader(raw))
		req = req.WithContext(auth.WithCaller(req.Context(), caller))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("unexpected HTTP %d: %s", rec.Code, rec.Body.String())
		}
	}

	// 1. Run investigation -> pauses at INPUT_REQUIRED
	send("m-aud-1", "Investigate INC-1")
	active, ok := a2aStore.GetActiveTaskForContext("ctx-audit-1")
	if !ok {
		t.Fatal("expected active task in INPUT_REQUIRED")
	}
	ch, ok := approvalStore.GetChallenge(active.ID)
	if !ok {
		t.Fatal("expected approval challenge")
	}

	// 2. Approve -> executes simulated remediation -> COMPLETED
	send("m-aud-2", "APPROVE "+ch.Code+" ACK notify-db-owner-notice")

	// Verify append-only audit timeline contains all 8 required P3-07 stages
	records, err := memStore.GetAuditLogScoped(
		context.Background(),
		store.Scope{InstallationID: "inst-1", CloudID: "cloud-1", UserAccountID: "user-1"},
		active.ID,
	)
	if err != nil {
		t.Fatalf("GetAuditLogScoped failed: %v", err)
	}

	seenTypes := make(map[string]int)
	var approverRecorded string
	for _, r := range records {
		seenTypes[r.EventType]++
		if r.EventType == orchestrator.AuditEventApproval {
			approverRecorded = r.ActorID
		}
	}

	required := []string{
		orchestrator.AuditEventAssignment,
		orchestrator.AuditEventDispatch,
		orchestrator.AuditEventFinding,
		orchestrator.AuditEventDiagnosis,
		orchestrator.AuditEventProposal,
		orchestrator.AuditEventApproval,
		orchestrator.AuditEventAction,
		orchestrator.AuditEventOutcome,
	}
	for _, evType := range required {
		if seenTypes[evType] == 0 {
			t.Errorf("audit timeline missing required event type %q (seen=%v)", evType, seenTypes)
		}
	}
	if seenTypes[orchestrator.AuditEventDispatch] != 3 {
		t.Errorf("expected 3 dispatch entries, got %d", seenTypes[orchestrator.AuditEventDispatch])
	}
	if approverRecorded != "user-1" {
		t.Errorf("expected approver actorId user-1, got %q", approverRecorded)
	}

	// Cross-user audit read must fail closed
	if _, err := memStore.GetAuditLogScoped(
		context.Background(),
		store.Scope{InstallationID: "inst-1", CloudID: "cloud-1", UserAccountID: "user-other"},
		active.ID,
	); err == nil {
		t.Fatal("expected cross-user GetAuditLogScoped to fail closed")
	}
}
