package auth_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"quorum/agent/internal/auth"
)

// roundTripperFunc is an in-memory http.RoundTripper that requires no network socket.
type roundTripperFunc func(req *http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestJiraUserResolver(t *testing.T) {
	tests := []struct {
		name              string
		token             string
		mockStatus        int
		mockBody          string
		expectedErr       bool
		expectedAccountID string
	}{
		{
			name:        "missing user token returns ErrMissingUserToken",
			token:       "",
			expectedErr: true,
		},
		{
			name:       "successful user resolution",
			token:      "valid-oauth-token-123",
			mockStatus: http.StatusOK,
			mockBody: `{
				"accountId": "712020:0592c12f-8794-41df-9348-94d2ba64a226",
				"accountType": "atlassian",
				"displayName": "Swastik Bose",
				"emailAddress": "cpswastik31@gmail.com",
				"active": true,
				"timeZone": "Asia/Kolkata"
			}`,
			expectedErr:       false,
			expectedAccountID: "712020:0592c12f-8794-41df-9348-94d2ba64a226",
		},
		{
			name:        "upstream 401 unauthorized returns error",
			token:       "expired-token",
			mockStatus:  http.StatusUnauthorized,
			mockBody:    `{"errorMessages":["Unauthorized"]}`,
			expectedErr: true,
		},
		{
			name:        "upstream 403 forbidden returns error",
			token:       "insufficient-scope-token",
			mockStatus:  http.StatusForbidden,
			mockBody:    `{"errorMessages":["Forbidden: Scope read:jira-user required"]}`,
			expectedErr: true,
		},
		{
			name:        "malformed json returns error",
			token:       "valid-token",
			mockStatus:  http.StatusOK,
			mockBody:    `{invalid json`,
			expectedErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			mockClient := &http.Client{
				Timeout: 2 * time.Second,
				Transport: roundTripperFunc(func(req *http.Request) (*http.Response, error) {
					if req.URL.Path != "/ex/jira/test-cloud-id/rest/api/3/myself" {
						t.Errorf("unexpected path: %s", req.URL.Path)
					}
					if req.Header.Get("Authorization") != "Bearer "+tt.token {
						t.Errorf("unexpected Authorization header: %s", req.Header.Get("Authorization"))
					}
					return &http.Response{
						StatusCode: tt.mockStatus,
						Header:     make(http.Header),
						Body:       io.NopCloser(bytes.NewBufferString(tt.mockBody)),
					}, nil
				}),
			}

			resolver := auth.NewJiraUserResolverWithClient(mockClient)
			user, err := resolver.ResolveUser(context.Background(), "https://api.atlassian.com/ex/jira/test-cloud-id", tt.token)

			if tt.expectedErr {
				if err == nil {
					t.Fatalf("expected error, got nil")
				}
			} else {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if user == nil {
					t.Fatal("expected non-nil user")
				}
				if user.AccountID != tt.expectedAccountID {
					t.Errorf("expected accountId %q, got %q", tt.expectedAccountID, user.AccountID)
				}
				if !user.Active {
					t.Errorf("expected user to be active")
				}
			}
		})
	}
}
