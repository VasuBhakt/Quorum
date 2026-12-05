// Package panel implements Quorum's read-only, tenant- and user-scoped Jira Issue Panel
// API and deterministic UI state classifier (P4-01, P4-02, docs/05 Sections 3 & 5).
//
// Security invariants:
//   - Authenticated solely via FIT + Jira /myself (auth.CallerFromContext).
//   - Returns only tasks and audit records matching caller InstallationID, CloudID, and UserAccountID.
//   - Strictly read-only: exposes no approve/reject mutation endpoint or buttons in v1.
package panel

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"quorum/agent/internal/a2a"
	"quorum/agent/internal/auth"
	"quorum/agent/internal/store"
)

// PanelState enumerates all canonical UI states required by docs/05 Section 5.
type PanelState string

const (
	StateNotConfigured     PanelState = "not_configured"
	StateEmpty             PanelState = "empty"
	StateReady             PanelState = "ready"
	StateRunning           PanelState = "running"
	StatePartial           PanelState = "partial"
	StateConflict          PanelState = "conflict"
	StateProposalBlocked   PanelState = "proposal_blocked"
	StateAwaitingUserInput PanelState = "awaiting_user_input"
	StateDone              PanelState = "done"
	StateFailed            PanelState = "failed"
)

// PanelView is the complete structured JSON payload rendered by the Jira Issue Panel.
type PanelView struct {
	State           PanelState               `json:"state"`
	IssueKey        string                   `json:"issueKey,omitempty"`
	TaskID          string                   `json:"taskId,omitempty"`
	ContextID       string                   `json:"contextId,omitempty"`
	TaskState       string                   `json:"taskState,omitempty"`
	Service         string                   `json:"service,omitempty"`
	Deployment      string                   `json:"deployment,omitempty"`
	LatestEvent     string                   `json:"latestEvent,omitempty"`
	ElapsedSeconds  int64                    `json:"elapsedSeconds,omitempty"`
	PartialFailure  bool                     `json:"partialFailure,omitempty"`
	Specialists     []map[string]interface{} `json:"specialists,omitempty"`
	Findings        []map[string]interface{} `json:"findings,omitempty"`
	Unknowns        []string                 `json:"unknowns,omitempty"`
	AccessIssues    []map[string]interface{} `json:"accessIssues,omitempty"`
	Diagnosis       map[string]interface{}   `json:"diagnosis,omitempty"`
	Proposal        map[string]interface{}   `json:"proposal,omitempty"`
	ApprovalCode    string                   `json:"approvalCode,omitempty"`
	ExpectedCommand string                   `json:"expectedCommand,omitempty"`
	ExpiresAt       string                   `json:"expiresAt,omitempty"`
	BoundIdentity   string                   `json:"boundIdentity,omitempty"`
	Outcome         map[string]interface{}   `json:"outcome,omitempty"`
	Audit           []*store.AuditRecord     `json:"audit,omitempty"`
	FailureReason   string                   `json:"failureReason,omitempty"`
	PrivacyNotice   string                   `json:"privacyNotice"`
	ReadOnly        bool                     `json:"readOnly"`
}

const defaultPrivacyNotice = "Quorum retrieves Jira data using only your permissions (x-forge-oauth-user). Investigation state is scoped to your account and site, and all remediation actions are simulated."

// BuildPanelView deterministically projects task, audit log, and installation status into
// one of the canonical PanelState views from docs/05 Section 5.
func BuildPanelView(issueKey string, installed bool, task *store.TaskRecord, audits []*store.AuditRecord, now time.Time) PanelView {
	view := PanelView{
		IssueKey:      issueKey,
		PrivacyNotice: defaultPrivacyNotice,
		ReadOnly:      true,
		Audit:         audits,
	}

	if !installed {
		view.State = StateNotConfigured
		return view
	}
	if strings.TrimSpace(issueKey) == "" && task == nil {
		view.State = StateEmpty
		return view
	}
	if task == nil {
		view.State = StateReady
		return view
	}

	view.TaskID = task.ID
	view.ContextID = task.ContextID
	view.TaskState = task.StatusMessageText()
	if view.TaskState == "" {
		view.TaskState = task.State
	}
	view.LatestEvent = task.StatusMessageText()

	if now.IsZero() {
		now = time.Now().UTC()
	}
	if !task.CreatedAt.IsZero() && now.After(task.CreatedAt) {
		view.ElapsedSeconds = int64(now.Sub(task.CreatedAt).Seconds())
	}

	// Unpack persisted panelSnapshot from task metadata cleanly via JSON normalization
	if task.Metadata != nil {
		if rawSnap, ok := task.Metadata["panelSnapshot"]; ok && rawSnap != nil {
			populateFromSnapshot(&view, rawSnap)
		}
	}

	view.State = ClassifyState(task, view)
	return view
}

// ClassifyState maps a TaskRecord and hydrated PanelView to the canonical PanelState.
func ClassifyState(task *store.TaskRecord, view PanelView) PanelState {
	if task == nil {
		return StateReady
	}
	switch task.State {
	case a2a.TaskStateSubmitted, a2a.TaskStateWorking:
		if view.PartialFailure {
			return StatePartial
		}
		return StateRunning

	case a2a.TaskStateInputRequired:
		return StateAwaitingUserInput

	case a2a.TaskStateFailed, a2a.TaskStateCanceled, a2a.TaskStateRejected:
		if view.FailureReason == "" {
			view.FailureReason = task.StatusMessageText()
		}
		return StateFailed

	case a2a.TaskStateCompleted:
		if view.Outcome != nil {
			return StateDone
		}
		if hasDiagnosisConflicts(view.Diagnosis) {
			return StateConflict
		}
		if view.PartialFailure {
			return StatePartial
		}
		if view.Proposal != nil {
			if st, _ := view.Proposal["proposalStatus"].(string); st == "blocked" {
				return StateProposalBlocked
			}
		}
		return StateDone

	default:
		return StateReady
	}
}

