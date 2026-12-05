// Package sample implements Quorum's one-click Jira sample incident generator
// and idempotent reset controller (P4-03, docs/05 Sections 2 & 8).
//
// Security invariants:
//   - All Jira REST API calls run strictly with the invoking user's delegated
//     x-forge-oauth-user token against the FIT-verified apiBaseUrl (no system token).
//   - Sample records and simulated state are scoped by installationId, cloudId, and userAccountId.
//   - Missing permissions return typed, actionable errors rather than bypassing authorization.
package sample

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"quorum/agent/internal/inputs"
	"quorum/agent/internal/store"
	"quorum/agent/internal/a2a"
	"quorum/fixtures"
)

// RequiredAttachments enumerates the exact four incident evidence files created on a sample issue.
var RequiredAttachments = []string{
	"metrics.csv",
	"logs.jsonl",
	"runbook.md",
	"checks.json",
}

var (
	// ErrMissingUserToken indicates x-forge-oauth-user is missing on the request.
	ErrMissingUserToken = errors.New("missing x-forge-oauth-user token")

	// ErrNoAccessibleProjects indicates the user has no visible Jira projects to host the sample issue.
	ErrNoAccessibleProjects = errors.New("no accessible Jira projects found for your user account")

	// ErrJiraPermission indicates Jira rejected an issue or attachment operation due to missing permissions or scopes.
	ErrJiraPermission = errors.New("jira permission or scope error")
)

// Config holds configurable defaults for sample incident creation and reset.
type Config struct {
	FixturesDir         string
	IssueSummary        string
	PreferredIssueTypes []string
	IssueLabel          string
	DefaultService      string
	DefaultDeployment   string
	DefaultEnvState     string
	HTTPTimeout         time.Duration
}

// ProjectOption describes an accessible Jira project returned by GET /rest/api/3/project/search.
type ProjectOption struct {
	Key            string `json:"key"`
	Name           string `json:"name"`
	ProjectTypeKey string `json:"projectTypeKey,omitempty"`
}

// Dataset holds the loaded sample context text and the four incident attachment payloads.
type Dataset struct {
	IssueText   string
	Service     string
	Deployment  string
	Attachments map[string][]byte
}

// Result describes the persisted sample Jira issue, attached evidence files, and simulated environment state.
type Result struct {
	Status           string          `json:"status"`
	Installed        bool            `json:"installed"`
	ProjectKey       string          `json:"projectKey,omitempty"`
	IssueKey         string          `json:"issueKey,omitempty"`
	IssueID          string          `json:"issueId,omitempty"`
	IssueURL         string          `json:"issueUrl,omitempty"`
	Service          string          `json:"service,omitempty"`
	ActiveDeployment string          `json:"activeDeployment,omitempty"`
	EnvironmentState string          `json:"environmentState,omitempty"`
	Attachments      []string        `json:"attachments,omitempty"`
	Projects         []ProjectOption `json:"projects,omitempty"`
	SimulatedOnly    bool            `json:"simulatedOnly"`
	Message          string          `json:"message,omitempty"`
	UpdatedAt        string          `json:"updatedAt,omitempty"`
}

// Service manages sample incident loading, Jira REST provisioning, and idempotent reset.
type Service struct {
	store  store.Store
	client *http.Client
	cfg    Config
}

// NewService creates a sample Service backed by s and cfg.
func NewService(s store.Store, cfg Config) *Service {
	timeout := cfg.HTTPTimeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	if len(cfg.PreferredIssueTypes) == 0 {
		cfg.PreferredIssueTypes = []string{"Incident", "Task", "Bug", "Story", "Idea"}
	}
	if strings.TrimSpace(cfg.IssueSummary) == "" {
		cfg.IssueSummary = "[Sample] Checkout API elevated 5xx errors after release-2.8.1"
	}
	if strings.TrimSpace(cfg.IssueLabel) == "" {
		cfg.IssueLabel = "quorum-sample"
	}
	if strings.TrimSpace(cfg.DefaultService) == "" {
		cfg.DefaultService = "checkout-api"
	}
	if strings.TrimSpace(cfg.DefaultDeployment) == "" {
		cfg.DefaultDeployment = "release-2.8.1"
	}
	if strings.TrimSpace(cfg.DefaultEnvState) == "" {
		cfg.DefaultEnvState = "degraded (simulated)"
	}
	return &Service{
		store:  s,
		client: &http.Client{Timeout: timeout},
		cfg:    cfg,
	}
}

