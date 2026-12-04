// Package orchestrator implements task lifecycle coordination, deterministic state
// transitions, specialist supervision, and fault-isolated parallel dispatch for Quorum.
//
// This file (stream_runner.go) connects the A2A SSE transport (a2a.Handler) to Quorum's
// InputProvider (JiraAdapter / FixtureAdapter) and supervised deterministic specialists,
// streaming each specialist's start, partial findings, completion events, and typed
// access issues (e.g. Jira 403 permission_denied) live over SSE.
package orchestrator

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"quorum/agent/internal/a2a"
	"quorum/agent/internal/auth"
	"quorum/agent/internal/correlation"
	"quorum/agent/internal/inputs"
	"quorum/agent/internal/remediation"
	"quorum/agent/internal/specialists"
)

var reJiraIssueKey = regexp.MustCompile(`\b([A-Z][A-Z0-9_]*-\d+)\b`)

// InvestigationRunner executes a supervised specialist investigation for an A2A task
// and emits live progress updates, correlated diagnosis, and artifacts over the SSE stream.
type InvestigationRunner struct {
	store             a2a.TaskStore
	supervisor        *Supervisor
	specialists       []specialists.Specialist
	jiraProvider      inputs.InputProvider
	fallbackProvider  inputs.InputProvider
	correlationEngine *correlation.Engine
}

// NewInvestigationRunner constructs an InvestigationRunner wired to the given store,
// supervisor, deterministic specialists, and input providers.
func NewInvestigationRunner(
	store a2a.TaskStore,
	supervisor *Supervisor,
	specs []specialists.Specialist,
	jiraProvider inputs.InputProvider,
	fallbackProvider inputs.InputProvider,
) *InvestigationRunner {
	return &InvestigationRunner{
		store:             store,
		supervisor:        supervisor,
		specialists:       specs,
		jiraProvider:      jiraProvider,
		fallbackProvider:  fallbackProvider,
		correlationEngine: correlation.NewEngine(correlation.DefaultConfig()),
	}
}

// WithCorrelationEngine overrides the correlation engine used to compute the Diagnosis object.
func (r *InvestigationRunner) WithCorrelationEngine(eng *correlation.Engine) *InvestigationRunner {
	if eng != nil {
		r.correlationEngine = eng
	}
	return r
}

