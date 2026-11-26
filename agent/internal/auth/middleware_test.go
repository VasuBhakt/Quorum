package auth_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"quorum/agent/internal/auth"
)

type stubUserResolver struct {
	user *auth.JiraUser
	err  error
}

func (s *stubUserResolver) ResolveUser(_ context.Context, _ string, token string) (*auth.JiraUser, error) {
	if token == "" {
		return nil, auth.ErrMissingUserToken
	}
	if s.err != nil {
		return nil, s.err
	}
	return s.user, nil
}

func TestSecurityMiddleware(t *testing.T) {
	privKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate RSA key: %v", err)
	}
	keyProvider := &mockKeyProvider{
		keys: map[string]*rsa.PublicKey{"test-kid": &privKey.PublicKey},
	}
	const appID = "ari:cloud:ecosystem::app/test-app-id"

	buildFIT := func() string {
		return generateTestToken(t, privKey, "test-kid", nil, nil)
	}

	okHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		caller, ok := auth.CallerFromContext(r.Context())
		if !ok {
			t.Fatal("expected CallerIdentity in context")
		}
		buf := make([]byte, 256)
		n, readErr := r.Body.Read(buf)
		if readErr != nil && readErr.Error() != "EOF" {
			if strings.Contains(readErr.Error(), "http: request body too large") {
				http.Error(w, "too large", http.StatusRequestEntityTooLarge)
				return
			}
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"user":      caller.UserAccountID,
			"cloud":     caller.CloudID,
			"install":   caller.InstallationID,
			"bodyBytes": n,
		})
	})

	validator := auth.NewFITValidator(appID, keyProvider, false)

	t.Run("valid FIT and user token injects CallerIdentity", func(t *testing.T) {
		mw := auth.NewSecurityMiddleware(
			validator,
			&stubUserResolver{user: &auth.JiraUser{AccountID: "acct-alice", Active: true}},
			auth.NewRateLimiter(10, 10),
			auth.SecurityConfig{MaxRequestBodyBytes: 1024},
		)

		req := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(`{"hello":"world"}`))
		req.Header.Set("Authorization", "Bearer "+buildFIT())
		req.Header.Set("x-forge-oauth-user", "user-oauth-tok")
		w := httptest.NewRecorder()

		mw.Wrap(okHandler).ServeHTTP(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d: %s", w.Code, w.Body.String())
		}
		if !strings.Contains(w.Body.String(), `"user":"acct-alice"`) {
			t.Errorf("expected acct-alice in response, got %s", w.Body.String())
		}
	})

	t.Run("missing x-forge-oauth-user fails closed with 401", func(t *testing.T) {
		mw := auth.NewSecurityMiddleware(
			validator,
			&stubUserResolver{user: &auth.JiraUser{AccountID: "acct-alice", Active: true}},
			nil,
			auth.SecurityConfig{MaxRequestBodyBytes: 1024},
		)

		req := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(`{}`))
		req.Header.Set("Authorization", "Bearer "+buildFIT())
		w := httptest.NewRecorder()

		mw.Wrap(okHandler).ServeHTTP(w, req)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized when user token missing, got %d", w.Code)
		}
	})

	t.Run("/myself error fails closed with 401", func(t *testing.T) {
		mw := auth.NewSecurityMiddleware(
			validator,
			&stubUserResolver{err: errors.New("401 from jira")},
			nil,
			auth.SecurityConfig{MaxRequestBodyBytes: 1024},
		)

		req := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(`{}`))
		req.Header.Set("Authorization", "Bearer "+buildFIT())
		req.Header.Set("x-forge-oauth-user", "bad-tok")
		w := httptest.NewRecorder()

		mw.Wrap(okHandler).ServeHTTP(w, req)

		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 Unauthorized on /myself failure, got %d", w.Code)
		}
	})

	t.Run("rate limiter rejects burst beyond limit with 429", func(t *testing.T) {
		mw := auth.NewSecurityMiddleware(
			validator,
			&stubUserResolver{user: &auth.JiraUser{AccountID: "acct-flood", Active: true}},
			auth.NewRateLimiter(1, 2),
			auth.SecurityConfig{MaxRequestBodyBytes: 1024},
		)

		tok := buildFIT()
		for i := 0; i < 3; i++ {
			req := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(`{}`))
			req.Header.Set("Authorization", "Bearer "+tok)
			req.Header.Set("x-forge-oauth-user", "tok")
			w := httptest.NewRecorder()
			mw.Wrap(okHandler).ServeHTTP(w, req)

			if i < 2 && w.Code != http.StatusOK {
				t.Fatalf("request %d expected 200 OK, got %d", i, w.Code)
			}
			if i == 2 && w.Code != http.StatusTooManyRequests {
				t.Fatalf("request %d expected 429 Too Many Requests, got %d", i, w.Code)
			}
		}
	})

	t.Run("oversized body is capped with 413", func(t *testing.T) {
		mw := auth.NewSecurityMiddleware(
			validator,
			&stubUserResolver{user: &auth.JiraUser{AccountID: "acct-big", Active: true}},
			nil,
			auth.SecurityConfig{MaxRequestBodyBytes: 16},
		)

		req := httptest.NewRequest(http.MethodPost, "/a2a/json-rpc", bytes.NewBufferString(strings.Repeat("A", 100)))
		req.Header.Set("Authorization", "Bearer "+buildFIT())
		req.Header.Set("x-forge-oauth-user", "tok")
		w := httptest.NewRecorder()

		mw.Wrap(okHandler).ServeHTTP(w, req)

		if w.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("expected 413 Request Entity Too Large, got %d", w.Code)
		}
	})
}
