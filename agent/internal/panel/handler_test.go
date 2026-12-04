package panel_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"quorum/agent/internal/a2a"
	"quorum/agent/internal/auth"
	"quorum/agent/internal/panel"
	"quorum/agent/internal/store"
)

func TestBuildPanelView_AllStates_P401_P402(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name      string
		issueKey  string
		installed bool
		task      *store.TaskRecord
		wantState panel.PanelState
	}{
		{
			name:      "not configured",
			issueKey:  "CX-15",
			installed: false,
			wantState: panel.StateNotConfigured,
		},
		{
			name:      "empty when no issueKey and no task",
			issueKey:  "",
			installed: true,
			wantState: panel.StateEmpty,
		},
		{
			name:      "ready when issue exists with no task yet",
			issueKey:  "CX-15",
			installed: true,
			wantState: panel.StateReady,
		},
		{
			name:      "running during active investigation",
			issueKey:  "CX-15",
			installed: true,
			task: &store.TaskRecord{
				ID:        "t-run",
				State:     a2a.TaskStateWorking,
				CreatedAt: now.Add(-12 * time.Second),
			},
			wantState: panel.StateRunning,
		},
		{
			name:      "partial when specialist failed",
			issueKey:  "CX-15",
			installed: true,
			task: &store.TaskRecord{
				ID:    "t-part",
				State: a2a.TaskStateCompleted,
				Metadata: map[string]interface{}{
					"panelSnapshot": map[string]interface{}{
						"partialFailure": true,
					},
				},
			},
			wantState: panel.StatePartial,
		},
		{
			name:      "conflict when diagnosis contains conflicts",
			issueKey:  "CX-15",
			installed: true,
			task: &store.TaskRecord{
				ID:    "t-conf",
				State: a2a.TaskStateCompleted,
				Metadata: map[string]interface{}{
					"panelSnapshot": map[string]interface{}{
						"diagnosis": map[string]interface{}{
							"support":   "plausible",
							"conflicts": []map[string]interface{}{{"code": "CROSS_SIGNAL_TIME_CONFLICT"}},
						},
					},
				},
			},
			wantState: panel.StateConflict,
		},
		{
			name:      "proposal blocked when gate fails",
			issueKey:  "CX-15",
			installed: true,
			task: &store.TaskRecord{
				ID:    "t-blk",
				State: a2a.TaskStateCompleted,
				Metadata: map[string]interface{}{
					"panelSnapshot": map[string]interface{}{
						"proposal": map[string]interface{}{
							"proposalStatus":  "blocked",
							"blockingReasons": []string{"blocking_prerequisite_unsatisfied"},
						},
					},
				},
			},
			wantState: panel.StateProposalBlocked,
		},
		{
			name:      "awaiting user input in INPUT_REQUIRED",
			issueKey:  "CX-15",
			installed: true,
			task: &store.TaskRecord{
				ID:    "t-wait",
				State: a2a.TaskStateInputRequired,
				Metadata: map[string]interface{}{
					"panelSnapshot": map[string]interface{}{
						"approvalCode":    "CONFIRM-123ABC",
						"expectedCommand": "APPROVE CONFIRM-123ABC",
					},
				},
			},
			wantState: panel.StateAwaitingUserInput,
		},
		{
			name:      "done when simulated outcome present",
			issueKey:  "CX-15",
			installed: true,
			task: &store.TaskRecord{
				ID:    "t-done",
				State: a2a.TaskStateCompleted,
				Metadata: map[string]interface{}{
					"panelSnapshot": map[string]interface{}{
						"outcome": map[string]interface{}{"environment": "simulated"},
					},
				},
			},
			wantState: panel.StateDone,
		},
		{
			name:      "failed or canceled",
			issueKey:  "CX-15",
			installed: true,
			task: &store.TaskRecord{
				ID:    "t-fail",
				State: a2a.TaskStateCanceled,
			},
			wantState: panel.StateFailed,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			view := panel.BuildPanelView(tc.issueKey, tc.installed, tc.task, nil, now)
			if view.State != tc.wantState {
				t.Fatalf("expected state %q, got %q", tc.wantState, view.State)
			}
			if !view.ReadOnly {
				t.Fatal("panel view must always declare ReadOnly=true")
			}
		})
	}
}

func TestPanelHandler_TenantAndUserIsolation(t *testing.T) {
	mem := store.NewMemoryStore()
	defer mem.Close()

	_ = mem.UpsertInstallation(context.Background(), &store.InstallationRecord{
		InstallationID: "inst-1",
		CloudID:        "cloud-1",
		Active:         true,
	})
	_ = mem.SaveTask(context.Background(), &store.TaskRecord{
		ID:             "task-alice",
		ContextID:      "ctx-1",
		InstallationID: "inst-1",
		CloudID:        "cloud-1",
		UserAccountID:  "alice",
		State:          a2a.TaskStateInputRequired,
		Metadata: map[string]interface{}{
			"issueKey": "CX-15",
			"panelSnapshot": map[string]interface{}{
				"issueKey":        "CX-15",
				"service":         "checkout-api",
				"expectedCommand": "APPROVE CONFIRM-SECRET",
			},
		},
	})

	h := panel.NewHandler(mem)

	// Alice sees her task in awaiting_user_input
	reqAlice := httptest.NewRequest(http.MethodGet, "/api/panel?issueKey=CX-15", nil)
	reqAlice = reqAlice.WithContext(auth.WithCaller(reqAlice.Context(), &auth.CallerIdentity{
		InstallationID: "inst-1", CloudID: "cloud-1", UserAccountID: "alice",
	}))
	recAlice := httptest.NewRecorder()
	h.ServeHTTP(recAlice, reqAlice)
	if recAlice.Code != http.StatusOK {
		t.Fatalf("expected 200 for Alice, got %d", recAlice.Code)
	}
	var viewAlice panel.PanelView
	_ = json.NewDecoder(recAlice.Body).Decode(&viewAlice)
	if viewAlice.State != panel.StateAwaitingUserInput || viewAlice.ExpectedCommand != "APPROVE CONFIRM-SECRET" {
		t.Fatalf("unexpected Alice view: %+v", viewAlice)
	}

	// Bob in the same site does NOT see Alice's task or secret command
	reqBob := httptest.NewRequest(http.MethodGet, "/api/panel?issueKey=CX-15", nil)
	reqBob = reqBob.WithContext(auth.WithCaller(reqBob.Context(), &auth.CallerIdentity{
		InstallationID: "inst-1", CloudID: "cloud-1", UserAccountID: "bob",
	}))
	recBob := httptest.NewRecorder()
	h.ServeHTTP(recBob, reqBob)
	var viewBob panel.PanelView
	_ = json.NewDecoder(recBob.Body).Decode(&viewBob)
	if viewBob.State != panel.StateReady || viewBob.ExpectedCommand != "" {
		t.Fatalf("Bob must not see Alice's task; got %+v", viewBob)
	}
}

