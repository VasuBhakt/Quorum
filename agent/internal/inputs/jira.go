// Package inputs defines the uniform InputProvider interface and concrete adapters.
//
// This file (jira.go) implements JiraAdapter, which fetches Jira issue fields and
// bounded attachments via Jira Cloud REST API v3 using ONLY the invoking user's
// x-forge-oauth-user token against the FIT-verified apiBaseUrl (ADR-001, Rule 9).
package inputs

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// JiraAdapter retrieves issue metadata and attachments from Jira Cloud REST API v3.
type JiraAdapter struct {
	client             *http.Client
	maxAttachmentBytes int64
}

// NewJiraAdapter constructs a JiraAdapter with configurable HTTP timeout and attachment size cap.
func NewJiraAdapter(timeout time.Duration, maxAttachmentBytes int64) *JiraAdapter {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if maxAttachmentBytes <= 0 {
		maxAttachmentBytes = 5 * 1024 * 1024 // 5 MiB fallback
	}
	return &JiraAdapter{
		client:             &http.Client{Timeout: timeout},
		maxAttachmentBytes: maxAttachmentBytes,
	}
}

// NewJiraAdapterWithClient constructs a JiraAdapter using a custom HTTP client (for tests).
func NewJiraAdapterWithClient(client *http.Client, maxAttachmentBytes int64) *JiraAdapter {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	if maxAttachmentBytes <= 0 {
		maxAttachmentBytes = 5 * 1024 * 1024
	}
	return &JiraAdapter{
		client:             client,
		maxAttachmentBytes: maxAttachmentBytes,
	}
}

type jiraIssueResponse struct {
	Key    string `json:"key"`
	Fields struct {
		Summary     string          `json:"summary"`
		Description json.RawMessage `json:"description"`
		Labels      []string        `json:"labels"`
		Attachment  []struct {
			Filename string `json:"filename"`
			Size     int64  `json:"size"`
			Content  string `json:"content"`
		} `json:"attachment"`
	} `json:"fields"`
}

// Fetch reads the Jira issue and requested attachments using only req.UserOAuthToken.
// Permission failures (401/403) and missing/oversized attachments become typed AccessIssues
// in the returned InputBundle rather than falling back to a privileged system token.
func (a *JiraAdapter) Fetch(ctx context.Context, req IssueRequest) (*InputBundle, error) {
	bundle := &InputBundle{
		IssueKey:    req.IssueKey,
		Attachments: make(map[string][]byte),
	}

	if strings.TrimSpace(req.UserOAuthToken) == "" {
		bundle.AccessIssues = append(bundle.AccessIssues, AccessIssue{
			Type:    AccessPermissionDenied,
			Source:  "jira:issue",
			Locator: req.IssueKey,
			Message: "permission denied: missing x-forge-oauth-user token",
		})
		return bundle, nil
	}

	base := strings.TrimRight(req.ApiBaseUrl, "/")
	if base == "" {
		return nil, fmt.Errorf("missing verified apiBaseUrl")
	}

	issueURL := fmt.Sprintf("%s/rest/api/3/issue/%s?fields=summary,description,labels,attachment",
		base, url.PathEscape(req.IssueKey))

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, issueURL, nil)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Authorization", "Bearer "+req.UserOAuthToken)
	httpReq.Header.Set("Accept", "application/json")

	resp, err := a.client.Do(httpReq)
	if err != nil {
		bundle.AccessIssues = append(bundle.AccessIssues, AccessIssue{
			Type:    AccessFetchFailed,
			Source:  "jira:issue",
			Locator: req.IssueKey,
			Message: fmt.Sprintf("failed fetching Jira issue: %v", err),
		})
		return bundle, nil
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		bundle.AccessIssues = append(bundle.AccessIssues, AccessIssue{
			Type:    AccessPermissionDenied,
			Source:  "jira:issue",
			Locator: req.IssueKey,
			Message: fmt.Sprintf("permission denied reading Jira issue (HTTP %d)", resp.StatusCode),
		})
		return bundle, nil
	}
	if resp.StatusCode == http.StatusNotFound {
		bundle.AccessIssues = append(bundle.AccessIssues, AccessIssue{
			Type:    AccessNotFound,
			Source:  "jira:issue",
			Locator: req.IssueKey,
			Message: "Jira issue not found (HTTP 404)",
		})
		return bundle, nil
	}
	if resp.StatusCode != http.StatusOK {
		bundle.AccessIssues = append(bundle.AccessIssues, AccessIssue{
			Type:    AccessFetchFailed,
			Source:  "jira:issue",
			Locator: req.IssueKey,
			Message: fmt.Sprintf("unexpected Jira status HTTP %d", resp.StatusCode),
		})
		return bundle, nil
	}

	var issue jiraIssueResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2*1024*1024)).Decode(&issue); err != nil {
		return nil, fmt.Errorf("decode Jira issue JSON: %w", err)
	}

	bundle.Summary = issue.Fields.Summary
	bundle.Labels = issue.Fields.Labels

	plainDesc := ExtractPlainTextFromDescription(issue.Fields.Description)
	parsed := ParseQuorumContext(plainDesc)
	bundle.Service = parsed.Service
	bundle.Deployment = parsed.Deployment
	bundle.DeployedAt = parsed.DeployedAt
	bundle.Unknowns = append(bundle.Unknowns, parsed.Unknowns...)

	targets := req.TargetFiles
	if len(targets) == 0 {
		targets = DefaultTargetAttachments
	}
	wantedLower := make(map[string]string, len(targets))
	for _, f := range targets {
		wantedLower[strings.ToLower(strings.TrimSpace(f))] = f
	}

	attURLs := make(map[string]string)
	for _, att := range issue.Fields.Attachment {
		canonical, ok := wantedLower[strings.ToLower(strings.TrimSpace(att.Filename))]
		if ok {
			if att.Size > a.maxAttachmentBytes {
				bundle.AccessIssues = append(bundle.AccessIssues, AccessIssue{
					Type:    AccessSizeExceeded,
					Source:  "jira:attachment",
					Locator: canonical,
					Message: fmt.Sprintf("attachment exceeds max size (%d > %d bytes)", att.Size, a.maxAttachmentBytes),
				})
				continue
			}
			attURLs[canonical] = att.Content
		}
	}

	baseParsed, _ := url.Parse(base)
	for _, filename := range targets {
		contentURL, attached := attURLs[filename]
		if !attached {
			// Only record missing if not already recorded as oversized
			if !hasAccessIssueFor(bundle.AccessIssues, filename) {
				bundle.AccessIssues = append(bundle.AccessIssues, AccessIssue{
					Type:    AccessNotFound,
					Source:  "jira:attachment",
					Locator: filename,
					Message: fmt.Sprintf("attachment %s not present on issue", filename),
				})
			}
			continue
		}

		if !isAllowedAtlassianOrigin(contentURL, baseParsed) {
			bundle.AccessIssues = append(bundle.AccessIssues, AccessIssue{
				Type:    AccessFetchFailed,
				Source:  "jira:attachment",
				Locator: filename,
				Message: "attachment URL host is outside allowed Atlassian origin",
			})
			continue
		}

		data, issueErr := a.downloadAttachment(ctx, contentURL, filename, req.UserOAuthToken)
		if issueErr != nil {
			bundle.AccessIssues = append(bundle.AccessIssues, *issueErr)
			continue
		}
		bundle.Attachments[filename] = data
	}

	return bundle, nil
}

