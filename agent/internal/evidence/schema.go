// Package evidence defines the canonical deterministic evidence schema and strict
// provenance validator per docs/04-SPECIALISTS-AND-EVIDENCE.md Section 4 and AGENTS.md Rule 13.
//
// No LLM generates or modifies evidence in v1. Every observation and inference must
// carry verifiable provenance (specialist, source, locator, timestamps, confidence basis)
// and reference only sources actually retrieved by the authorized adapter.
package evidence

import "time"

// HypothesisDeployRegression is the single v1 diagnostic hypothesis evaluated by Quorum.
const HypothesisDeployRegression = "H-deploy-associated-regression"

// Kind distinguishes directly measured observations from computed inferences.
type Kind string

const (
	KindObservation Kind = "observation"
	KindInference   Kind = "inference"
)

// ConfidenceLabel expresses bounded deterministic certainty.
type ConfidenceLabel string

const (
	ConfidenceHigh   ConfidenceLabel = "high"
	ConfidenceMedium ConfidenceLabel = "medium"
	ConfidenceLow    ConfidenceLabel = "low"
)

// Source identifies the authorized artifact and exact location backing a finding.
type Source struct {
	Type      string `json:"type"`      // e.g. "attachment", "jira:issue", "checks"
	Reference string `json:"reference"` // e.g. "metrics.csv", "logs.jsonl"
	Locator   string `json:"locator"`   // e.g. "rows 41-60", "lines 12,18,25"
}

// TimeRange represents an optional observation window.
type TimeRange struct {
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// Confidence records both the qualitative label and the quantitative/deterministic basis.
type Confidence struct {
	Label ConfidenceLabel `json:"label"`
	Basis string          `json:"basis"`
}

// Evidence is the common provenance-backed finding object emitted by Quorum specialists.
type Evidence struct {
	ID          string     `json:"id"`
	Specialist  string     `json:"specialist"`
	Claim       string     `json:"claim"`
	Kind        Kind       `json:"kind"`
	Source      Source     `json:"source"`
	ObservedAt  time.Time  `json:"observedAt"`
	CreatedAt   time.Time  `json:"createdAt"`
	TimeRange   *TimeRange `json:"timeRange,omitempty"`
	Confidence  Confidence `json:"confidence"`
	Supports    []string   `json:"supports,omitempty"`
	Contradicts []string   `json:"contradicts,omitempty"`
	DerivedFrom []string   `json:"derivedFrom,omitempty"`
}
