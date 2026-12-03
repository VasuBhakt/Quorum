// Package correlation implements Quorum's deterministic diagnostic correlation
// and quorum rules (P3-01..P3-03, docs/04 Section 6).
//
// Rules enforced:
//   - R1 (Temporal association): telemetry onset after deploy supports H-deploy-associated-regression;
//     onset before deploy contradicts it.
//   - R2 (New failure signature): material new post-deploy log signature supports the hypothesis.
//   - R3 (Cross-signal consistency): telemetry onset and log first-seen time must agree within
//     OnsetTolerance; otherwise a conflict is recorded.
//   - R4 (Diagnostic quorum): both Telemetry and Logs must support, neither may contradict,
//     and no unresolved conflict may remain for support="supported".
//   - R5 (Role failure): if either diagnostic specialist fails or is inconclusive, support cannot
//     exceed "plausible"; if neither supports, support="unknown".
//   - R6 (Recovery applicability): Runbook assessor never increases or decreases cause support.
package correlation

import (
	"fmt"
	"time"

	"quorum/agent/internal/evidence"
	"quorum/agent/internal/specialists"
)

// SupportLevel represents the rule-based diagnostic verdict for H-deploy-associated-regression.
// Note: "supported" is never phrased as "confirmed" or proof of causation (AGENTS.md Rule 15).
type SupportLevel string

const (
	SupportSupported SupportLevel = "supported"
	SupportPlausible SupportLevel = "plausible"
	SupportUnknown   SupportLevel = "unknown"
)

// Config holds configurable thresholds for the deterministic correlation engine.
type Config struct {
	OnsetTolerance time.Duration
}

// DefaultConfig returns safe defaults matching config.Load().
func DefaultConfig() Config {
	return Config{
		OnsetTolerance: 10 * time.Minute,
	}
}

// RuleOutcome records the evaluation result of a single correlation rule (R1..R6).
type RuleOutcome struct {
	RuleID string `json:"ruleId"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail"`
}

// Conflict records an unresolved diagnostic contradiction or cross-signal timing discrepancy.
type Conflict struct {
	Code        string   `json:"code"`
	Description string   `json:"description"`
	EvidenceIDs []string `json:"evidenceIds,omitempty"`
}

// Diagnosis is the structured deterministic output of correlating specialist results.
type Diagnosis struct {
	Hypothesis      string        `json:"hypothesis"`
	Support         SupportLevel  `json:"support"`
	Summary         string        `json:"summary"`
	EvidenceIDs     []string      `json:"evidenceIds,omitempty"`
	Conflicts       []Conflict    `json:"conflicts,omitempty"`
	MissingEvidence []string      `json:"missingEvidence,omitempty"`
	RuleOutcomes    []RuleOutcome `json:"ruleOutcomes"`
}

// Engine evaluates specialist results deterministically under rules R1 through R6.
type Engine struct {
	cfg Config
}

// NewEngine constructs a correlation Engine with safe defaults for unset config values.
func NewEngine(cfg Config) *Engine {
	if cfg.OnsetTolerance <= 0 {
		cfg.OnsetTolerance = 10 * time.Minute
	}
	return &Engine{cfg: cfg}
}

