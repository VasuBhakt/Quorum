// Package auth provides authentication, authorization, and cryptographic token verification
// for Quorum.
//
// This file (middleware.go) implements the fail-closed HTTP security middleware for A2A
// endpoints:
//  1. Verify Forge Invocation Token (FIT) via JWKS, issuer, audience, app.id, exp/nbf.
//  2. Resolve the invoking Jira user via x-forge-oauth-user + GET /rest/api/3/myself.
//     (Never relies on FIT principal claim or appSystemToken.)
//  3. Enforce per-caller rate limiting.
//  4. Enforce maximum request body size via http.MaxBytesReader.
//  5. Inject verified CallerIdentity into request context for downstream owner checks.
package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
)

// SecurityConfig holds runtime security controls for the A2A HTTP middleware.
type SecurityConfig struct {
	MaxRequestBodyBytes int64
	SkipFITVerification bool
}

// SecurityMiddleware wraps an HTTP handler with fail-closed FIT verification,
// installation auto-provisioning, user identity resolution, rate limiting, and body size capping.
type SecurityMiddleware struct {
	fitValidator *FITValidator
	userResolver UserResolver
	rateLimiter  *RateLimiter
	installStore InstallationStore
	cfg          SecurityConfig
}

// NewSecurityMiddleware builds a SecurityMiddleware.
func NewSecurityMiddleware(
	fitValidator *FITValidator,
	userResolver UserResolver,
	rateLimiter *RateLimiter,
	cfg SecurityConfig,
) *SecurityMiddleware {
	return &SecurityMiddleware{
		fitValidator: fitValidator,
		userResolver: userResolver,
		rateLimiter:  rateLimiter,
		cfg:          cfg,
	}
}

// WithInstallationStore attaches an InstallationStore for tenant auto-provisioning
// and uninstalled-site rejection.
func (m *SecurityMiddleware) WithInstallationStore(store InstallationStore) *SecurityMiddleware {
	m.installStore = store
	return m
}

type jsonRPCErrorEnvelope struct {
	JSONRPC string `json:"jsonrpc"`
	ID      any    `json:"id"`
	Error   struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeSecurityError(w http.ResponseWriter, httpStatus int, rpcCode int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(httpStatus)
	var env jsonRPCErrorEnvelope
	env.JSONRPC = "2.0"
	env.ID = nil
	env.Error.Code = rpcCode
	env.Error.Message = message
	_ = json.NewEncoder(w).Encode(env)
}

// Wrap returns an http.Handler that authenticates, rate-limits, and caps requests before invoking next.
func (m *SecurityMiddleware) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 1. Verify Forge Invocation Token (FIT). Never log raw token values.
		verifiedFIT, err := m.fitValidator.Validate(r.Context(), r.Header.Get("Authorization"))
		if err != nil {
			log.Printf("[AUTH REJECT] FIT verification failed: %v", err)
			writeSecurityError(w, http.StatusUnauthorized, -32000, fmt.Sprintf("Unauthorized: %v", err))
			return
		}

		// 1b. Installation check & zero-config auto-provisioning (P1-09 / ADR-014):
		// - If recorded as uninstalled (Active == false), fail closed.
		// - If not yet recorded, auto-provision from verified FIT claims so fresh sites work immediately.
		if m.installStore != nil && verifiedFIT.InstallationID != "" {
			inst, err := m.installStore.GetInstallation(r.Context(), verifiedFIT.InstallationID)
			if err != nil {
				if errors.Is(err, ErrInstallationNotFound) {
					_ = m.installStore.UpsertInstallation(r.Context(), &InstallationRecord{
						InstallationID:  verifiedFIT.InstallationID,
						CloudID:         verifiedFIT.CloudID,
						ApiBaseUrl:      verifiedFIT.ApiBaseUrl,
						EnvironmentType: verifiedFIT.EnvironmentType,
						Active:          true,
					})
					log.Printf("[AUTO-PROVISION] Provisioned cloudId=%s installationId=%s",
						verifiedFIT.CloudID, verifiedFIT.InstallationID)
				}
			} else if !inst.Active {
				log.Printf("[AUTH REJECT] Uninstalled installationId=%s attempted access", verifiedFIT.InstallationID)
				writeSecurityError(w, http.StatusUnauthorized, -32000, "Unauthorized: app installation is inactive")
				return
			}
		}

		// 2. Resolve caller identity via x-forge-oauth-user + Jira GET /rest/api/3/myself.
		// Fail closed if user token is missing or resolution fails (no system-token fallback).
		userToken := r.Header.Get("x-forge-oauth-user")
		var userAccountID string
		if m.cfg.SkipFITVerification && userToken == "" {
			userAccountID = "dev-local-user"
		} else {
			if m.userResolver == nil {
				log.Printf("[AUTH REJECT] user resolver unconfigured")
				writeSecurityError(w, http.StatusUnauthorized, -32000, "Unauthorized: caller identity resolver unavailable")
				return
			}
			jiraUser, err := m.userResolver.ResolveUser(r.Context(), verifiedFIT.ApiBaseUrl, userToken)
			if err != nil {
				log.Printf("[AUTH REJECT] Jira /myself resolution failed for cloud=%s install=%s: %v",
					verifiedFIT.CloudID, verifiedFIT.InstallationID, err)
				writeSecurityError(w, http.StatusUnauthorized, -32000, fmt.Sprintf("Unauthorized: %v", err))
				return
			}
			userAccountID = jiraUser.AccountID
		}

		// 3. Enforce per-caller rate limit
		rateKey := fmt.Sprintf("%s:%s", verifiedFIT.InstallationID, userAccountID)
		if m.rateLimiter != nil && !m.rateLimiter.Allow(rateKey) {
			log.Printf("[RATE LIMIT] Exceeded for install=%s cloud=%s", verifiedFIT.InstallationID, verifiedFIT.CloudID)
			writeSecurityError(w, http.StatusTooManyRequests, -32000, "Rate limit exceeded")
			return
		}

		// 4. Cap inbound request body size to protect container memory
		if m.cfg.MaxRequestBodyBytes > 0 && r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, m.cfg.MaxRequestBodyBytes)
		}

		// 5. Bind verified CallerIdentity onto request context
		caller := &CallerIdentity{
			InstallationID:  verifiedFIT.InstallationID,
			CloudID:         verifiedFIT.CloudID,
			UserAccountID:   userAccountID,
			ApiBaseUrl:      verifiedFIT.ApiBaseUrl,
			EnvironmentType: verifiedFIT.EnvironmentType,
		}
		ctx := WithCaller(r.Context(), caller)
		if userToken != "" {
			ctx = WithUserOAuthToken(ctx, userToken)
		}

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