func (a *JiraAdapter) downloadAttachment(ctx context.Context, contentURL, filename, userToken string) ([]byte, *AccessIssue) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, contentURL, nil)
	if err != nil {
		return nil, &AccessIssue{Type: AccessFetchFailed, Source: "jira:attachment", Locator: filename, Message: err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+userToken)

	resp, err := a.client.Do(req)
	if err != nil {
		return nil, &AccessIssue{Type: AccessFetchFailed, Source: "jira:attachment", Locator: filename, Message: err.Error()}
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, &AccessIssue{
			Type:    AccessPermissionDenied,
			Source:  "jira:attachment",
			Locator: filename,
			Message: fmt.Sprintf("permission denied reading attachment (HTTP %d)", resp.StatusCode),
		}
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, &AccessIssue{
			Type:    AccessNotFound,
			Source:  "jira:attachment",
			Locator: filename,
			Message: "attachment not found (HTTP 404)",
		}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, &AccessIssue{
			Type:    AccessFetchFailed,
			Source:  "jira:attachment",
			Locator: filename,
			Message: fmt.Sprintf("unexpected status HTTP %d", resp.StatusCode),
		}
	}

	limited := io.LimitReader(resp.Body, a.maxAttachmentBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, &AccessIssue{Type: AccessFetchFailed, Source: "jira:attachment", Locator: filename, Message: err.Error()}
	}
	if int64(len(data)) > a.maxAttachmentBytes {
		return nil, &AccessIssue{
			Type:    AccessSizeExceeded,
			Source:  "jira:attachment",
			Locator: filename,
			Message: fmt.Sprintf("attachment stream exceeded max size (%d bytes)", a.maxAttachmentBytes),
		}
	}
	return data, nil
}

func isAllowedAtlassianOrigin(rawURL string, verifiedBase *url.URL) bool {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return false
	}
	if verifiedBase != nil && strings.EqualFold(u.Host, verifiedBase.Host) {
		return true
	}
	host := strings.ToLower(u.Hostname())
	return host == "api.atlassian.com" || strings.HasSuffix(host, ".atlassian.net")
}

func hasAccessIssueFor(issues []AccessIssue, locator string) bool {
	for _, iss := range issues {
		if iss.Locator == locator {
			return true
		}
	}
	return false
}
