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
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"
	"time"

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
	approvalStore     *remediation.ApprovalStore
	executor          *remediation.SimulatedExecutor
	auditSink         AuditSink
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
		executor:          remediation.NewSimulatedExecutor(),
	}
}

// WithCorrelationEngine overrides the correlation engine used to compute the Diagnosis object.
func (r *InvestigationRunner) WithCorrelationEngine(eng *correlation.Engine) *InvestigationRunner {
	if eng != nil {
		r.correlationEngine = eng
	}
	return r
}

// WithApprovalStore enables the INPUT_REQUIRED human-approval gate for eligible proposals.
func (r *InvestigationRunner) WithApprovalStore(as *remediation.ApprovalStore) *InvestigationRunner {
	if as != nil {
		r.approvalStore = as
	}
	return r
}

// WithSimulatedExecutor overrides the simulated remediation executor.
func (r *InvestigationRunner) WithSimulatedExecutor(exec *remediation.SimulatedExecutor) *InvestigationRunner {
	if exec != nil {
		r.executor = exec
	}
	return r
}

// WithAuditSink attaches an append-only AuditSink for P3-07 timeline recording.
func (r *InvestigationRunner) WithAuditSink(sink AuditSink) *InvestigationRunner {
	if sink != nil {
		r.auditSink = sink
	}
	return r
}

func (r *InvestigationRunner) savePanelSnapshot(taskID string, mutate func(snap map[string]interface{})) {
	t, found := r.store.GetTask(taskID)
	if !found {
		return
	}
	newMeta := make(map[string]interface{}, len(t.Metadata)+1)
	for k, v := range t.Metadata {
		newMeta[k] = v
	}
	existingSnap, _ := newMeta["panelSnapshot"].(map[string]interface{})
	snap := make(map[string]interface{}, len(existingSnap)+1)
	for k, v := range existingSnap {
		snap[k] = v
	}
	mutate(snap)
	snap["updatedAt"] = time.Now().UTC().Format(time.RFC3339)
	newMeta["panelSnapshot"] = snap
	t.Metadata = newMeta
	r.store.SaveTask(t)
}

