// Package auth provides authentication, authorization, and cryptographic token verification
// for Quorum.
//
// This file (context.go) defines CallerIdentity and request-context helpers so downstream
// protocol handlers, state machines, and storage layers can enforce strict tenant and
// user ownership without ever trusting unverified request payload fields.
package auth

import "context"

type callerContextKey struct{}
type userOAuthTokenKey struct{}

// CallerIdentity holds the verified tenant and authenticated user identity for an
// inbound request. InstallationID and CloudID come exclusively from verified FIT claims;
// UserAccountID comes exclusively from Jira GET /rest/api/3/myself via x-forge-oauth-user.
type CallerIdentity struct {
	InstallationID  string
	CloudID         string
	UserAccountID   string
	ApiBaseUrl      string
	EnvironmentType string
}

// WithCaller attaches a verified CallerIdentity to ctx.
func WithCaller(ctx context.Context, caller *CallerIdentity) context.Context {
	if caller == nil {
		return ctx
	}
	return context.WithValue(ctx, callerContextKey{}, caller)
}

// CallerFromContext extracts the verified CallerIdentity from ctx, if present.
func CallerFromContext(ctx context.Context) (*CallerIdentity, bool) {
	if ctx == nil {
		return nil, false
	}
	caller, ok := ctx.Value(callerContextKey{}).(*CallerIdentity)
	return caller, ok && caller != nil
}

// WithUserOAuthToken attaches the invoking user's x-forge-oauth-user token to ctx
// for downstream user-scoped Jira REST reads. Never log or serialize this value.
func WithUserOAuthToken(ctx context.Context, token string) context.Context {
	if token == "" {
		return ctx
	}
	return context.WithValue(ctx, userOAuthTokenKey{}, token)
}

// UserOAuthTokenFromContext extracts the invoking user's OAuth token from ctx, if present.
func UserOAuthTokenFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	tok, _ := ctx.Value(userOAuthTokenKey{}).(string)
	return tok
}