// Run implements a2a.StreamRunner, driving the task from TASK_STATE_WORKING through
// per-specialist progress events (started, partial, completed), emitting the
// specialist summary artifact, and concluding in TASK_STATE_COMPLETED.
func (r *InvestigationRunner) Run(
	ctx context.Context,
	taskID, contextID string,
	params a2a.InboundMessageParams,
	publish func(a2a.StreamResponse),
) {
	workingMsg := a2a.MakeMessage(
		"ROLE_AGENT",
		"Quorum investigation started: resolving incident context and dispatching specialists...",
		taskID,
		contextID,
	)
	_, _ = r.store.UpdateStatus(taskID, a2a.TaskStateWorking, workingMsg)
	publish(a2a.StreamResponse{
		StatusUpdate: &a2a.StatusUpdateEvent{
			TaskID:    taskID,
			ContextID: contextID,
			Status: a2a.TaskStatus{
				State:   a2a.TaskStateWorking,
				Message: workingMsg,
			},
		},
	})

	// Resolve incident inputs via JiraAdapter (user-scoped OAuth) or fallback provider.
	bundle := r.fetchInputs(ctx, taskID, contextID, params, publish)
	specInput := bundle.ToSpecialistInput(taskID, contextID)

	// Surface typed input retrieval / permission failures immediately over SSE (Rule 9).
	if len(bundle.AccessIssues) > 0 {
		var lines []string
		for _, iss := range bundle.AccessIssues {
			lines = append(lines, fmt.Sprintf("[%s] %s (%s): %s", iss.Type, iss.Source, iss.Locator, iss.Message))
		}
		accessMsg := a2a.MakeMessage(
			"ROLE_AGENT",
			fmt.Sprintf("Typed input access findings (%d): %s", len(bundle.AccessIssues), strings.Join(lines, "; ")),
			taskID,
			contextID,
		)
		accessMsg.Metadata = map[string]interface{}{
			"accessIssuesCount": len(bundle.AccessIssues),
		}
		_, _ = r.store.UpdateStatus(taskID, a2a.TaskStateWorking, accessMsg)
		publish(a2a.StreamResponse{
			StatusUpdate: &a2a.StatusUpdateEvent{
				TaskID:    taskID,
				ContextID: contextID,
				Status: a2a.TaskStatus{
					State:   a2a.TaskStateWorking,
					Message: accessMsg,
				},
			},
		})
	}

	// Serialize progress SSE emission across concurrent specialist goroutines.
	var mu sync.Mutex
	emitProgress := func(ev ProgressEvent) {
		mu.Lock()
		defer mu.Unlock()

		text := formatProgressMessage(ev)
		msg := a2a.MakeMessage("ROLE_AGENT", text, taskID, contextID)
		msg.Metadata = map[string]interface{}{
			"specialistId": ev.SpecialistID,
			"role":         string(ev.Role),
			"stage":        string(ev.Stage),
		}
		if ev.Result != nil {
			msg.Metadata["health"] = string(ev.Result.Health)
			msg.Metadata["findingsCount"] = len(ev.Result.Findings)
			msg.Metadata["unknownsCount"] = len(ev.Result.Unknowns)
		}

		_, _ = r.store.UpdateStatus(taskID, a2a.TaskStateWorking, msg)
		publish(a2a.StreamResponse{
			StatusUpdate: &a2a.StatusUpdateEvent{
				TaskID:    taskID,
				ContextID: contextID,
				Status: a2a.TaskStatus{
					State:   a2a.TaskStateWorking,
					Message: msg,
				},
			},
		})
	}

	report := r.supervisor.RunWithProgress(ctx, specInput, r.specialists, emitProgress)
	diag := r.correlationEngine.Correlate(bundle.DeployedAt, report.OrderedResults)

	rbRes := report.ResultsByID["runbook-specialist"]
	var rbAssessment specialists.RunbookAssessment
	if rbRes.Assessment != nil {
		rbAssessment = *rbRes.Assessment
	}
	proposal := remediation.BuildProposal(bundle.Service, bundle.Deployment, diag, rbRes, rbAssessment)

	// Emit diagnostic consensus, remediation proposal status & specialist summary artifact
	summaryText := formatSupervisorSummary(bundle, report, diag, proposal)
	publish(a2a.StreamResponse{
		ArtifactUpdate: &a2a.ArtifactUpdateEvent{
			TaskID:    taskID,
			ContextID: contextID,
			LastChunk: true,
			Artifact: &a2a.Artifact{
				ArtifactID:  "evidence-brief-" + taskID,
				Name:        "Quorum Specialist Findings Brief",
				Description: fmt.Sprintf("Deterministic specialist findings, diagnosis (%s), and proposal (%s) for %s", diag.Support, proposal.Status, nonEmptyOr(bundle.IssueKey, "incident")),
				Parts: []a2a.Part{
					{
						Text:      summaryText,
						MediaType: "text/markdown",
					},
					{
						MediaType: "application/json",
						Data: map[string]interface{}{
							"diagnosis": diag,
							"proposal":  proposal,
						},
					},
				},
			},
		},
	})

	completedMsg := a2a.MakeMessage(
		"ROLE_AGENT",
		fmt.Sprintf("Quorum specialist investigation complete (%d specialists evaluated).", len(report.OrderedResults)),
		taskID,
		contextID,
	)
	_, _ = r.store.UpdateStatus(taskID, a2a.TaskStateCompleted, completedMsg)
	publish(a2a.StreamResponse{
		StatusUpdate: &a2a.StatusUpdateEvent{
			TaskID:    taskID,
			ContextID: contextID,
			Status: a2a.TaskStatus{
				State:   a2a.TaskStateCompleted,
				Message: completedMsg,
			},
		},
	})
}