// NewServiceWithClient constructs a Service using a custom HTTP client (for tests).
func NewServiceWithClient(s store.Store, cfg Config, client *http.Client) *Service {
	svc := NewService(s, cfg)
	if client != nil {
		svc.client = client
	}
	return svc
}

// LoadDataset reads issue.txt and the four required attachments from cfg.FixturesDir,
// falling back to embedded fixtures when disk assets are absent (e.g. inside containers).
func (s *Service) LoadDataset() (*Dataset, error) {
	readAsset := func(name string) ([]byte, error) {
		if strings.TrimSpace(s.cfg.FixturesDir) != "" {
			if data, err := os.ReadFile(filepath.Join(s.cfg.FixturesDir, name)); err == nil {
				return data, nil
			}
		}
		return fixtures.DefaultFS.ReadFile("default/" + name)
	}

	issueBytes, err := readAsset("issue.txt")
	if err != nil {
		return nil, fmt.Errorf("failed to load sample issue.txt: %w", err)
	}
	issueText := strings.TrimSpace(string(issueBytes))
	parsed := inputs.ParseQuorumContext(issueText)

	svcName := parsed.Service
	if svcName == "" {
		svcName = s.cfg.DefaultService
	}
	deployment := parsed.Deployment
	if deployment == "" {
		deployment = s.cfg.DefaultDeployment
	}

	attachments := make(map[string][]byte, len(RequiredAttachments))
	for _, name := range RequiredAttachments {
		b, err := readAsset(name)
		if err != nil {
			return nil, fmt.Errorf("failed to load sample attachment %s: %w", name, err)
		}
		attachments[name] = b
	}

	return &Dataset{
		IssueText:   issueText,
		Service:     svcName,
		Deployment:  deployment,
		Attachments: attachments,
	}, nil
}

// GetStatus returns visible Jira projects and any currently tracked sample incident for scope.
func (s *Service) GetStatus(ctx context.Context, scope store.Scope, apiBaseURL, userToken string) (*Result, error) {
	projects, projErr := s.listProjects(ctx, apiBaseURL, userToken)
	res := &Result{
		Status:        "not_loaded",
		Installed:     true,
		Projects:      projects,
		SimulatedOnly: true,
	}

	rec, err := s.store.GetSampleScoped(ctx, scope)
	if err == nil && rec != nil {
		res.Status = "ready"
		res.ProjectKey = rec.ProjectKey
		res.IssueKey = rec.IssueKey
		res.IssueID = rec.IssueID
		res.IssueURL = "/browse/" + url.PathEscape(rec.IssueKey)
		res.Service = rec.Service
		res.ActiveDeployment = rec.ActiveDeployment
		res.EnvironmentState = rec.EnvironmentState
		res.UpdatedAt = rec.UpdatedAt.UTC().Format(time.RFC3339)

		if userToken != "" && apiBaseURL != "" {
			exists, attSet, err := s.getIssueState(ctx, apiBaseURL, userToken, rec.IssueKey)
			if err == nil && exists {
				res.Attachments = orderedExisting(attSet)
			} else if err == nil && !exists {
				res.Status = "missing_in_jira"
				res.Message = fmt.Sprintf("Previously generated sample issue %s no longer exists in Jira; click Load or Reset to recreate it.", rec.IssueKey)
			}
		}
	}
	if projErr != nil {
		res.Message = projErr.Error()
	}
	return res, projErr
}

// Load creates a sample Jira issue with all four evidence attachments in requestedProjectKey
// (or the first accessible project if empty) and initializes simulated environment state.
// If the user already has a healthy sample issue in the same project, it idempotently refreshes
// missing attachments and returns the existing issue instead of spamming duplicates.
func (s *Service) Load(ctx context.Context, scope store.Scope, apiBaseURL, userToken, requestedProjectKey string) (*Result, error) {
	return s.ensureSample(ctx, scope, apiBaseURL, userToken, strings.TrimSpace(requestedProjectKey), false)
}

// Reset idempotently restores the user's sample Jira issue description, ensures all four
// attachments exist without duplicating them, cancels any active task on that sample issue,
// and restores simulated sample state to its original baseline. Recreates the issue if deleted.
func (s *Service) Reset(ctx context.Context, scope store.Scope, apiBaseURL, userToken, requestedProjectKey string) (*Result, error) {
	return s.ensureSample(ctx, scope, apiBaseURL, userToken, strings.TrimSpace(requestedProjectKey), true)
}

