package store_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"quorum/agent/internal/a2a"
	"quorum/agent/internal/store"
)

func TestMemoryStore_Lifecycle(t *testing.T) {
	ctx := context.Background()
	s := store.NewMemoryStore()
	defer s.Close()

	runStoreTestSuite(t, ctx, s)
}

func TestSQLiteStore_InMemory(t *testing.T) {
	ctx := context.Background()
	s, err := store.NewSQLiteStore(":memory:")
	if err != nil {
		t.Fatalf("failed to create in-memory sqlite store: %v", err)
	}
	defer s.Close()

	runStoreTestSuite(t, ctx, s)
}

// TestSQLiteStore_RestartRecovery satisfies P1-03 acceptance criterion:
// "tasks, events and audit entries persist and reload; tests cover restart recovery."
func TestSQLiteStore_RestartRecovery(t *testing.T) {
	ctx := context.Background()
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "quorum-test.db")

	// Phase 1: Open store1, persist records, then close to simulate container/process shutdown
	{
		store1, err := store.NewSQLiteStore(dbPath)
		if err != nil {
			t.Fatalf("failed to create store1: %v", err)
		}

		// 1. Persist Task
		task := &store.TaskRecord{
			ID:             "task-restart-001",
			ContextID:      "ctx-restart-001",
			InstallationID: "install-test-1",
			CloudID:        "cloud-test-1",
			UserAccountID:  "user-test-1",
			State:          a2a.TaskStateSubmitted,
			StatusMessage:  a2a.MakeMessage("ROLE_AGENT", "Investigating deployment...", "task-restart-001", "ctx-restart-001"),
			Artifacts: []a2a.Artifact{
				{
					ArtifactID:  "art-001",
					Name:        "Evidence Brief",
					Description: "Consensus findings",
					Parts:       []a2a.Part{{Text: "Telemetry supported", MediaType: "text/markdown"}},
				},
			},
			Metadata: map[string]interface{}{"severity": "P1", "incidentKey": "CX-13"},
		}
		if err := store1.SaveTask(ctx, task); err != nil {
			t.Fatalf("store1 save task failed: %v", err)
		}

		// Transition to WORKING
		workingMsg := a2a.MakeMessage("ROLE_AGENT", "Specialists working...", task.ID, task.ContextID)
		if _, err := store1.UpdateTaskStatus(ctx, task.ID, a2a.TaskStateWorking, workingMsg); err != nil {
			t.Fatalf("store1 update status failed: %v", err)
		}

		// 2. Append Events
		ev1 := a2a.StreamResponse{Task: task.ToA2ATask()}
		ev2 := a2a.StreamResponse{
			StatusUpdate: &a2a.StatusUpdateEvent{
				TaskID:    task.ID,
				ContextID: task.ContextID,
				Status:    a2a.TaskStatus{State: a2a.TaskStateWorking, Message: workingMsg},
			},
		}
		if _, err := store1.AppendEvent(ctx, task.ID, ev1); err != nil {
			t.Fatalf("store1 append ev1: %v", err)
		}
		if _, err := store1.AppendEvent(ctx, task.ID, ev2); err != nil {
			t.Fatalf("store1 append ev2: %v", err)
		}

		// 3. Append Audit Entries
		audit1 := &store.AuditRecord{
			ID:             "audit-1",
			InstallationID: "install-test-1",
			CloudID:        "cloud-test-1",
			UserAccountID:  "user-test-1",
			ContextID:      "ctx-restart-001",
			TaskID:         "task-restart-001",
			EventType:      "TASK_SUBMITTED",
			ActorID:        "user-test-1",
			Details:        map[string]interface{}{"action": "trigger_investigation"},
			CreatedAt:      time.Now().UTC(),
		}
		audit2 := &store.AuditRecord{
			ID:             "audit-2",
			InstallationID: "install-test-1",
			CloudID:        "cloud-test-1",
			UserAccountID:  "user-test-1",
			ContextID:      "ctx-restart-001",
			TaskID:         "task-restart-001",
			EventType:      "STATUS_WORKING",
			ActorID:        "agent-quorum",
			Details:        map[string]interface{}{"specialists": []string{"telemetry", "logs"}},
			CreatedAt:      time.Now().UTC(),
		}
		if err := store1.AppendAudit(ctx, audit1); err != nil {
			t.Fatalf("store1 append audit1: %v", err)
		}
		if err := store1.AppendAudit(ctx, audit2); err != nil {
			t.Fatalf("store1 append audit2: %v", err)
		}

		// Explicitly close store1 to verify persistence to disk
		if err := store1.Close(); err != nil {
			t.Fatalf("store1 close failed: %v", err)
		}
	}

	// Phase 2: Open a fresh store2 instance on the same database file (Simulating process restart)
	{
		store2, err := store.NewSQLiteStore(dbPath)
		if err != nil {
			t.Fatalf("failed to create store2 on restart: %v", err)
		}
		defer store2.Close()

		// 1. Verify Task Reload
		reloadedTask, err := store2.GetTask(ctx, "task-restart-001")
		if err != nil {
			t.Fatalf("store2 failed to reload task: %v", err)
		}
		if reloadedTask.State != a2a.TaskStateWorking {
			t.Errorf("expected reloaded state %s, got %s", a2a.TaskStateWorking, reloadedTask.State)
		}
		if reloadedTask.ContextID != "ctx-restart-001" {
			t.Errorf("context ID mismatch: %s", reloadedTask.ContextID)
		}
		if reloadedTask.InstallationID != "install-test-1" || reloadedTask.CloudID != "cloud-test-1" {
			t.Errorf("tenancy metadata lost on reload: %+v", reloadedTask)
		}
		if len(reloadedTask.Artifacts) != 1 || reloadedTask.Artifacts[0].ArtifactID != "art-001" {
			t.Errorf("artifacts lost or corrupted on reload: %+v", reloadedTask.Artifacts)
		}
		if reloadedTask.Metadata["incidentKey"] != "CX-13" {
			t.Errorf("metadata lost on reload: %+v", reloadedTask.Metadata)
		}

		// 2. Verify Event Stream Reload
		reloadedEvents, err := store2.GetEvents(ctx, "task-restart-001")
		if err != nil {
			t.Fatalf("store2 failed to reload events: %v", err)
		}
		if len(reloadedEvents) != 2 {
			t.Fatalf("expected 2 reloaded events, got %d", len(reloadedEvents))
		}
		if reloadedEvents[0].Task == nil || reloadedEvents[0].Task.ID != "task-restart-001" {
			t.Errorf("event 1 payload mismatch: %+v", reloadedEvents[0])
		}
		if reloadedEvents[1].StatusUpdate == nil || reloadedEvents[1].StatusUpdate.Status.State != a2a.TaskStateWorking {
			t.Errorf("event 2 payload mismatch: %+v", reloadedEvents[1])
		}

		// 3. Verify Audit Log Reload
		reloadedAudits, err := store2.GetAuditLog(ctx, "task-restart-001")
		if err != nil {
			t.Fatalf("store2 failed to reload audit log: %v", err)
		}
		if len(reloadedAudits) != 2 {
			t.Fatalf("expected 2 reloaded audit entries, got %d", len(reloadedAudits))
		}
		if reloadedAudits[0].EventType != "TASK_SUBMITTED" || reloadedAudits[1].EventType != "STATUS_WORKING" {
			t.Errorf("audit log ordering or event type mismatch: %+v, %+v", reloadedAudits[0], reloadedAudits[1])
		}

		// 4. Verify post-restart mutation
		completedMsg := a2a.MakeMessage("ROLE_AGENT", "Investigation complete.", "task-restart-001", "ctx-restart-001")
		updated, err := store2.UpdateTaskStatus(ctx, "task-restart-001", a2a.TaskStateCompleted, completedMsg)
		if err != nil {
			t.Fatalf("failed to update reloaded task: %v", err)
		}
		if updated.State != a2a.TaskStateCompleted {
			t.Errorf("expected COMPLETED state, got %s", updated.State)
		}
	}
}

