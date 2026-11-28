package inputs_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"quorum/agent/internal/inputs"
	"quorum/agent/internal/specialists"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func makeHTTPResp(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     make(http.Header),
		Body:       io.NopCloser(bytes.NewBufferString(body)),
	}
}

func TestParseQuorumContext(t *testing.T) {
	t.Run("parses valid context block", func(t *testing.T) {
		desc := "Outage reported\n\nQuorum context\nservice: checkout-api\ndeployment: release-2.8.1\ndeployed_at: 2026-12-01T09:12:00Z\n"
		parsed := inputs.ParseQuorumContext(desc)
		if parsed.Service != "checkout-api" || parsed.Deployment != "release-2.8.1" {
			t.Fatalf("unexpected parsed context: %+v", parsed)
		}
		if parsed.DeployedAt.Format(time.RFC3339) != "2026-12-01T09:12:00Z" {
			t.Errorf("unexpected deployed_at: %v", parsed.DeployedAt)
		}
		if len(parsed.Unknowns) != 0 {
			t.Errorf("expected 0 unknowns, got %+v", parsed.Unknowns)
		}
	})

	t.Run("missing fields become explicit unknowns", func(t *testing.T) {
		parsed := inputs.ParseQuorumContext("service: checkout-api\n")
		if parsed.Service != "checkout-api" {
			t.Errorf("expected service checkout-api, got %s", parsed.Service)
		}
		if len(parsed.Unknowns) != 2 {
			t.Fatalf("expected 2 unknowns (deployment, deployed_at), got %+v", parsed.Unknowns)
		}
	})
}

func TestJiraAdapter_SuccessAndPermissionFailures(t *testing.T) {
	t.Run("loads ADF issue and permitted attachments", func(t *testing.T) {
		client := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if got := r.Header.Get("Authorization"); got != "Bearer user-oauth-123" {
					t.Fatalf("expected user OAuth token, got %q", got)
				}
				switch {
				case strings.Contains(r.URL.Path, "/rest/api/3/issue/CX-13"):
					return makeHTTPResp(http.StatusOK, `{
						"key": "CX-13",
						"fields": {
							"summary": "Checkout 500 spike",
							"labels": ["incident"],
							"description": {
								"type": "doc",
								"content": [
									{"type": "paragraph", "content": [{"type": "text", "text": "service: checkout-api"}]},
									{"type": "paragraph", "content": [{"type": "text", "text": "deployment: release-2.8.1"}]},
									{"type": "paragraph", "content": [{"type": "text", "text": "deployed_at: 2026-12-01T09:12:00Z"}]}
								]
							},
							"attachment": [
								{"filename": "metrics.csv", "size": 20, "content": "https://api.atlassian.com/ex/jira/c1/rest/api/3/attachment/content/1"},
								{"filename": "logs.jsonl", "size": 18, "content": "https://api.atlassian.com/ex/jira/c1/rest/api/3/attachment/content/2"},
								{"filename": "evil.txt", "size": 10, "content": "https://evil.example.com/payload"}
							]
						}
					}`), nil
				case strings.HasSuffix(r.URL.Path, "/content/1"):
					return makeHTTPResp(http.StatusOK, "timestamp,error_rate\n"), nil
				case strings.HasSuffix(r.URL.Path, "/content/2"):
					return makeHTTPResp(http.StatusForbidden, "forbidden"), nil
				default:
					return makeHTTPResp(http.StatusNotFound, "not found"), nil
				}
			}),
		}

		adapter := inputs.NewJiraAdapterWithClient(client, 1024)
		bundle, err := adapter.Fetch(context.Background(), inputs.IssueRequest{
			IssueKey:       "CX-13",
			ApiBaseUrl:     "https://api.atlassian.com/ex/jira/c1",
			UserOAuthToken: "user-oauth-123",
			TargetFiles:    []string{"metrics.csv", "logs.jsonl", "runbook.md"},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if bundle.Service != "checkout-api" || bundle.Deployment != "release-2.8.1" {
			t.Errorf("unexpected context: %+v", bundle)
		}
		if string(bundle.Attachments["metrics.csv"]) != "timestamp,error_rate\n" {
			t.Errorf("expected metrics.csv loaded, got %q", bundle.Attachments["metrics.csv"])
		}
		if _, exists := bundle.Attachments["logs.jsonl"]; exists {
			t.Error("forbidden logs.jsonl should not be in Attachments")
		}

		// Verify typed findings for 403 logs.jsonl and missing runbook.md
		var sawPermDenied, sawNotFound bool
		for _, iss := range bundle.AccessIssues {
			if iss.Locator == "logs.jsonl" && iss.Type == inputs.AccessPermissionDenied {
				sawPermDenied = true
			}
			if iss.Locator == "runbook.md" && iss.Type == inputs.AccessNotFound {
				sawNotFound = true
			}
		}
		if !sawPermDenied || !sawNotFound {
			t.Fatalf("expected typed permission_denied & not_found issues, got %+v", bundle.AccessIssues)
		}
	})

	t.Run("issue 403 becomes typed permission_denied without system-token fallback", func(t *testing.T) {
		client := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				return makeHTTPResp(http.StatusForbidden, "forbidden"), nil
			}),
		}
		adapter := inputs.NewJiraAdapterWithClient(client, 1024)
		bundle, err := adapter.Fetch(context.Background(), inputs.IssueRequest{
			IssueKey:       "SEC-99",
			ApiBaseUrl:     "https://api.atlassian.com/ex/jira/c1",
			UserOAuthToken: "user-oauth-123",
		})
		if err != nil {
			t.Fatalf("expected typed issue rather than error, got %v", err)
		}
		if len(bundle.AccessIssues) != 1 || bundle.AccessIssues[0].Type != inputs.AccessPermissionDenied {
			t.Fatalf("expected 1 permission_denied issue, got %+v", bundle.AccessIssues)
		}
	})

	t.Run("oversized attachment is capped with AccessSizeExceeded", func(t *testing.T) {
		client := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if strings.Contains(r.URL.Path, "/issue/") {
					return makeHTTPResp(http.StatusOK, `{
						"key": "CX-14",
						"fields": {
							"attachment": [{"filename": "metrics.csv", "size": 500, "content": "https://api.atlassian.com/ex/jira/c1/att/1"}]
						}
					}`), nil
				}
				return makeHTTPResp(http.StatusOK, strings.Repeat("a", 500)), nil
			}),
		}
		adapter := inputs.NewJiraAdapterWithClient(client, 64)
		bundle, err := adapter.Fetch(context.Background(), inputs.IssueRequest{
			IssueKey:       "CX-14",
			ApiBaseUrl:     "https://api.atlassian.com/ex/jira/c1",
			UserOAuthToken: "tok",
			TargetFiles:    []string{"metrics.csv"},
		})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if len(bundle.AccessIssues) != 1 || bundle.AccessIssues[0].Type != inputs.AccessSizeExceeded {
			t.Fatalf("expected size_exceeded issue, got %+v", bundle.AccessIssues)
		}
	})
}