func (r *InvestigationRunner) recordAudit(ctx context.Context, taskID, contextID, eventType, actorID string, details map[string]interface{}) {
	if r.auditSink == nil {
		return
	}
	var instID, cloudID, userID string
	if caller, ok := auth.CallerFromContext(ctx); ok {
		instID = caller.InstallationID
		cloudID = caller.CloudID
		userID = caller.UserAccountID
	}
	_ = r.auditSink.AppendAudit(ctx, AuditEntry{
		ID:             a2a.NewUUID(),
		InstallationID: instID,
		CloudID:        cloudID,
		UserAccountID:  userID,
		ContextID:      contextID,
		TaskID:         taskID,
		EventType:      eventType,
		ActorID:        actorID,
		Details:        details,
	})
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
	// If resuming a task waiting in TASK_STATE_INPUT_REQUIRED, handle typed approval flow (P3-05).
	if r.approvalStore != nil {
		if existing, found := r.store.GetTask(taskID); found && existing.Status.State == a2a.TaskStateInputRequired {
			r.handleApprovalContinuation(ctx, existing, params, publish)
			return
		}
	}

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
	startedAt := time.Now().UTC()
	bundle := r.fetchInputs(ctx, taskID, contextID, params, publish)
	r.savePanelSnapshot(taskID, func(snap map[string]interface{}) {
		snap["issueKey"] = bundle.IssueKey
		snap["service"] = bundle.Service
		snap["deployment"] = bundle.Deployment
		if !bundle.DeployedAt.IsZero() {
			snap["deployedAt"] = bundle.DeployedAt.UTC().Format(time.RFC3339)
		}
		snap["startedAt"] = startedAt.Format(time.RFC3339)
		snap["accessIssues"] = bundle.AccessIssues
		snap["contextUnknowns"] = bundle.Unknowns
	})
	r.recordAudit(ctx, taskID, contextID, AuditEventAssignment, "quorum-orchestrator", map[string]interface{}{
		"issueKey":   bundle.IssueKey,
		"service":    bundle.Service,
		"deployment": bundle.Deployment,
	})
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
		if ev.Stage == StageStarted {
			r.recordAudit(ctx, taskID, contextID, AuditEventDispatch, ev.SpecialistID, map[string]interface{}{
				"role": string(ev.Role),
			})
		}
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
	for _, res := range report.OrderedResults {
		for _, f := range res.Findings {
			r.recordAudit(ctx, taskID, contextID, AuditEventFinding, res.SpecialistID, map[string]interface{}{
				"findingId": f.ID,
				"role":      string(f.Role),
				"support":   string(f.Support),
				"sourceRef": f.SourceRef,
				"locator":   f.Locator,
				"claim":     f.Claim,
			})
		}
	}

	diag := r.correlationEngine.Correlate(bundle.DeployedAt, report.OrderedResults)
	r.recordAudit(ctx, taskID, contextID, AuditEventDiagnosis, "correlation-engine", map[string]interface{}{
		"hypothesis":      diag.Hypothesis,
		"support":         string(diag.Support),
		"evidenceIds":     diag.EvidenceIDs,
		"conflictsCount":  len(diag.Conflicts),
		"missingEvidence": diag.MissingEvidence,
	})

	rbRes := report.ResultsByID["runbook-specialist"]
	var rbAssessment specialists.RunbookAssessment
	if rbRes.Assessment != nil {
		rbAssessment = *rbRes.Assessment
	}
	proposal := remediation.BuildProposal(bundle.Service, bundle.Deployment, diag, rbRes, rbAssessment)
	if telRes, ok := report.ResultsByID["telemetry-specialist"]; ok && telRes.TelemetryMetrics != nil {
		proposal.BaselineErrorRate = telRes.TelemetryMetrics.PreMedianErrorRate
		proposal.ObservedErrorRate = telRes.TelemetryMetrics.PostMedianErrorRate
		if telRes.TelemetryMetrics.PreVersion != "" {
			proposal.PreviousDeployment = telRes.TelemetryMetrics.PreVersion
		}
	}
	r.savePanelSnapshot(taskID, func(snap map[string]interface{}) {
		var allFindings []specialists.Finding
		var allUnknowns []string
		var specSummaries []map[string]interface{}
		allUnknowns = append(allUnknowns, bundle.Unknowns...)
		for _, res := range report.OrderedResults {
			specSummaries = append(specSummaries, map[string]interface{}{
				"id":            res.SpecialistID,
				"role":          string(res.Role),
				"health":        string(res.Health),
				"findingsCount": len(res.Findings),
				"unknownsCount": len(res.Unknowns),
				"error":         res.Error,
			})
			for _, f := range res.Findings {
				fCopy := f
				fCopy.Claim = escapeMarkdownTags(fCopy.Claim)
				allFindings = append(allFindings, fCopy)
			}
			allUnknowns = append(allUnknowns, res.Unknowns...)
		}
		snap["specialists"] = specSummaries
		snap["findings"] = allFindings
		snap["unknowns"] = allUnknowns
		snap["diagnosis"] = diag
		snap["proposal"] = proposal
		snap["partialFailure"] = report.Partial
	})
	r.recordAudit(ctx, taskID, contextID, AuditEventProposal, "proposal-builder", map[string]interface{}{
		"proposalStatus":      proposal.Status,
		"proposalHash":        proposal.ProposalHash,
		"action":              proposal.Action,
		"environment":         proposal.Environment,
		"advisoryAckRequired": proposal.AdvisoryAckRequired,
		"blockingReasons":     proposal.BlockingReasons,
	})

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

	// If approvalStore is configured and proposal is eligible, issue a single-use challenge
	// and pause in TASK_STATE_INPUT_REQUIRED (ADR-012 / P3-05).
	if r.approvalStore != nil && proposal.Status == remediation.StatusEligible {
		var instID, cloudID, userID string
		if caller, ok := auth.CallerFromContext(ctx); ok {
			instID = caller.InstallationID
			cloudID = caller.CloudID
			userID = caller.UserAccountID
		}
		ch, err := r.approvalStore.IssueChallenge(instID, cloudID, userID, contextID, taskID, proposal)
		if err == nil {
			if t, found := r.store.GetTask(taskID); found {
				if t.Metadata == nil {
					t.Metadata = make(map[string]interface{})
				}
				t.Metadata["proposalHash"] = proposal.ProposalHash
				r.store.SaveTask(t)
			}
			expectedCmd := remediation.FormatExpectedCommand(ch.Code, ch.RequiredAdvisoryAcks)
			r.savePanelSnapshot(taskID, func(snap map[string]interface{}) {
				snap["approvalCode"] = ch.Code
				snap["expectedCommand"] = expectedCmd
				snap["expiresAt"] = ch.ExpiresAt.UTC().Format(time.RFC3339)
				snap["boundIdentity"] = userID
			})
			gateMsg := a2a.MakeMessage(
				"ROLE_AGENT",
				fmt.Sprintf("### 🛡️ Remediation Approval Required (Simulated)\n\nTo execute the simulated `%s`, reply in this chat with:\n`%s`\n\nTo decline, reply:\n`REJECT %s`",
					proposal.Action, expectedCmd, ch.Code),
				taskID,
				contextID,
			)
			_, _ = r.store.UpdateStatus(taskID, a2a.TaskStateInputRequired, gateMsg)
			publish(a2a.StreamResponse{
				StatusUpdate: &a2a.StatusUpdateEvent{
					TaskID:    taskID,
					ContextID: contextID,
					Status: a2a.TaskStatus{
						State:   a2a.TaskStateInputRequired,
						Message: gateMsg,
					},
				},
			})
			return
		}
	}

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

func (r *InvestigationRunner) handleApprovalContinuation(
	ctx context.Context,
	task *a2a.Task,
	params a2a.InboundMessageParams,
	publish func(a2a.StreamResponse),
) {
	var instID, cloudID, userID string
	if caller, ok := auth.CallerFromContext(ctx); ok {
		instID = caller.InstallationID
		cloudID = caller.CloudID
		userID = caller.UserAccountID
	}

	var propHash string
	if task.Metadata != nil {
		propHash, _ = task.Metadata["proposalHash"].(string)
	}

	cmdText := extractApprovalCommand(params)

	ch, err := r.approvalStore.VerifyAndConsume(remediation.VerifyRequest{
		InstallationID: instID,
		CloudID:        cloudID,
		UserAccountID:  userID,
		ContextID:      task.ContextID,
		TaskID:         task.ID,
		ProposalHash:   propHash,
		CommandText:    cmdText,
	})
	if err != nil {
		log.Printf("[APPROVAL REJECT] taskId=%s contextId=%s parts=%s err=%v", task.ID, task.ContextID, summarizePartShapes(params), err)
		switch {
		case errors.Is(err, remediation.ErrInvalidCommand),
			errors.Is(err, remediation.ErrInvalidCode),
			errors.Is(err, remediation.ErrMissingAdvisoryAck),
			errors.Is(err, remediation.ErrUnauthorizedApprover):
			retryMsg := a2a.MakeMessage("ROLE_AGENT", fmt.Sprintf("Approval not accepted: %v", err), task.ID, task.ContextID)
			_, _ = r.store.UpdateStatus(task.ID, a2a.TaskStateInputRequired, retryMsg)
			publish(a2a.StreamResponse{
				StatusUpdate: &a2a.StatusUpdateEvent{
					TaskID:    task.ID,
					ContextID: task.ContextID,
					Status:    a2a.TaskStatus{State: a2a.TaskStateInputRequired, Message: retryMsg},
				},
			})
		default:
			failMsg := a2a.MakeMessage("ROLE_AGENT", fmt.Sprintf("Approval gate closed: %v", err), task.ID, task.ContextID)
			_, _ = r.store.UpdateStatus(task.ID, a2a.TaskStateFailed, failMsg)
			publish(a2a.StreamResponse{
				StatusUpdate: &a2a.StatusUpdateEvent{
					TaskID:    task.ID,
					ContextID: task.ContextID,
					Status:    a2a.TaskStatus{State: a2a.TaskStateFailed, Message: failMsg},
				},
			})
		}
		return
	}

	if ch.Decision == "ack_recorded" {
		log.Printf("[APPROVAL ACK] taskId=%s contextId=%s code=%s", task.ID, task.ContextID, ch.Code)
		ackMsg := a2a.MakeMessage("ROLE_AGENT", fmt.Sprintf("Advisory acknowledgement recorded. Send `APPROVE %s` to continue.", ch.Code), task.ID, task.ContextID)
		_, _ = r.store.UpdateStatus(task.ID, a2a.TaskStateInputRequired, ackMsg)
		publish(a2a.StreamResponse{
			StatusUpdate: &a2a.StatusUpdateEvent{
				TaskID:    task.ID,
				ContextID: task.ContextID,
				Status:    a2a.TaskStatus{State: a2a.TaskStateInputRequired, Message: ackMsg},
			},
		})
		return
	}

	if ch.Decision == "rejected" {
		log.Printf("[APPROVAL DECLINED] taskId=%s contextId=%s code=%s", task.ID, task.ContextID, ch.Code)
		r.savePanelSnapshot(task.ID, func(snap map[string]interface{}) {
			snap["failureReason"] = "Remediation proposal rejected by context owner; no action executed."
		})
		r.recordAudit(ctx, task.ID, task.ContextID, AuditEventRejection, userID, map[string]interface{}{
			"code":         ch.Code,
			"proposalHash": ch.ProposalHash,
		})
		rejMsg := a2a.MakeMessage("ROLE_AGENT", "Remediation proposal rejected by context owner. No simulated action executed.", task.ID, task.ContextID)
		_, _ = r.store.UpdateStatus(task.ID, a2a.TaskStateCanceled, rejMsg)
		publish(a2a.StreamResponse{
			StatusUpdate: &a2a.StatusUpdateEvent{
				TaskID:    task.ID,
				ContextID: task.ContextID,
				Status:    a2a.TaskStatus{State: a2a.TaskStateCanceled, Message: rejMsg},
			},
		})
		return
	}

	log.Printf("[APPROVAL ACCEPTED] taskId=%s contextId=%s code=%s action=%s", task.ID, task.ContextID, ch.Code, ch.Proposal.Action)
	r.recordAudit(ctx, task.ID, task.ContextID, AuditEventApproval, userID, map[string]interface{}{
		"approverUserAccountId": userID,
		"installationId":        instID,
		"cloudId":               cloudID,
		"code":                  ch.Code,
		"proposalHash":          ch.ProposalHash,
	})

	// Approved: execute simulated remediation and emit final outcome (P3-06)
	exec := r.executor
	if exec == nil {
		exec = remediation.NewSimulatedExecutor()
	}
	r.recordAudit(ctx, task.ID, task.ContextID, AuditEventAction, "simulated-executor", map[string]interface{}{
		"environment":  "simulated",
		"action":       ch.Proposal.Action,
		"service":      ch.Proposal.Service,
		"proposalHash": ch.ProposalHash,
	})
	outcome, execErr := exec.Execute(ch.Proposal, ch)
	if execErr != nil {
		failMsg := a2a.MakeMessage("ROLE_AGENT", fmt.Sprintf("Simulated execution blocked: %v", execErr), task.ID, task.ContextID)
		_, _ = r.store.UpdateStatus(task.ID, a2a.TaskStateFailed, failMsg)
		publish(a2a.StreamResponse{
			StatusUpdate: &a2a.StatusUpdateEvent{
				TaskID:    task.ID,
				ContextID: task.ContextID,
				Status:    a2a.TaskStatus{State: a2a.TaskStateFailed, Message: failMsg},
			},
		})
		return
	}

	outcomeText := remediation.FormatOutcomeMarkdown(outcome)
	r.savePanelSnapshot(task.ID, func(snap map[string]interface{}) {
		snap["outcome"] = outcome
	})
	r.recordAudit(ctx, task.ID, task.ContextID, AuditEventOutcome, "simulated-executor", map[string]interface{}{
		"environment":  outcome.Environment,
		"service":      outcome.Service,
		"before":       outcome.Before.ActiveDeployment,
		"after":        outcome.After.ActiveDeployment,
		"summary":      outcome.Summary,
		"proposalHash": outcome.ProposalHash,
	})
	publish(a2a.StreamResponse{
		ArtifactUpdate: &a2a.ArtifactUpdateEvent{
			TaskID:    task.ID,
			ContextID: task.ContextID,
			LastChunk: true,
			Artifact: &a2a.Artifact{
				ArtifactID:  "remediation-outcome-" + task.ID,
				Name:        "Quorum Simulated Remediation Outcome",
				Description: fmt.Sprintf("Simulated %s outcome for %s", outcome.Action, outcome.Service),
				Parts: []a2a.Part{
					{Text: outcomeText, MediaType: "text/markdown"},
					{MediaType: "application/json", Data: map[string]interface{}{"executionOutcome": outcome}},
				},
			},
		},
	})

	doneMsg := a2a.MakeMessage("ROLE_AGENT", outcomeText, task.ID, task.ContextID)
	_, _ = r.store.UpdateStatus(task.ID, a2a.TaskStateCompleted, doneMsg)
	publish(a2a.StreamResponse{
		StatusUpdate: &a2a.StatusUpdateEvent{
			TaskID:    task.ID,
			ContextID: task.ContextID,
			Status:    a2a.TaskStatus{State: a2a.TaskStateCompleted, Message: doneMsg},
		},
	})
}

func extractApprovalCommand(params a2a.InboundMessageParams) string {
	var firstNonEmpty string
	for _, p := range params.Message.Parts {
		txt := strings.TrimSpace(p.Text)
		if txt == "" {
			continue
		}
		if firstNonEmpty == "" {
			firstNonEmpty = txt
		}
		if _, err := remediation.ParseCommand(txt); err == nil {
			return txt
		}
	}
	return firstNonEmpty
}

func summarizePartShapes(params a2a.InboundMessageParams) string {
	shapes := make([]string, 0, len(params.Message.Parts))
	for i, p := range params.Message.Parts {
		fields := strings.Fields(p.Text)
		first := ""
		if len(fields) > 0 {
			first = fields[0]
			if len(first) > 16 {
				first = first[:16]
			}
		}
		shapes = append(shapes, fmt.Sprintf("%d(len=%d,toks=%d,first=%q)", i, len(p.Text), len(fields), first))
	}
	return fmt.Sprintf("[%s]", strings.Join(shapes, ","))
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
	// 1. Check explicit key fields in parts, message metadata, and top-level metadata
	for _, p := range params.Message.Parts {
		if k := findKeyInMap(p.Data); k != "" {
			return k
		}
		if k := findKeyInMap(p.Metadata); k != "" {
			return k
		}
		if m := reJiraIssueKey.FindStringSubmatch(p.Text); len(m) == 2 {
			return m[1]
		}
	}
	if k := findKeyInMap(params.Message.Metadata); k != "" {
		return k
	}
	if k := findKeyInMap(params.Metadata); k != "" {
		return k
	}

	// 2. Fallback: scan any nested string values (e.g. Jira browse URLs inside Agent session metadata)
	if k := scanNestedIssueKey(params.Metadata); k != "" {
		return k
	}
	if k := scanNestedIssueKey(params.Message.Metadata); k != "" {
		return k
	}
	for _, p := range params.Message.Parts {
		if k := scanNestedIssueKey(p.Data); k != "" {
			return k
		}
		if k := scanNestedIssueKey(p.Metadata); k != "" {
			return k
		}
	}
	return ""
}

func findKeyInMap(m map[string]interface{}) string {
	if m == nil {
		return ""
	}
	for _, field := range []string{"issueKey", "workItemKey", "key", "issueId", "workItemId", "entityId"} {
		if v, ok := m[field].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func scanNestedIssueKey(v interface{}) string {
	switch val := v.(type) {
	case string:
		if m := reJiraIssueKey.FindStringSubmatch(val); len(m) == 2 {
			return m[1]
		}
	case map[string]interface{}:
		if k := findKeyInMap(val); k != "" {
			return k
		}
		for _, child := range val {
			if k := scanNestedIssueKey(child); k != "" {
				return k
			}
		}
	case []interface{}:
		for _, child := range val {
			if k := scanNestedIssueKey(child); k != "" {
				return k
			}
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

// escapeMarkdownTags converts angle-bracket redaction tokens (e.g. <UUID>, <IP>) into
// bracketed tokens ([UUID], [IP]) so Markdown renderers like Rovo Chat do not strip
// them as raw HTML tags.
func escapeMarkdownTags(s string) string {
	replacer := strings.NewReplacer(
		"<UUID>", "[UUID]",
		"<IP>", "[IP]",
		"<HEX>", "[HEX]",
		"<NUM>", "[NUM]",
	)
	return replacer.Replace(s)
}

func nonEmptyOr(val, fallback string) string {
	if strings.TrimSpace(val) == "" {
		return fallback
	}
	return val
}