// Correlate evaluates Telemetry and Logs specialist results against rules R1..R6
// while strictly excluding RoleRunbook from cause support.
func (e *Engine) Correlate(deployedAt time.Time, results []specialists.Result) Diagnosis {
	diag := Diagnosis{
		Hypothesis: evidence.HypothesisDeployRegression,
		Support:    SupportUnknown,
	}

	var telRes, logsRes *specialists.Result
	for i := range results {
		r := &results[i]
		switch r.Role {
		case specialists.RoleTelemetry:
			telRes = r
		case specialists.RoleLogs:
			logsRes = r
		case specialists.RoleRunbook:
			// R6: Runbook assessor is recovery-only and never participates in cause quorum.
		}
	}

	var (
		telSupports    bool
		telContradicts bool
		telOnset       time.Time
		telEvID        string

		logsSupports    bool
		logsContradicts bool
		logsFirstSeen   time.Time
		logsEvID        string
	)

	// R1: Telemetry temporal association
	r1 := RuleOutcome{RuleID: "R1"}
	if telRes == nil || telRes.Health != specialists.HealthSucceeded {
		reason := "telemetry specialist did not run"
		if telRes != nil {
			reason = fmt.Sprintf("telemetry specialist health=%s", telRes.Health)
		}
		r1.Passed = false
		r1.Detail = reason
		diag.MissingEvidence = append(diag.MissingEvidence, reason)
	} else {
		for _, f := range telRes.Findings {
			diag.EvidenceIDs = append(diag.EvidenceIDs, f.ID)
			switch f.Support {
			case specialists.SupportSupported:
				telSupports = true
				telOnset = f.ObservedAt
				telEvID = f.ID
			case specialists.SupportContradicted:
				telContradicts = true
				telOnset = f.ObservedAt
				telEvID = f.ID
				diag.Conflicts = append(diag.Conflicts, Conflict{
					Code:        "DIAGNOSTIC_CONTRADICTION",
					Description: fmt.Sprintf("telemetry contradicted hypothesis: %s", f.Claim),
					EvidenceIDs: []string{f.ID},
				})
			}
		}
		switch {
		case telSupports:
			r1.Passed = true
			r1.Detail = fmt.Sprintf("telemetry onset %s after deploy (%s) supports hypothesis", telOnset.UTC().Format(time.RFC3339), deployedAt.UTC().Format(time.RFC3339))
		case telContradicts:
			r1.Passed = false
			r1.Detail = "telemetry onset preceded deployment and contradicts hypothesis"
		default:
			r1.Passed = false
			r1.Detail = "telemetry specialist returned inconclusive evidence"
			diag.MissingEvidence = append(diag.MissingEvidence, telRes.Unknowns...)
			if len(telRes.Unknowns) == 0 {
				diag.MissingEvidence = append(diag.MissingEvidence, "telemetry evidence inconclusive")
			}
		}
	}
	diag.RuleOutcomes = append(diag.RuleOutcomes, r1)

	// R2: New post-deploy failure signature in logs
	r2 := RuleOutcome{RuleID: "R2"}
	if logsRes == nil || logsRes.Health != specialists.HealthSucceeded {
		reason := "logs specialist did not run"
		if logsRes != nil {
			reason = fmt.Sprintf("logs specialist health=%s", logsRes.Health)
		}
		r2.Passed = false
		r2.Detail = reason
		diag.MissingEvidence = append(diag.MissingEvidence, reason)
	} else {
		for _, f := range logsRes.Findings {
			diag.EvidenceIDs = append(diag.EvidenceIDs, f.ID)
			switch f.Support {
			case specialists.SupportSupported:
				logsSupports = true
				logsFirstSeen = f.ObservedAt
				logsEvID = f.ID
			case specialists.SupportContradicted:
				logsContradicts = true
				logsFirstSeen = f.ObservedAt
				logsEvID = f.ID
				diag.Conflicts = append(diag.Conflicts, Conflict{
					Code:        "DIAGNOSTIC_CONTRADICTION",
					Description: fmt.Sprintf("logs contradicted hypothesis: %s", f.Claim),
					EvidenceIDs: []string{f.ID},
				})
			}
		}
		switch {
		case logsSupports:
			r2.Passed = true
			r2.Detail = fmt.Sprintf("new post-deploy log signature first seen at %s supports hypothesis", logsFirstSeen.UTC().Format(time.RFC3339))
		case logsContradicts:
			r2.Passed = false
			r2.Detail = "logs contradicted deployment hypothesis"
		default:
			r2.Passed = false
			r2.Detail = "logs specialist returned inconclusive evidence"
			diag.MissingEvidence = append(diag.MissingEvidence, logsRes.Unknowns...)
			if len(logsRes.Unknowns) == 0 {
				diag.MissingEvidence = append(diag.MissingEvidence, "logs evidence inconclusive")
			}
		}
	}
	diag.RuleOutcomes = append(diag.RuleOutcomes, r2)

	// R3: Cross-signal temporal consistency
	r3 := RuleOutcome{RuleID: "R3"}
	hasTimeConflict := false
	if telSupports && logsSupports {
		if telOnset.IsZero() || logsFirstSeen.IsZero() {
			r3.Passed = false
			r3.Detail = "cannot verify cross-signal consistency: missing onset timestamp"
			diag.MissingEvidence = append(diag.MissingEvidence, "missing onset timestamp for R3 cross-signal check")
			hasTimeConflict = true
		} else {
			delta := telOnset.Sub(logsFirstSeen)
			if delta < 0 {
				delta = -delta
			}
			if delta <= e.cfg.OnsetTolerance {
				r3.Passed = true
				r3.Detail = fmt.Sprintf("telemetry onset and log first-seen agree within %s (delta=%s)", e.cfg.OnsetTolerance, delta)
			} else {
				hasTimeConflict = true
				r3.Passed = false
				r3.Detail = fmt.Sprintf("cross-signal timing conflict: telemetry (%s) and logs (%s) differ by %s > %s",
					telOnset.UTC().Format(time.RFC3339), logsFirstSeen.UTC().Format(time.RFC3339), delta, e.cfg.OnsetTolerance)
				diag.Conflicts = append(diag.Conflicts, Conflict{
					Code:        "CROSS_SIGNAL_TIME_CONFLICT",
					Description: r3.Detail,
					EvidenceIDs: []string{telEvID, logsEvID},
				})
			}
		}
	} else {
		r3.Passed = false
		r3.Detail = "cross-signal consistency requires both telemetry and logs support"
	}
	diag.RuleOutcomes = append(diag.RuleOutcomes, r3)

	// R4 & R5: Diagnostic quorum and role failure degradation
	r4 := RuleOutcome{RuleID: "R4"}
	r5 := RuleOutcome{RuleID: "R5"}

	hasContradiction := telContradicts || logsContradicts
	switch {
	case telSupports && logsSupports && !hasTimeConflict && !hasContradiction:
		diag.Support = SupportSupported
		r4.Passed = true
		r4.Detail = "both diagnostic specialists support hypothesis with no conflicts"
		r5.Passed = true
		r5.Detail = "no diagnostic role failure"
		diag.Summary = fmt.Sprintf("Evidence supports %s: telemetry and logs agree within %s.", diag.Hypothesis, e.cfg.OnsetTolerance)

	case telSupports || logsSupports:
		diag.Support = SupportPlausible
		r4.Passed = false
		r4.Detail = "quorum not met for supported"
		r5.Passed = true
		r5.Detail = "partial support or unresolved conflict caps diagnosis at plausible"
		if hasTimeConflict || hasContradiction {
			diag.Summary = fmt.Sprintf("Diagnosis is plausible only: unresolved diagnostic conflict prevents supported quorum for %s.", diag.Hypothesis)
		} else {
			diag.Summary = fmt.Sprintf("Diagnosis is plausible only: one diagnostic specialist failed or was inconclusive for %s.", diag.Hypothesis)
		}

	default:
		diag.Support = SupportUnknown
		r4.Passed = false
		r4.Detail = "neither diagnostic specialist supports hypothesis"
		r5.Passed = true
		r5.Detail = "no diagnostic support yields unknown"
		diag.Summary = fmt.Sprintf("Diagnosis is unknown: insufficient or contradicting evidence for %s.", diag.Hypothesis)
	}
	diag.RuleOutcomes = append(diag.RuleOutcomes, r4, r5)

	// R6: Recovery applicability never alters cause support
	diag.RuleOutcomes = append(diag.RuleOutcomes, RuleOutcome{
		RuleID: "R6",
		Passed: true,
		Detail: "runbook assessor is recovery-only and excluded from cause support",
	})

	return diag
}
