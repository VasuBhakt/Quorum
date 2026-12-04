// Package remediation implements Quorum's deterministic remediation proposal
// builder, safety eligibility gate, single-use approval verification, and simulated
// executor (P3-04..P3-06, AGENTS.md Rule 12).
//
// This file (executor.go) implements SimulatedExecutor, which modifies ONLY an
// in-memory sample service state and has zero network clients or shell execution.
// Measured telemetry baselines, error rates, and versions from the incident inputs
// are used whenever present, with env-configured fallbacks via ExecutorConfig.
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

// ExecutorConfig provides configurable fallback defaults when incident telemetry
// does not supply explicit error-rate baselines or version columns.
type ExecutorConfig struct {
	DefaultBeforeErrorRate float64
	DefaultAfterErrorRate  float64
	PreviousVersionSuffix  string
}

// DefaultExecutorConfig returns safe defaults matching config.Load().
func DefaultExecutorConfig() ExecutorConfig {
	return ExecutorConfig{
		DefaultBeforeErrorRate: 0.079,
		DefaultAfterErrorRate:  0.004,
		PreviousVersionSuffix:  "-prev",
	}
}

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
	cfg    ExecutorConfig
	states map[string]ServiceState
}

// NewSimulatedExecutor creates a SimulatedExecutor with DefaultExecutorConfig.
func NewSimulatedExecutor() *SimulatedExecutor {
	return NewSimulatedExecutorWithConfig(DefaultExecutorConfig())
}

// NewSimulatedExecutorWithConfig creates a SimulatedExecutor with explicit ExecutorConfig.
func NewSimulatedExecutorWithConfig(cfg ExecutorConfig) *SimulatedExecutor {
	if cfg.DefaultBeforeErrorRate <= 0 {
		cfg.DefaultBeforeErrorRate = 0.079
	}
	if cfg.DefaultAfterErrorRate <= 0 {
		cfg.DefaultAfterErrorRate = 0.004
	}
	if strings.TrimSpace(cfg.PreviousVersionSuffix) == "" {
		cfg.PreviousVersionSuffix = "-prev"
	}
	return &SimulatedExecutor{
		cfg:    cfg,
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
	service := nonEmptyStr(proposal.Service, "target-service")
	deployment := nonEmptyStr(proposal.Deployment, "current-deployment")

	prevDeployment := strings.TrimSpace(proposal.PreviousDeployment)
	if prevDeployment == "" {
		prevDeployment = deployment + e.cfg.PreviousVersionSuffix
	}
	beforeErr := proposal.ObservedErrorRate
	if beforeErr <= 0 {
		beforeErr = e.cfg.DefaultBeforeErrorRate
	}
	afterErr := proposal.BaselineErrorRate
	if afterErr <= 0 {
		afterErr = e.cfg.DefaultAfterErrorRate
	}

	e.mu.Lock()
	before, exists := e.states[service]
	if !exists {
		before = ServiceState{
			Service:            service,
			ActiveDeployment:   deployment,
			PreviousDeployment: prevDeployment,
			Status:             "degraded (simulated)",
			SimulatedErrorRate: beforeErr,
			UpdatedAt:          now,
		}
	}

	after := ServiceState{
		Service:            service,
		ActiveDeployment:   before.PreviousDeployment,
		PreviousDeployment: before.ActiveDeployment,
		Status:             "recovered (simulated)",
		SimulatedErrorRate: afterErr,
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
