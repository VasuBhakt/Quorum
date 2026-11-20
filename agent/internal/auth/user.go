// Package auth provides authentication, authorization, and cryptographic token verification
// for Quorum. It verifies Forge Invocation Tokens (FIT) using Atlassian's official JWKS
// and resolves the authenticated Jira user using the user-delegated OAuth token.
package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

var (
	ErrMissingUserToken  = errors.New("missing x-forge-oauth-user header")
	ErrUserCallFailed    = errors.New("failed calling Jira GET /rest/api/3/myself")
	ErrUserInactive      = errors.New("authenticated Jira user account is inactive")
	ErrAccountIDMismatch = errors.New("authenticated user does not match expected context owner")
)

// JiraUser represents the identity resolved from Jira Cloud's GET /rest/api/3/myself.
type JiraUser struct {
	AccountID    string `json:"accountId"`
	AccountType  string `json:"accountType"`
	DisplayName  string `json:"displayName"`
	EmailAddress string `json:"emailAddress"`
	Active       bool   `json:"active"`
	TimeZone     string `json:"timeZone"`
}

// UserResolver defines the interface for resolving the active user through Jira REST API.
type UserResolver interface {
	ResolveUser(ctx context.Context, apiBaseUrl, userOAuthToken string) (*JiraUser, error)
}

// JiraUserResolver implements UserResolver by issuing an authenticated HTTP GET to Jira.
type JiraUserResolver struct {
	client *http.Client
}

// NewJiraUserResolver creates a resolver with a configurable HTTP client and timeout.
func NewJiraUserResolver(timeout time.Duration) *JiraUserResolver {
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	return &JiraUserResolver{
		client: &http.Client{Timeout: timeout},
	}
}

// NewJiraUserResolverWithClient creates a resolver with a custom HTTP client (useful for testing).
func NewJiraUserResolverWithClient(client *http.Client) *JiraUserResolver {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &JiraUserResolver{
		client: client,
	}
}

// ResolveUser queries Jira /rest/api/3/myself using the user's delegated OAuth token.
func (r *JiraUserResolver) ResolveUser(ctx context.Context, apiBaseUrl, userOAuthToken string) (*JiraUser, error) {
	if strings.TrimSpace(userOAuthToken) == "" {
		return nil, ErrMissingUserToken
	}

	endpoint := strings.TrimRight(apiBaseUrl, "/") + "/rest/api/3/myself"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+strings.TrimPrefix(userOAuthToken, "Bearer "))
	req.Header.Set("Accept", "application/json")

	resp, err := r.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUserCallFailed, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: status %d from %s", ErrUserCallFailed, resp.StatusCode, endpoint)
	}

	var user JiraUser
	if err := json.NewDecoder(resp.Body).Decode(&user); err != nil {
		return nil, fmt.Errorf("failed to decode Jira user response: %w", err)
	}

	if user.AccountID == "" {
		return nil, fmt.Errorf("jira response did not contain accountId")
	}

	return &user, nil
}