func (s *Service) ensureSample(
	ctx context.Context,
	scope store.Scope,
	apiBaseURL, userToken, requestedProjectKey string,
	isReset bool,
) (*Result, error) {
	if strings.TrimSpace(userToken) == "" {
		return nil, ErrMissingUserToken
	}
	if strings.TrimSpace(apiBaseURL) == "" {
		return nil, fmt.Errorf("missing verified apiBaseUrl")
	}

	dataset, err := s.LoadDataset()
	if err != nil {
		return nil, err
	}

	projects, err := s.listProjects(ctx, apiBaseURL, userToken)
	if err != nil {
		return nil, err
	}

	existingRec, _ := s.store.GetSampleScoped(ctx, scope)
	targetProject := requestedProjectKey
	if targetProject == "" && existingRec != nil && existingRec.ProjectKey != "" {
		targetProject = existingRec.ProjectKey
	}
	if targetProject == "" {
		if len(projects) == 0 {
			return nil, ErrNoAccessibleProjects
		}
		targetProject = projects[0].Key
	}

	var issueKey, issueID string
	var existingAttachments map[string]bool
	created := false

	// Reuse existing Jira issue if it still exists and belongs to targetProject.
	if existingRec != nil && existingRec.IssueKey != "" &&
		(requestedProjectKey == "" || strings.EqualFold(existingRec.ProjectKey, targetProject)) {
		exists, atts, err := s.getIssueState(ctx, apiBaseURL, userToken, existingRec.IssueKey)
		if err != nil {
			return nil, err
		}
		if exists {
			issueKey = existingRec.IssueKey
			issueID = existingRec.IssueID
			existingAttachments = atts
			targetProject = existingRec.ProjectKey
		}
	}

	adfDoc := buildSampleADF(dataset.IssueText)
	if issueKey == "" {
		issueTypeName, err := s.resolveIssueType(ctx, apiBaseURL, userToken, targetProject)
		if err != nil {
			return nil, err
		}
		issueKey, issueID, err = s.createIssue(ctx, apiBaseURL, userToken, targetProject, issueTypeName, s.cfg.IssueSummary, adfDoc, s.cfg.IssueLabel)
		if err != nil {
			return nil, err
		}
		existingAttachments = make(map[string]bool)
		created = true
	} else {
		if err := s.updateIssue(ctx, apiBaseURL, userToken, issueKey, s.cfg.IssueSummary, adfDoc); err != nil {
			return nil, err
		}
	}

	presentAttachments, err := s.uploadMissingAttachments(ctx, apiBaseURL, userToken, issueKey, dataset.Attachments, existingAttachments)
	if err != nil {
		return nil, err
	}

	// Cancel any active/INPUT_REQUIRED tasks for this sample issue so the panel and Rovo return cleanly to Ready.
	if err := s.cancelActiveSampleTasks(ctx, scope, issueKey); err != nil {
		return nil, err
	}

	now := time.Now().UTC()
	rec := &store.SampleRecord{
		InstallationID:   scope.InstallationID,
		CloudID:          scope.CloudID,
		UserAccountID:    scope.UserAccountID,
		ProjectKey:       targetProject,
		IssueKey:         issueKey,
		IssueID:          issueID,
		Service:          dataset.Service,
		ActiveDeployment: dataset.Deployment,
		EnvironmentState: s.cfg.DefaultEnvState,
		ResetAt:          now,
		UpdatedAt:        now,
	}
	if err := s.store.UpsertSampleScoped(ctx, scope, rec); err != nil {
		return nil, fmt.Errorf("failed to persist sample state: %w", err)
	}

	status := "reset"
	msg := fmt.Sprintf("Sample issue %s and simulated environment reset to %s (%s).", issueKey, dataset.Deployment, s.cfg.DefaultEnvState)
	if created {
		status = "created"
		msg = fmt.Sprintf("Created sample issue %s with 4 attachments and initialized simulated state (%s).", issueKey, dataset.Deployment)
	} else if !isReset {
		status = "loaded"
		msg = fmt.Sprintf("Verified sample issue %s and restored matching simulated state (%s).", issueKey, dataset.Deployment)
	}

	return &Result{
		Status:           status,
		Installed:        true,
		ProjectKey:       targetProject,
		IssueKey:         issueKey,
		IssueID:          issueID,
		IssueURL:         "/browse/" + url.PathEscape(issueKey),
		Service:          dataset.Service,
		ActiveDeployment: dataset.Deployment,
		EnvironmentState: s.cfg.DefaultEnvState,
		Attachments:      presentAttachments,
		Projects:         projects,
		SimulatedOnly:    true,
		Message:          msg,
		UpdatedAt:        now.Format(time.RFC3339),
	}, nil
}

