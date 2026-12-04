// Package remediation implements Quorum's deterministic remediation proposal
// builder, safety eligibility gate, single-use approval verification, and simulated
// executor (P3-04..P3-06, AGENTS.md Rule 12).
//
// This file (executor.go) implements SimulatedExecutor, which modifies ONLY an
// in-memory sample service state and has zero network clients or shell execution.
package remediation

import (
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

var (
	// ErrExecutionNotApproved is returned if Execute is called without a valid, consumed approval.
	ErrExecutionNotApproved = errors.New("cannot execute simulated remediation without verified approval")
)

// ServiceState represents the in-memory sample environment state of a target service.
type ServiceState struct {
	Service            string    `json:"service"`
	ActiveDeployment   string    `json:"activeDeployment"`
	PreviousDeployment string    `json:"previousDeployment"`
	Status             string    `json:"status"`
	SimulatedErrorRate float64   `json:"simulatedErrorRate"`
	UpdatedAt          time.Time `json:"updatedAt"`
}

// ExecutionOutcome records the before/after simulated state transition and verification results.
type ExecutionOutcome struct {
	Environment         string       `json:"environment"`
	Action              string       `json:"action"`
	Service             string       `json:"service"`
	ProposalHash        string       `json:"proposalHash"`
	ApprovedBy          string       `json:"approvedBy"`
	ApprovalCode        string       `json:"approvalCode"`
	Before              ServiceState `json:"before"`
	After               ServiceState `json:"after"`
	VerificationResults []string     `json:"verificationResults"`
	Summary             string       `json:"summary"`
	ExecutedAt          time.Time    `json:"executedAt"`
}

// SimulatedExecutor applies approved remediation actions to an in-memory sample environment.
type SimulatedExecutor struct {
	mu     sync.Mutex
	states map[string]ServiceState
}

// NewSimulatedExecutor creates a SimulatedExecutor with empty/on-demand sample state.
func NewSimulatedExecutor() *SimulatedExecutor {
	return &SimulatedExecutor{
		states: make(map[string]ServiceState),
	}
}

// SeedState sets an explicit initial sample state for a service (used in demos and tests).
func (e *SimulatedExecutor) SeedState(st ServiceState) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.states[st.Service] = st
}

// GetState returns the current sample environment state for service, if present.
func (e *SimulatedExecutor) GetState(service string) (ServiceState, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	st, ok := e.states[service]
	return st, ok
}

// Execute runs the approved simulated remediation against sample state and returns ExecutionOutcome.
// Refuses to run unless proposal is eligible and ch is consumed+approved with matching ProposalHash.
func (e *SimulatedExecutor) Execute(proposal Proposal, ch *Challenge) (ExecutionOutcome, error) {
	if proposal.Status != StatusEligible ||
		ch == nil ||
		!ch.Consumed ||
		ch.Decision != "approved" ||
		ch.ProposalHash == "" ||
		ch.ProposalHash != proposal.ProposalHash {
		return ExecutionOutcome{}, ErrExecutionNotApproved
	}

	now := time.Now().UTC()
	service := nonEmptyStr(proposal.Service, "sample-service")
	deployment := nonEmptyStr(proposal.Deployment, "release-2.8.1")

	e.mu.Lock()
	before, exists := e.states[service]
	if !exists {
		before = ServiceState{
			Service:            service,
			ActiveDeployment:   deployment,
			PreviousDeployment: inferPreviousDeployment(deployment),
			Status:             "degraded (simulated)",
			SimulatedErrorRate: 0.079,
			UpdatedAt:          now,
		}
	}

	after := ServiceState{
		Service:            service,
		ActiveDeployment:   before.PreviousDeployment,
		PreviousDeployment: before.ActiveDeployment,
		Status:             "recovered (simulated)",
		SimulatedErrorRate: 0.004,
		UpdatedAt:          now,
	}
	if proposal.Action == "mitigation" {
		after.ActiveDeployment = before.ActiveDeployment + " (mitigated)"
	}
	e.states[service] = after
	e.mu.Unlock()

	var verifs []string
	for _, step := range proposal.VerificationSteps {
		verifs = append(verifs, fmt.Sprintf("[SIMULATED PASS] %s", step))
	}
	if len(verifs) == 0 {
		verifs = append(verifs, fmt.Sprintf("[SIMULATED PASS] error_rate reduced %.1f%% -> %.1f%%",
			before.SimulatedErrorRate*100, after.SimulatedErrorRate*100))
	}

	return ExecutionOutcome{
		Environment:         "simulated",
		Action:              proposal.Action,
		Service:             service,
		ProposalHash:        proposal.ProposalHash,
		ApprovedBy:          ch.UserAccountID,
		ApprovalCode:        ch.Code,
		Before:              before,
		After:               after,
		VerificationResults: verifs,
		Summary: fmt.Sprintf(
			"Simulated %s executed for %s: %s -> %s (error_rate %.1f%% -> %.1f%%).",
			proposal.Action, service, before.ActiveDeployment, after.ActiveDeployment,
			before.SimulatedErrorRate*100, after.SimulatedErrorRate*100,
		),
		ExecutedAt: now,
	}, nil
}

// FormatOutcomeMarkdown formats an ExecutionOutcome as a clear simulated summary ready
// for Rovo Chat and Jira work-item comment drafting.
func FormatOutcomeMarkdown(out ExecutionOutcome) string {
	var b strings.Builder
	b.WriteString("### ✅ Simulated Remediation Complete (`simulated`)\n\n")
	b.WriteString(fmt.Sprintf("- **Environment:** `%s` *(no real infrastructure modified)*\n", out.Environment))
	b.WriteString(fmt.Sprintf("- **Service:** `%s` | **Action:** `%s`\n", out.Service, out.Action))
	b.WriteString(fmt.Sprintf("- **Before:** `%s` (`%s`, error rate `%.1f%%`)\n",
		out.Before.ActiveDeployment, out.Before.Status, out.Before.SimulatedErrorRate*100))
	b.WriteString(fmt.Sprintf("- **After:** `%s` (`%s`, error rate `%.1f%%`)\n",
		out.After.ActiveDeployment, out.After.Status, out.After.SimulatedErrorRate*100))
	b.WriteString(fmt.Sprintf("- **Approval:** `%s` by `%s` (hash `%s`)\n",
		out.ApprovalCode, nonEmptyStr(out.ApprovedBy, "owner"), out.ProposalHash))
	b.WriteString("\n**Simulated Verification:**\n")
	for _, v := range out.VerificationResults {
		b.WriteString(fmt.Sprintf("- %s\n", v))
	}
	return b.String()
}

func inferPreviousDeployment(current string) string {
	if current == "release-2.8.1" {
		return "release-2.8.0"
	}
	return current + "-prev"
}
