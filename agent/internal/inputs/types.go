// Package inputs defines the uniform InputProvider interface and concrete adapters
// (Jira REST API v3 user-scoped adapter and local Fixture adapter) that supply
// incident context and bounded attachments to Quorum's deterministic specialists.
//
// Core security invariants (AGENTS.md Rule 9, ADR-001):
//   - Jira reads use ONLY the invoking user's x-forge-oauth-user token.
//   - Never fall back to a privileged system token.
//   - Permission failures (401/403), missing files (404), and oversized attachments
//     become typed AccessIssue records rather than silent skips or crashes.
package inputs

import (
	"context"
	"time"

	"quorum/agent/internal/specialists"
)

// DefaultTargetAttachments lists the standard incident files Quorum inspects.
var DefaultTargetAttachments = []string{
	"metrics.csv",
	"logs.jsonl",
	"runbook.md",
	"checks.json",
}

// AccessIssueType classifies typed input retrieval failures.
type AccessIssueType string

const (
	AccessPermissionDenied AccessIssueType = "permission_denied"
	AccessNotFound         AccessIssueType = "not_found"
	AccessSizeExceeded     AccessIssueType = "size_exceeded"
	AccessFetchFailed      AccessIssueType = "fetch_failed"
)

// AccessIssue records a typed, non-fatal retrieval failure (e.g. 403 permission denied
// on an attachment) so specialists and the UI can surface gaps honestly.
type AccessIssue struct {
	Type    AccessIssueType
	Source  string
	Locator string
	Message string
}

// IssueRequest specifies the target Jira issue (or fixture) and the invoking user's credentials.
type IssueRequest struct {
	IssueKey       string
	ApiBaseUrl     string
	UserOAuthToken string
	TargetFiles    []string
}

// InputBundle holds normalized incident metadata, bounded attachment bytes, explicit unknowns,
// and any typed access issues encountered during retrieval.
type InputBundle struct {
	IssueKey     string
	Summary      string
	Service      string
	Deployment   string
	DeployedAt   time.Time
	Labels       []string
	Attachments  map[string][]byte
	Unknowns     []string
	AccessIssues []AccessIssue
}

// ToSpecialistInput converts the InputBundle into the uniform specialists.Input contract.
func (b *InputBundle) ToSpecialistInput(taskID, contextID string) specialists.Input {
	attachments := make(map[string][]byte, len(b.Attachments))
	for k, v := range b.Attachments {
		cp := make([]byte, len(v))
		copy(cp, v)
		attachments[k] = cp
	}

	meta := map[string]string{
		"issueKey": b.IssueKey,
		"summary":  b.Summary,
	}

	return specialists.Input{
		TaskID:      taskID,
		ContextID:   contextID,
		Service:     b.Service,
		Deployment:  b.Deployment,
		DeployedAt:  b.DeployedAt,
		Attachments: attachments,
		Metadata:    meta,
	}
}

// InputProvider is the uniform interface implemented by both JiraAdapter and FixtureAdapter.
// Specialist and orchestrator code depends only on this interface.
type InputProvider interface {
	Fetch(ctx context.Context, req IssueRequest) (*InputBundle, error)
}