func (s *Service) cancelActiveSampleTasks(ctx context.Context, scope store.Scope, issueKey string) error {
	tasks, err := s.store.ListTasksScoped(ctx, scope)
	if err != nil {
		return err
	}
	for _, t := range tasks {
		if a2a.IsTerminal(t.State) {
			continue
		}
		if matchesIssueKey(t, issueKey) {
			_, _ = s.store.CancelTaskScoped(ctx, scope, t.ID)
		}
	}
	return nil
}

func matchesIssueKey(t *store.TaskRecord, issueKey string) bool {
	if t == nil || t.Metadata == nil || issueKey == "" {
		return false
	}
	if k, _ := t.Metadata["issueKey"].(string); strings.EqualFold(k, issueKey) {
		return true
	}
	if snap, ok := t.Metadata["panelSnapshot"].(map[string]interface{}); ok {
		if k, _ := snap["issueKey"].(string); strings.EqualFold(k, issueKey) {
			return true
		}
	}
	return false
}

func orderedExisting(attSet map[string]bool) []string {
	var out []string
	for _, name := range RequiredAttachments {
		if attSet[name] {
			out = append(out, name)
		}
	}
	return out
}

func (s *Service) listProjects(ctx context.Context, apiBaseURL, userToken string) ([]ProjectOption, error) {
	if strings.TrimSpace(userToken) == "" {
		return nil, ErrMissingUserToken
	}
	endpoint := strings.TrimRight(apiBaseURL, "/") + "/rest/api/3/project/search?maxResults=25&orderBy=name"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+userToken)
	req.Header.Set("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed listing Jira projects: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, formatJiraError("list projects", resp)
	}

	var payload struct {
		Values []ProjectOption `json:"values"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("failed decoding project list: %w", err)
	}
	return payload.Values, nil
}

func (s *Service) resolveIssueType(ctx context.Context, apiBaseURL, userToken, projectKey string) (string, error) {
	endpoint := fmt.Sprintf("%s/rest/api/3/project/%s", strings.TrimRight(apiBaseURL, "/"), url.PathEscape(projectKey))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+userToken)
	req.Header.Set("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("failed reading Jira project metadata: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return "", formatJiraError("inspect project issue types", resp)
	}

	var proj struct {
		IssueTypes []struct {
			Name    string `json:"name"`
			Subtask bool   `json:"subtask"`
		} `json:"issueTypes"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&proj); err != nil {
		return "", fmt.Errorf("failed decoding project metadata: %w", err)
	}

	var nonSubtasks []string
	for _, it := range proj.IssueTypes {
		if !it.Subtask && strings.TrimSpace(it.Name) != "" {
			nonSubtasks = append(nonSubtasks, it.Name)
		}
	}
	for _, preferred := range s.cfg.PreferredIssueTypes {
		for _, avail := range nonSubtasks {
			if strings.EqualFold(strings.TrimSpace(preferred), strings.TrimSpace(avail)) {
				return avail, nil
			}
		}
	}
	if len(nonSubtasks) > 0 {
		return nonSubtasks[0], nil
	}
	return "Task", nil
}

func (s *Service) getIssueState(ctx context.Context, apiBaseURL, userToken, issueKey string) (bool, map[string]bool, error) {
	endpoint := fmt.Sprintf("%s/rest/api/3/issue/%s?fields=attachment,summary", strings.TrimRight(apiBaseURL, "/"), url.PathEscape(issueKey))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return false, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+userToken)
	req.Header.Set("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return false, nil, fmt.Errorf("failed querying Jira issue %s: %w", issueKey, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return false, nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return false, nil, formatJiraError("read issue "+issueKey, resp)
	}

	var issue struct {
		Fields struct {
			Attachment []struct {
				Filename string `json:"filename"`
			} `json:"attachment"`
		} `json:"fields"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&issue); err != nil {
		return false, nil, fmt.Errorf("failed decoding Jira issue state: %w", err)
	}
	atts := make(map[string]bool, len(issue.Fields.Attachment))
	for _, a := range issue.Fields.Attachment {
		atts[a.Filename] = true
	}
	return true, atts, nil
}

func (s *Service) createIssue(
	ctx context.Context,
	apiBaseURL, userToken, projectKey, issueTypeName, summary string,
	adfDesc map[string]interface{},
	label string,
) (string, string, error) {
	bodyMap := map[string]interface{}{
		"fields": map[string]interface{}{
			"project":     map[string]string{"key": projectKey},
			"summary":     summary,
			"issuetype":   map[string]string{"name": issueTypeName},
			"labels":      []string{label},
			"description": adfDesc,
		},
	}
	raw, _ := json.Marshal(bodyMap)

	endpoint := strings.TrimRight(apiBaseURL, "/") + "/rest/api/3/issue"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return "", "", err
	}
	req.Header.Set("Authorization", "Bearer "+userToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return "", "", fmt.Errorf("failed creating Jira sample issue: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusOK {
		return "", "", formatJiraError("create sample issue in project "+projectKey, resp)
	}

	var created struct {
		ID  string `json:"id"`
		Key string `json:"key"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&created); err != nil {
		return "", "", fmt.Errorf("failed decoding created Jira issue response: %w", err)
	}
	return created.Key, created.ID, nil
}