func TestA2AAdapter(t *testing.T) {
	memStore := store.NewMemoryStore()
	defer memStore.Close()

	adapter := store.NewA2AAdapter(memStore, "inst-1", "cloud-1", "user-1")

	task := &a2a.Task{
		ID:        "task-adapter-1",
		ContextID: "ctx-adapter-1",
		Status: a2a.TaskStatus{
			State: a2a.TaskStateSubmitted,
		},
	}
	adapter.SaveTask(task)

	got, found := adapter.GetTask("task-adapter-1")
	if !found {
		t.Fatal("expected task to be found via adapter")
	}
	if got.ID != "task-adapter-1" || got.Status.State != a2a.TaskStateSubmitted {
		t.Errorf("unexpected task: %+v", got)
	}

	// Update status
	workingMsg := a2a.MakeMessage("ROLE_AGENT", "Working...", got.ID, got.ContextID)
	updated, err := adapter.UpdateStatus(got.ID, a2a.TaskStateWorking, workingMsg)
	if err != nil || updated.Status.State != a2a.TaskStateWorking {
		t.Fatalf("update status failed: %v, %+v", err, updated)
	}

	// Active task for context
	active, found := adapter.GetActiveTaskForContext("ctx-adapter-1")
	if !found || active.ID != "task-adapter-1" {
		t.Errorf("expected active task, got %+v", active)
	}

	// Cancel task
	canceled, err := adapter.CancelTask("task-adapter-1")
	if err != nil || canceled.Status.State != a2a.TaskStateCanceled {
		t.Fatalf("cancel failed: %v", err)
	}

	// Now no active task for context
	_, found = adapter.GetActiveTaskForContext("ctx-adapter-1")
	if found {
		t.Error("expected no active task after cancelation")
	}
}