func (r *InvestigationRunner) fetchInputs(
	ctx context.Context,
	taskID, contextID string,
	params a2a.InboundMessageParams,
	publish func(a2a.StreamResponse),
) *inputs.InputBundle {
	issueKey := r.resolveAndPersistIssueKey(taskID, contextID, params)
	caller, hasCaller := auth.CallerFromContext(ctx)
	oauthToken := auth.UserOAuthTokenFromContext(ctx)

	var bundle *inputs.InputBundle
	var fetchErr error

	if r.jiraProvider != nil && issueKey != "" && hasCaller && caller.ApiBaseUrl != "" && oauthToken != "" {
		bundle, fetchErr = r.jiraProvider.Fetch(ctx, inputs.IssueRequest{
			IssueKey:       issueKey,
			ApiBaseUrl:     caller.ApiBaseUrl,
			UserOAuthToken: oauthToken,
		})
	} else if r.fallbackProvider != nil {
		bundle, fetchErr = r.fallbackProvider.Fetch(ctx, inputs.IssueRequest{
			IssueKey: issueKey,
		})
	}

	if fetchErr != nil {
		warnMsg := a2a.MakeMessage("ROLE_AGENT", fmt.Sprintf("Input retrieval warning: %v", fetchErr), taskID, contextID)
		_, _ = r.store.UpdateStatus(taskID, a2a.TaskStateWorking, warnMsg)
		publish(a2a.StreamResponse{
			StatusUpdate: &a2a.StatusUpdateEvent{
				TaskID:    taskID,
				ContextID: contextID,
				Status: a2a.TaskStatus{
					State:   a2a.TaskStateWorking,
					Message: warnMsg,
				},
			},
		})
	}

	if bundle == nil {
		bundle = &inputs.InputBundle{
			IssueKey:    issueKey,
			Attachments: make(map[string][]byte),
			Unknowns:    []string{"no Jira or fixture inputs available for this request"},
		}
	}
	return bundle
}

// resolveAndPersistIssueKey extracts the Jira issue key from the inbound message or recalls
// the previously bound issueKey from earlier tasks in the same conversation context.
func (r *InvestigationRunner) resolveAndPersistIssueKey(taskID, contextID string, params a2a.InboundMessageParams) string {
	issueKey := extractIssueKey(params)
	if issueKey == "" && contextID != "" {
		for _, t := range r.store.GetTasksForContext(contextID) {
			if t.Metadata != nil {
				if k, ok := t.Metadata["issueKey"].(string); ok && strings.TrimSpace(k) != "" {
					issueKey = strings.TrimSpace(k)
					break
				}
			}
		}
	}
	if issueKey != "" {
		if t, found := r.store.GetTask(taskID); found {
			if t.Metadata == nil {
				t.Metadata = make(map[string]interface{})
			}
			if existing, _ := t.Metadata["issueKey"].(string); existing != issueKey {
				t.Metadata["issueKey"] = issueKey
				r.store.SaveTask(t)
			}
		}
	}
	return issueKey
}

func extractIssueKey(params a2a.InboundMessageParams) string {
	for _, p := range params.Message.Parts {
		if p.Data != nil {
			if k, ok := p.Data["issueKey"].(string); ok && strings.TrimSpace(k) != "" {
				return strings.TrimSpace(k)
			}
			if k, ok := p.Data["key"].(string); ok && strings.TrimSpace(k) != "" {
				return strings.TrimSpace(k)
			}
		}
		if m := reJiraIssueKey.FindStringSubmatch(p.Text); len(m) == 2 {
			return m[1]
		}
	}
	if params.Metadata != nil {
		if k, ok := params.Metadata["issueKey"].(string); ok && strings.TrimSpace(k) != "" {
			return strings.TrimSpace(k)
		}
	}
	return ""
}

func formatProgressMessage(ev ProgressEvent) string {
	switch ev.Stage {
	case StageStarted:
		return fmt.Sprintf("[%s] Specialist %s (%s) started", ev.Stage, ev.SpecialistID, ev.Role)
	case StagePartial:
		if ev.Result == nil {
			return fmt.Sprintf("[%s] Specialist %s (%s) partial update", ev.Stage, ev.SpecialistID, ev.Role)
		}
		if len(ev.Result.Findings) > 0 {
			return fmt.Sprintf("[%s] Specialist %s (%s): %s", ev.Stage, ev.SpecialistID, ev.Role, ev.Result.Findings[0].Claim)
		}
		return fmt.Sprintf("[%s] Specialist %s (%s): %d unknowns noted", ev.Stage, ev.SpecialistID, ev.Role, len(ev.Result.Unknowns))
	case StageCompleted:
		if ev.Result == nil {
			return fmt.Sprintf("[%s] Specialist %s (%s) completed", ev.Stage, ev.SpecialistID, ev.Role)
		}
		return fmt.Sprintf("[%s] Specialist %s (%s) finished (%s: %d findings, %d unknowns)",
			ev.Stage, ev.SpecialistID, ev.Role, ev.Result.Health, len(ev.Result.Findings), len(ev.Result.Unknowns))
	default:
		return fmt.Sprintf("Specialist %s (%s): %s", ev.SpecialistID, ev.Role, ev.Stage)
	}
}