func (s *Service) updateIssue(
	ctx context.Context,
	apiBaseURL, userToken, issueKey, summary string,
	adfDesc map[string]interface{},
) error {
	bodyMap := map[string]interface{}{
		"fields": map[string]interface{}{
			"summary":     summary,
			"description": adfDesc,
		},
	}
	raw, _ := json.Marshal(bodyMap)

	endpoint := fmt.Sprintf("%s/rest/api/3/issue/%s", strings.TrimRight(apiBaseURL, "/"), url.PathEscape(issueKey))
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, endpoint, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+userToken)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := s.client.Do(req)
	if err != nil {
		return fmt.Errorf("failed updating sample issue %s: %w", issueKey, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		return formatJiraError("reset sample issue "+issueKey, resp)
	}
	return nil
}

func (s *Service) uploadMissingAttachments(
	ctx context.Context,
	apiBaseURL, userToken, issueKey string,
	files map[string][]byte,
	existing map[string]bool,
) ([]string, error) {
	present := make(map[string]bool, len(RequiredAttachments))
	for name, ok := range existing {
		if ok {
			present[name] = true
		}
	}

	endpoint := fmt.Sprintf("%s/rest/api/3/issue/%s/attachments", strings.TrimRight(apiBaseURL, "/"), url.PathEscape(issueKey))
	for _, name := range RequiredAttachments {
		if present[name] {
			continue
		}
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		part, err := mw.CreateFormFile("file", name)
		if err != nil {
			return nil, err
		}
		if _, err := part.Write(files[name]); err != nil {
			return nil, err
		}
		if err := mw.Close(); err != nil {
			return nil, err
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &buf)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+userToken)
		req.Header.Set("X-Atlassian-Token", "no-check")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Content-Type", mw.FormDataContentType())

		resp, err := s.client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("failed uploading attachment %s: %w", name, err)
		}
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
			err := formatJiraError("attach "+name+" to "+issueKey, resp)
			resp.Body.Close()
			return nil, err
		}
		resp.Body.Close()
		present[name] = true
	}

	out := orderedExisting(present)
	sort.Strings(out)
	return out, nil
}

func formatJiraError(action string, resp *http.Response) error {
	bodyBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
	detail := strings.TrimSpace(string(bodyBytes))
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return fmt.Errorf("%w (%s returned HTTP %d — confirm app consent/upgrade for write:jira-work and project permissions): %s",
			ErrJiraPermission, action, resp.StatusCode, detail)
	}
	return fmt.Errorf("jira API error while trying to %s (HTTP %d): %s", action, resp.StatusCode, detail)
}

func buildSampleADF(issueText string) map[string]interface{} {
	return map[string]interface{}{
		"version": 1,
		"type":    "doc",
		"content": []map[string]interface{}{
			{
				"type": "paragraph",
				"content": []map[string]interface{}{
					{
						"type": "text",
						"text": "Simulated incident created by Quorum Sample Incident Generator. Attached files: metrics.csv, logs.jsonl, runbook.md, and checks.json.",
					},
				},
			},
			{
				"type":  "codeBlock",
				"attrs": map[string]string{"language": "text"},
				"content": []map[string]interface{}{
					{
						"type": "text",
						"text": issueText,
					},
				},
			},
			{
				"type": "paragraph",
				"content": []map[string]interface{}{
					{
						"type": "text",
						"text": "Ask @Quorum in Rovo Chat to investigate this work item, review evidence in the Quorum panel, and use the single-use typed command to simulate rollback.",
					},
				},
			},
		},
	}
}