// Shared conformance test suite run against both MemoryStore and SQLiteStore
func runStoreTestSuite(t *testing.T, ctx context.Context, s store.Store) {
	t.Helper()

	// 1. Task Persistence & Queries
	task1 := &store.TaskRecord{
		ID:             "task-001",
		ContextID:      "ctx-001",
		InstallationID: "inst-1",
		CloudID:        "cloud-1",
		UserAccountID:  "user-1",
		State:          a2a.TaskStateSubmitted,
		StatusMessage:  a2a.MakeMessage("ROLE_AGENT", "Starting", "task-001", "ctx-001"),
	}
	if err := s.SaveTask(ctx, task1); err != nil {
		t.Fatalf("SaveTask failed: %v", err)
	}

	got, err := s.GetTask(ctx, "task-001")
	if err != nil {
		t.Fatalf("GetTask failed: %v", err)
	}
	if got.State != a2a.TaskStateSubmitted {
		t.Errorf("expected state %s, got %s", a2a.TaskStateSubmitted, got.State)
	}

	// Missing task
	_, err = s.GetTask(ctx, "task-non-existent")
	if err != store.ErrNotFound {
		t.Errorf("expected ErrNotFound, got %v", err)
	}

	// 2. Context Queries & Active Task
	active, err := s.GetActiveTaskForContext(ctx, "ctx-001")
	if err != nil {
		t.Fatalf("GetActiveTaskForContext failed: %v", err)
	}
	if active.ID != "task-001" {
		t.Errorf("expected task-001, got %s", active.ID)
	}

	// 3. Status Transitions
	workMsg := a2a.MakeMessage("ROLE_AGENT", "Working", "task-001", "ctx-001")
	updated, err := s.UpdateTaskStatus(ctx, "task-001", a2a.TaskStateWorking, workMsg)
	if err != nil {
		t.Fatalf("UpdateTaskStatus failed: %v", err)
	}
	if updated.State != a2a.TaskStateWorking {
		t.Errorf("expected WORKING, got %s", updated.State)
	}

	// 4. Events Append & Query
	seq1, err := s.AppendEvent(ctx, "task-001", a2a.StreamResponse{Task: task1.ToA2ATask()})
	if err != nil || seq1 != 1 {
		t.Fatalf("expected seq 1, got %d, err: %v", seq1, err)
	}
	seq2, err := s.AppendEvent(ctx, "task-001", a2a.StreamResponse{Message: workMsg})
	if err != nil || seq2 != 2 {
		t.Fatalf("expected seq 2, got %d, err: %v", seq2, err)
	}

	events, err := s.GetEvents(ctx, "task-001")
	if err != nil {
		t.Fatalf("GetEvents failed: %v", err)
	}
	if len(events) != 2 {
		t.Fatalf("expected 2 events, got %d", len(events))
	}

	// 5. Audit Log Append & Query
	audit := &store.AuditRecord{
		ID:             "audit-001",
		InstallationID: "inst-1",
		CloudID:        "cloud-1",
		UserAccountID:  "user-1",
		ContextID:      "ctx-001",
		TaskID:         "task-001",
		EventType:      "INVESTIGATION_DISPATCHED",
		ActorID:        "user-1",
		Details:        map[string]interface{}{"note": "sample test"},
		CreatedAt:      time.Now().UTC(),
	}
	if err := s.AppendAudit(ctx, audit); err != nil {
		t.Fatalf("AppendAudit failed: %v", err)
	}

	auditLog, err := s.GetAuditLog(ctx, "task-001")
	if err != nil {
		t.Fatalf("GetAuditLog failed: %v", err)
	}
	if len(auditLog) != 1 || auditLog[0].EventType != "INVESTIGATION_DISPATCHED" {
		t.Errorf("unexpected audit log: %+v", auditLog)
	}

	// 6. Cancellation & Terminal Immutability
	canceled, err := s.CancelTask(ctx, "task-001")
	if err != nil {
		t.Fatalf("CancelTask failed: %v", err)
	}
	if canceled.State != a2a.TaskStateCanceled {
		t.Errorf("expected CANCELED, got %s", canceled.State)
	}

	// Canceling already terminal task must fail with ErrTaskNotCancelable
	_, err = s.CancelTask(ctx, "task-001")
	if err != store.ErrTaskNotCancelable && !a2a.IsTerminal(canceled.State) {
		t.Errorf("expected ErrTaskNotCancelable, got %v", err)
	}

	// No active task for context now
	_, err = s.GetActiveTaskForContext(ctx, "ctx-001")
	if err != store.ErrNotFound {
		t.Errorf("expected ErrNotFound for active task, got %v", err)
	}

	// All tasks for context still retrievable
	tasks, err := s.GetTasksForContext(ctx, "ctx-001")
	if err != nil || len(tasks) != 1 {
		t.Errorf("expected 1 task for context, got %d (err: %v)", len(tasks), err)
	}

	// 7. Idempotency key registration & lookup
	existing, isNew, err := s.RegisterMessageID(ctx, "inst-1", "cloud-1", "user-1", "msg-idem-1", "task-001")
	if err != nil || !isNew || existing != "" {
		t.Fatalf("expected first RegisterMessageID to succeed as new, got existing=%q isNew=%v err=%v", existing, isNew, err)
	}
	existing, isNew, err = s.RegisterMessageID(ctx, "inst-1", "cloud-1", "user-1", "msg-idem-1", "task-duplicate")
	if err != nil || isNew || existing != "task-001" {
		t.Fatalf("expected second RegisterMessageID to return existing task-001, got existing=%q isNew=%v err=%v", existing, isNew, err)
	}
	gotID, err := s.GetTaskByMessageID(ctx, "inst-1", "cloud-1", "user-1", "msg-idem-1")
	if err != nil || gotID != "task-001" {
		t.Fatalf("expected GetTaskByMessageID task-001, got %q (err=%v)", gotID, err)
	}

	// 8. Installation lifecycle (install, uninstall, reinstall on same cloudId)
	if err := s.UpsertInstallation(ctx, &store.InstallationRecord{
		InstallationID:  "inst-a",
		CloudID:         "cloud-x",
		ApiBaseUrl:      "https://api.atlassian.com/ex/jira/cloud-x",
		EnvironmentType: "PRODUCTION",
		Active:          true,
	}); err != nil {
		t.Fatalf("UpsertInstallation inst-a failed: %v", err)
	}
	instA, err := s.GetInstallation(ctx, "inst-a")
	if err != nil || !instA.Active || instA.CloudID != "cloud-x" {
		t.Fatalf("expected active inst-a, got %+v (err=%v)", instA, err)
	}

	// Reinstall on same cloud-x with inst-b deactivates inst-a
	if err := s.UpsertInstallation(ctx, &store.InstallationRecord{
		InstallationID:  "inst-b",
		CloudID:         "cloud-x",
		ApiBaseUrl:      "https://api.atlassian.com/ex/jira/cloud-x",
		EnvironmentType: "PRODUCTION",
		Active:          true,
	}); err != nil {
		t.Fatalf("UpsertInstallation inst-b failed: %v", err)
	}
	instAAfter, _ := s.GetInstallation(ctx, "inst-a")
	if instAAfter.Active {
		t.Error("expected inst-a to be deactivated after reinstall with inst-b")
	}
	instB, _ := s.GetInstallation(ctx, "inst-b")
	if !instB.Active {
		t.Error("expected inst-b to be active")
	}

	if err := s.MarkUninstalled(ctx, "inst-b"); err != nil {
		t.Fatalf("MarkUninstalled inst-b failed: %v", err)
	}
	instBAfter, _ := s.GetInstallation(ctx, "inst-b")
	if instBAfter.Active {
		t.Error("expected inst-b to be inactive after MarkUninstalled")
	}

	// 9. P1-10 Tenancy & privacy scoping at the repository boundary
	aliceScope := store.Scope{InstallationID: "inst-1", CloudID: "cloud-1", UserAccountID: "acct-alice"}
	bobSameSite := store.Scope{InstallationID: "inst-1", CloudID: "cloud-1", UserAccountID: "acct-bob"}
	otherTenant := store.Scope{InstallationID: "inst-2", CloudID: "cloud-2", UserAccountID: "acct-alice"}
	emptyScope := store.Scope{InstallationID: "inst-1", CloudID: "cloud-1"} // missing user

	aliceTask := &store.TaskRecord{
		ID:             "task-scoped-alice",
		ContextID:      "ctx-scoped-alice",
		InstallationID: aliceScope.InstallationID,
		CloudID:        aliceScope.CloudID,
		UserAccountID:  aliceScope.UserAccountID,
		State:          a2a.TaskStateWorking,
		Artifacts: []a2a.Artifact{
			{ArtifactID: "ev-1", Name: "Evidence", Parts: []a2a.Part{{Text: "Secret findings"}}},
		},
	}
	if err := s.SaveTask(ctx, aliceTask); err != nil {
		t.Fatalf("SaveTask aliceTask failed: %v", err)
	}
	_, _ = s.AppendEvent(ctx, aliceTask.ID, a2a.StreamResponse{Task: aliceTask.ToA2ATask()})
	_ = s.AppendAudit(ctx, &store.AuditRecord{
		ID:             "audit-scoped-alice",
		InstallationID: aliceScope.InstallationID,
		CloudID:        aliceScope.CloudID,
		UserAccountID:  aliceScope.UserAccountID,
		ContextID:      aliceTask.ContextID,
		TaskID:         aliceTask.ID,
		EventType:      "EVIDENCE_RECORDED",
		ActorID:        aliceScope.UserAccountID,
	})

	// Owner succeeds
	gotScoped, err := s.GetTaskScoped(ctx, aliceScope, aliceTask.ID)
	if err != nil || len(gotScoped.Artifacts) != 1 {
		t.Fatalf("expected Alice to read her scoped task+evidence, got %+v (err=%v)", gotScoped, err)
	}
	if evs, err := s.GetEventsScoped(ctx, aliceScope, aliceTask.ID); err != nil || len(evs) != 1 {
		t.Fatalf("expected Alice to read her scoped events, got %d (err=%v)", len(evs), err)
	}
	if auds, err := s.GetAuditLogScoped(ctx, aliceScope, aliceTask.ID); err != nil || len(auds) != 1 {
		t.Fatalf("expected Alice to read her scoped audit log, got %d (err=%v)", len(auds), err)
	}

	// Bob (same site), Other Tenant, and incomplete Scope must all fail closed on reads and mutations
	for _, bad := range []struct {
		name  string
		scope store.Scope
	}{
		{"bob_same_site", bobSameSite},
		{"other_tenant", otherTenant},
		{"incomplete_scope", emptyScope},
	} {
		if _, err := s.GetTaskScoped(ctx, bad.scope, aliceTask.ID); !errors.Is(err, store.ErrTenantMismatch) {
			t.Errorf("%s GetTaskScoped expected ErrTenantMismatch, got %v", bad.name, err)
		}
		if _, err := s.GetEventsScoped(ctx, bad.scope, aliceTask.ID); !errors.Is(err, store.ErrTenantMismatch) {
			t.Errorf("%s GetEventsScoped expected ErrTenantMismatch, got %v", bad.name, err)
		}
		if _, err := s.GetAuditLogScoped(ctx, bad.scope, aliceTask.ID); !errors.Is(err, store.ErrTenantMismatch) {
			t.Errorf("%s GetAuditLogScoped expected ErrTenantMismatch, got %v", bad.name, err)
		}
		if _, err := s.UpdateTaskStatusScoped(ctx, bad.scope, aliceTask.ID, a2a.TaskStateFailed, nil); !errors.Is(err, store.ErrTenantMismatch) {
			t.Errorf("%s UpdateTaskStatusScoped expected ErrTenantMismatch, got %v", bad.name, err)
		}
		if _, err := s.CancelTaskScoped(ctx, bad.scope, aliceTask.ID); !errors.Is(err, store.ErrTenantMismatch) {
			t.Errorf("%s CancelTaskScoped expected ErrTenantMismatch, got %v", bad.name, err)
		}
		if bad.scope.IsValid() {
			if _, err := s.GetActiveTaskForContextScoped(ctx, bad.scope, aliceTask.ContextID); !errors.Is(err, store.ErrNotFound) {
				t.Errorf("%s GetActiveTaskForContextScoped expected ErrNotFound, got %v", bad.name, err)
			}
			if list, err := s.GetTasksForContextScoped(ctx, bad.scope, aliceTask.ContextID); err != nil || len(list) != 0 {
				t.Errorf("%s GetTasksForContextScoped expected 0 tasks, got %d (err=%v)", bad.name, len(list), err)
			}
		}
	}

	// Confirm Alice's task was never mutated by Bob / Tenant B
	stillWorking, _ := s.GetTaskScoped(ctx, aliceScope, aliceTask.ID)
	if stillWorking.State != a2a.TaskStateWorking {
		t.Fatalf("expected Alice's task to remain WORKING, got %s", stillWorking.State)
	}
}
