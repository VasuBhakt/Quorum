// Package specialists defines the deterministic analytical role interfaces,
// health states, and structured finding types used by Quorum's Telemetry, Logs,
// and Runbook Assessor specialists (ADR-002, ADR-003).
package specialists

import (
	"context"
	"time"
)

// Role identifies which analytical role a specialist performs.
// Only RoleTelemetry and RoleLogs participate in cause quorum; RoleRunbook is recovery-only.
type Role string

const (
	RoleTelemetry Role = "telemetry"
	RoleLogs      Role = "logs"
	RoleRunbook   Role = "runbook"
)

// HealthStatus records the execution outcome of a specialist run under supervision.
type HealthStatus string

const (
	HealthSucceeded HealthStatus = "SUCCEEDED"
	HealthFailed    HealthStatus = "FAILED"
	HealthTimedOut  HealthStatus = "TIMED_OUT"
	HealthPanicked  HealthStatus = "PANICKED"
)

// SupportStatus expresses whether a finding supports, contradicts, or cannot resolve
// the deployment-associated incident hypothesis.
type SupportStatus string

const (
	SupportSupported     SupportStatus = "supported"
	SupportContradicted  SupportStatus = "contradicted"
	SupportInconclusive  SupportStatus = "inconclusive"
	SupportNotApplicable SupportStatus = "not_applicable"
)

// Input carries the normalized incident context and bounded raw artifacts
// supplied to each deterministic specialist.
type Input struct {
	TaskID      string
	ContextID   string
	Service     string
	Deployment  string
	DeployedAt  time.Time
	Attachments map[string][]byte
	Metadata    map[string]string
}

// Finding represents a single deterministic, provenance-backed observation or inference.
type Finding struct {
	ID            string
	SpecialistID  string
	Role          Role
	Claim         string
	Support       SupportStatus
	Confidence    string
	EvidenceBasis string
	SourceType    string
	SourceRef     string
	Locator       string
	ObservedAt    time.Time
	CreatedAt     time.Time
}

// TelemetrySummary records measured pre/post error rates and version labels from metrics.csv.
type TelemetrySummary struct {
	PreMedianErrorRate  float64 `json:"preMedianErrorRate"`
	PostMedianErrorRate float64 `json:"postMedianErrorRate"`
	PreVersion          string  `json:"preVersion,omitempty"`
	PostVersion         string  `json:"postVersion,omitempty"`
}

// Result encapsulates a specialist's health state, deterministic findings, and any explicit unknowns.
type Result struct {
	SpecialistID     string
	Role             Role
	Health           HealthStatus
	Duration         time.Duration
	Findings         []Finding
	Unknowns         []string
	Error            string
	Assessment       *RunbookAssessment `json:"assessment,omitempty"`
	TelemetryMetrics *TelemetrySummary  `json:"telemetryMetrics,omitempty"`
}

// Specialist is the uniform contract implemented by Telemetry, Logs, and Runbook Assessor.
// Implementations must be pure/deterministic and respect ctx cancellation/deadlines.
type Specialist interface {
	ID() string
	Role() Role
	Investigate(ctx context.Context, input Input) (Result, error)
}
