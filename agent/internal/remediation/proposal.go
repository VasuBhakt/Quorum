// Package remediation implements Quorum's deterministic remediation proposal
// builder, safety eligibility gate, approval challenge verification, and simulated
// executor (P3-04..P3-06, docs/04 Sections 8-9).
//
// Invariant: A remediation proposal is built ONLY when:
//  1. Cause diagnosis support is "supported"
//  2. The runbook assessor completed successfully
//  3. The recovery procedure is found, complete, and applicable to the target service
//  4. Every authoritative blocking prerequisite is evidenced as "satisfied"
//  5. The proposed action exists in the simulation allow-list
package remediation

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"quorum/agent/internal/correlation"
	"quorum/agent/internal/specialists"
)

const (
	// StatusEligible indicates all diagnostic and recovery gates passed and the proposal
	// may be presented for explicit human approval.
	StatusEligible = "eligible"

	// StatusBlocked indicates one or more safety gates failed; no executable approval
	// command may be exposed.
	StatusBlocked = "blocked"
)

// Proposal represents either an eligible simulated remediation proposal (with a
// deterministic ProposalHash for approval binding) or a blocked status with reasons.
type Proposal struct {
	Status              string                           `json:"proposalStatus"`
	ProposalHash        string                           `json:"proposalHash,omitempty"`
	Environment         string                           `json:"environment"`
	Service             string                           `json:"service,omitempty"`
	Deployment          string                           `json:"deployment,omitempty"`
	PreviousDeployment  string                           `json:"previousDeployment,omitempty"`
	BaselineErrorRate   float64                          `json:"baselineErrorRate,omitempty"`
	ObservedErrorRate   float64                          `json:"observedErrorRate,omitempty"`
	Action              string                           `json:"action,omitempty"`
	ProcedureSource     string                           `json:"procedureSource,omitempty"`
	ProcedureSteps      []string                         `json:"procedureSteps,omitempty"`
	Preconditions       []specialists.PrerequisiteResult `json:"preconditions,omitempty"`
	AdvisoryAckRequired []string                         `json:"advisoryAckRequired,omitempty"`
	RiskAndLimitations  []string                         `json:"riskAndLimitations,omitempty"`
	ExpectedEffect      string                           `json:"expectedEffect,omitempty"`
	VerificationSteps   []string                         `json:"verificationSteps,omitempty"`
	BlockingReasons     []string                         `json:"blockingReasons,omitempty"`
}

// BuildProposal evaluates the 5 mandatory eligibility gates from docs/04 Section 8
// and returns either an eligible Proposal or a blocked Proposal with machine-readable reasons.
func BuildProposal(
	service string,
	deployment string,
	diag correlation.Diagnosis,
	runbookResult specialists.Result,
	assessment specialists.RunbookAssessment,
) Proposal {
	prop := Proposal{
		Status:      StatusBlocked,
		Environment: "simulated",
		Service:     service,
		Deployment:  deployment,
	}

	var reasons []string

	// Gate 1: Diagnosis must be supported
	if diag.Support != correlation.SupportSupported {
		reasons = append(reasons, fmt.Sprintf("diagnosis_not_supported: support=%s", diag.Support))
	}

	// Gate 2: Runbook assessor must have completed successfully
	if runbookResult.Health != specialists.HealthSucceeded {
		reasons = append(reasons, fmt.Sprintf("runbook_assessor_failed: health=%s", runbookResult.Health))
	}

	// Gate 3: Procedure must be found, complete, and applicable
	if !assessment.Found || !assessment.Complete || !assessment.Applicable {
		reasons = append(reasons, "runbook_not_applicable")
		for _, r := range assessment.BlockingReasons {
			reasons = append(reasons, r)
		}
	}

	// Gate 4: Every blocking prerequisite must be satisfied; track advisory uncertainty
	var advisoryAck []string
	for _, pr := range assessment.Preconditions {
		if pr.Class == specialists.PrereqClassBlocking && pr.Status != specialists.PrereqStatusSatisfied {
			reasons = append(reasons, fmt.Sprintf("blocking_prerequisite_unsatisfied: %s (%s)", pr.ID, pr.Status))
		}
		if pr.Class == specialists.PrereqClassAdvisory && pr.Status != specialists.PrereqStatusSatisfied {
			advisoryAck = append(advisoryAck, pr.ID)
		}
	}

	// Gate 5: Action must be in simulation allow-list
	if !assessment.ActionAllowed || strings.TrimSpace(assessment.ActionName) == "" {
		reasons = append(reasons, fmt.Sprintf("action_not_allowlisted: %q", assessment.ActionName))
	}

	if len(reasons) > 0 {
		prop.BlockingReasons = dedupeStrings(reasons)
		prop.Preconditions = assessment.Preconditions
		return prop
	}

	prop.Status = StatusEligible
	prop.Action = assessment.ActionName
	prop.ProcedureSource = "runbook.md"
	prop.ProcedureSteps = append([]string(nil), assessment.ProcedureSteps...)
	prop.Preconditions = append([]specialists.PrerequisiteResult(nil), assessment.Preconditions...)
	prop.AdvisoryAckRequired = advisoryAck
	prop.RiskAndLimitations = append([]string(nil), assessment.Limitations...)
	prop.ExpectedEffect = fmt.Sprintf(
		"Simulated %s of %s (%s) in sample environment only; no real infrastructure is modified.",
		assessment.ActionName, nonEmptyStr(service, "target service"), nonEmptyStr(deployment, "current deployment"),
	)
	prop.VerificationSteps = append([]string(nil), assessment.Verification...)
	prop.ProposalHash = computeProposalHash(prop, diag)

	return prop
}

type canonicalHashPayload struct {
	Environment         string   `json:"environment"`
	Service             string   `json:"service"`
	Deployment          string   `json:"deployment"`
	Action              string   `json:"action"`
	ProcedureSteps      []string `json:"procedureSteps"`
	AdvisoryAckRequired []string `json:"advisoryAckRequired"`
	Hypothesis          string   `json:"hypothesis"`
	EvidenceIDs         []string `json:"evidenceIds"`
}

func computeProposalHash(prop Proposal, diag correlation.Diagnosis) string {
	payload := canonicalHashPayload{
		Environment:         prop.Environment,
		Service:             prop.Service,
		Deployment:          prop.Deployment,
		Action:              prop.Action,
		ProcedureSteps:      prop.ProcedureSteps,
		AdvisoryAckRequired: prop.AdvisoryAckRequired,
		Hypothesis:          diag.Hypothesis,
		EvidenceIDs:         diag.EvidenceIDs,
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func dedupeStrings(in []string) []string {
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func nonEmptyStr(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}