func formatSupervisorSummary(bundle *inputs.InputBundle, report SupervisorReport, diag correlation.Diagnosis, proposal remediation.Proposal) string {
	var b strings.Builder
	b.WriteString("## Quorum Diagnostic Brief\n\n")
	if bundle.IssueKey != "" {
		b.WriteString(fmt.Sprintf("- **Issue:** `%s`\n", bundle.IssueKey))
	}
	if bundle.Service != "" {
		b.WriteString(fmt.Sprintf("- **Service:** `%s`\n", bundle.Service))
	}
	if bundle.Deployment != "" {
		b.WriteString(fmt.Sprintf("- **Deployment:** `%s`\n", bundle.Deployment))
	}
	b.WriteString(fmt.Sprintf("- **Hypothesis:** `%s`\n", diag.Hypothesis))
	b.WriteString(fmt.Sprintf("- **Diagnosis Support:** `%s` — %s\n", diag.Support, diag.Summary))
	if len(diag.EvidenceIDs) > 0 {
		b.WriteString(fmt.Sprintf("- **Evidence IDs:** `%s`\n", strings.Join(diag.EvidenceIDs, "`, `")))
	}
	if len(diag.Conflicts) > 0 {
		for _, c := range diag.Conflicts {
			b.WriteString(fmt.Sprintf("- **Conflict (`%s`):** %s\n", c.Code, c.Description))
		}
	}
	if len(diag.MissingEvidence) > 0 {
		b.WriteString(fmt.Sprintf("- **Missing Evidence:** %s\n", strings.Join(diag.MissingEvidence, "; ")))
	}

	b.WriteString(fmt.Sprintf("\n### Remediation Proposal (`%s`)\n", proposal.Status))
	if proposal.Status == remediation.StatusEligible {
		b.WriteString(fmt.Sprintf("- **Action:** `%s` (`%s`)\n", proposal.Action, proposal.Environment))
		b.WriteString(fmt.Sprintf("- **Proposal Hash:** `%s`\n", proposal.ProposalHash))
		b.WriteString(fmt.Sprintf("- **Expected Effect:** %s\n", proposal.ExpectedEffect))
		if len(proposal.AdvisoryAckRequired) > 0 {
			b.WriteString(fmt.Sprintf("- **Advisory Acknowledgement Required:** `%s`\n", strings.Join(proposal.AdvisoryAckRequired, "`, `")))
		}
	} else if len(proposal.BlockingReasons) > 0 {
		b.WriteString(fmt.Sprintf("- **Blocked Reasons:** %s\n", strings.Join(proposal.BlockingReasons, "; ")))
	}

	if len(bundle.AccessIssues) > 0 || len(bundle.Unknowns) > 0 {
		b.WriteString("\n### Input Retrieval & Context Findings\n")
		for _, iss := range bundle.AccessIssues {
			b.WriteString(fmt.Sprintf("\n- **%s** (`%s` @ `%s`): %s", iss.Type, iss.Source, iss.Locator, iss.Message))
		}
		for _, u := range bundle.Unknowns {
			b.WriteString(fmt.Sprintf("\n- **Context unknown:** %s", u))
		}
		b.WriteString("\n")
	}

	b.WriteString("\n| Specialist | Role | Health | Findings | Unknowns |\n|---|---|---|---|---|\n")
	for _, r := range report.OrderedResults {
		b.WriteString(fmt.Sprintf("| `%s` | `%s` | `%s` | %d | %d |\n",
			r.SpecialistID, r.Role, r.Health, len(r.Findings), len(r.Unknowns)))
	}
	for _, r := range report.OrderedResults {
		for _, f := range r.Findings {
			b.WriteString(fmt.Sprintf("\n- **%s** (`%s`, `%s` [%s]): %s",
				f.SpecialistID, f.Support, f.SourceRef, f.Locator, escapeMarkdownTags(f.Claim)))
		}
		for _, u := range r.Unknowns {
			b.WriteString(fmt.Sprintf("\n- **%s unknown:** %s", r.SpecialistID, escapeMarkdownTags(u)))
		}
	}
	return b.String()
}

// escapeMarkdownTags wraps angle-bracket redaction tokens (e.g. <UUID>, <IP>) in backticks
// so Markdown renderers like Rovo Chat do not strip them as HTML tags.
func escapeMarkdownTags(s string) string {
	replacer := strings.NewReplacer(
		"<UUID>", "`<UUID>`",
		"<IP>", "`<IP>`",
		"<HEX>", "`<HEX>`",
		"<NUM>", "`<NUM>`",
	)
	return replacer.Replace(s)
}

func nonEmptyOr(val, fallback string) string {
	if strings.TrimSpace(val) == "" {
		return fallback
	}
	return val
}