func hasDiagnosisConflicts(diag map[string]interface{}) bool {
	if diag == nil {
		return false
	}
	raw, ok := diag["conflicts"]
	if !ok || raw == nil {
		return false
	}
	if list, ok := raw.([]interface{}); ok {
		return len(list) > 0
	}
	return false
}

func populateFromSnapshot(view *PanelView, rawSnap interface{}) {
	b, err := json.Marshal(rawSnap)
	if err != nil {
		return
	}
	var snap struct {
		IssueKey        string                   `json:"issueKey"`
		Service         string                   `json:"service"`
		Deployment      string                   `json:"deployment"`
		PartialFailure  bool                     `json:"partialFailure"`
		Specialists     []map[string]interface{} `json:"specialists"`
		Findings        []map[string]interface{} `json:"findings"`
		Unknowns        []string                 `json:"unknowns"`
		AccessIssues    []map[string]interface{} `json:"accessIssues"`
		Diagnosis       map[string]interface{}   `json:"diagnosis"`
		Proposal        map[string]interface{}   `json:"proposal"`
		ApprovalCode    string                   `json:"approvalCode"`
		ExpectedCommand string                   `json:"expectedCommand"`
		ExpiresAt       string                   `json:"expiresAt"`
		BoundIdentity   string                   `json:"boundIdentity"`
		Outcome         map[string]interface{}   `json:"outcome"`
		FailureReason   string                   `json:"failureReason"`
	}
	if err := json.Unmarshal(b, &snap); err != nil {
		return
	}
	if snap.IssueKey != "" {
		view.IssueKey = snap.IssueKey
	}
	view.Service = snap.Service
	view.Deployment = snap.Deployment
	view.PartialFailure = snap.PartialFailure
	view.Specialists = snap.Specialists
	view.Findings = snap.Findings
	view.Unknowns = snap.Unknowns
	view.AccessIssues = snap.AccessIssues
	view.Diagnosis = snap.Diagnosis
	view.Proposal = snap.Proposal
	view.ApprovalCode = snap.ApprovalCode
	view.ExpectedCommand = snap.ExpectedCommand
	view.ExpiresAt = snap.ExpiresAt
	view.BoundIdentity = snap.BoundIdentity
	view.Outcome = snap.Outcome
	view.FailureReason = snap.FailureReason
}

// Handler serves read-only GET /api/panel requests scoped strictly to the authenticated caller.
type Handler struct {
	store store.Store
}

// NewHandler creates a new panel API Handler backed by s.
func NewHandler(s store.Store) *Handler {
	return &Handler{store: s}
}

// ServeHTTP handles GET /api/panel?issueKey=<KEY>.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	caller, ok := auth.CallerFromContext(r.Context())
	if !ok {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}

	issueKey := strings.TrimSpace(r.URL.Query().Get("issueKey"))

	installed := true
	if caller.InstallationID != "" {
		inst, err := h.store.GetInstallation(r.Context(), caller.InstallationID)
		if err != nil || inst == nil || !inst.Active {
			installed = false
		}
	}

	var matchedTask *store.TaskRecord
	var audits []*store.AuditRecord
	var sampleRec *store.SampleRecord

	if installed {
		scope := store.Scope{
			InstallationID: caller.InstallationID,
			CloudID:        caller.CloudID,
			UserAccountID:  caller.UserAccountID,
		}
		if sr, err := h.store.GetSampleScoped(r.Context(), scope); err == nil {
			sampleRec = sr
		}
		tasks, err := h.store.ListTasksScoped(r.Context(), scope)
		if err == nil {
			matchedTask = selectLatestTaskForIssue(tasks, issueKey)
			if matchedTask != nil && sampleRec != nil && !sampleRec.ResetAt.IsZero() {
				sampleTarget := strings.EqualFold(sampleRec.IssueKey, issueKey) ||
					(issueKey == "" && strings.EqualFold(sampleRec.IssueKey, matchedTaskIssueKey(matchedTask)))
				if sampleTarget && !matchedTask.UpdatedAt.After(sampleRec.ResetAt) {
					matchedTask = nil
				}
			}
			if matchedTask != nil {
				audits, _ = h.store.GetAuditLogScoped(r.Context(), scope, matchedTask.ID)
			}
		}
	}

	view := BuildPanelView(issueKey, installed, matchedTask, audits, time.Now().UTC())
	if view.State == StateReady && sampleRec != nil && strings.EqualFold(sampleRec.IssueKey, issueKey) {
		view.Service = sampleRec.Service
		view.Deployment = sampleRec.ActiveDeployment
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(view)
}

func matchedTaskIssueKey(t *store.TaskRecord) string {
	if t == nil || t.Metadata == nil {
		return ""
	}
	if k, _ := t.Metadata["issueKey"].(string); k != "" {
		return k
	}
	if snap, ok := t.Metadata["panelSnapshot"].(map[string]interface{}); ok {
		k, _ := snap["issueKey"].(string)
		return k
	}
	return ""
}

func selectLatestTaskForIssue(tasks []*store.TaskRecord, issueKey string) *store.TaskRecord {
	for _, t := range tasks {
		if issueKey == "" {
			return t
		}
		if t.Metadata != nil {
			if k, _ := t.Metadata["issueKey"].(string); strings.EqualFold(k, issueKey) {
				return t
			}
			if snap, ok := t.Metadata["panelSnapshot"].(map[string]interface{}); ok {
				if k, _ := snap["issueKey"].(string); strings.EqualFold(k, issueKey) {
					return t
				}
			}
		}
	}
	return nil
}