type echoSpecialist struct{}

func (e *echoSpecialist) ID() string          { return "echo-spec" }
func (e *echoSpecialist) Role() specialists.Role { return specialists.RoleTelemetry }
func (e *echoSpecialist) Investigate(_ context.Context, in specialists.Input) (specialists.Result, error) {
	return specialists.Result{
		SpecialistID: e.ID(),
		Role:         e.Role(),
		Health:       specialists.HealthSucceeded,
		Findings: []specialists.Finding{
			{Claim: in.Service + ":" + string(in.Attachments["metrics.csv"])},
		},
	}, nil
}

func TestProviderParity_FixtureAndJiraRunSameSpecialist(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, "issue.txt"), []byte("service: checkout-api\ndeployment: release-2.8.1\ndeployed_at: 2026-12-01T09:12:00Z\n"), 0644)
	_ = os.WriteFile(filepath.Join(dir, "metrics.csv"), []byte("ok-data"), 0644)

	var fixProvider inputs.InputProvider = inputs.NewFixtureAdapter(dir, 1024)
	fixBundle, err := fixProvider.Fetch(context.Background(), inputs.IssueRequest{
		IssueKey:    "CX-13",
		TargetFiles: []string{"metrics.csv"},
	})
	if err != nil {
		t.Fatalf("fixture fetch failed: %v", err)
	}

	jiraClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "/issue/") {
				return makeHTTPResp(http.StatusOK, `{
					"key": "CX-13",
					"fields": {
						"description": "service: checkout-api\ndeployment: release-2.8.1\ndeployed_at: 2026-12-01T09:12:00Z\n",
						"attachment": [{"filename": "metrics.csv", "size": 7, "content": "https://api.atlassian.com/ex/jira/c1/att/1"}]
					}
				}`), nil
			}
			return makeHTTPResp(http.StatusOK, "ok-data"), nil
		}),
	}
	var jiraProvider inputs.InputProvider = inputs.NewJiraAdapterWithClient(jiraClient, 1024)
	jiraBundle, err := jiraProvider.Fetch(context.Background(), inputs.IssueRequest{
		IssueKey:       "CX-13",
		ApiBaseUrl:     "https://api.atlassian.com/ex/jira/c1",
		UserOAuthToken: "tok",
		TargetFiles:    []string{"metrics.csv"},
	})
	if err != nil {
		t.Fatalf("jira fetch failed: %v", err)
	}

	spec := &echoSpecialist{}
	resFix, _ := spec.Investigate(context.Background(), fixBundle.ToSpecialistInput("t1", "c1"))
	resJira, _ := spec.Investigate(context.Background(), jiraBundle.ToSpecialistInput("t1", "c1"))

	if resFix.Findings[0].Claim != resJira.Findings[0].Claim || resFix.Findings[0].Claim != "checkout-api:ok-data" {
		t.Fatalf("expected identical specialist output from both adapters, got fix=%q jira=%q",
			resFix.Findings[0].Claim, resJira.Findings[0].Claim)
	}
}
