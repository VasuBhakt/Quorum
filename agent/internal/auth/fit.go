// Package auth provides authentication, authorization, and cryptographic token verification
// for Quorum. It verifies Forge Invocation Tokens (FIT) using Atlassian's official JWKS
// and resolves the authenticated Jira user using the user-delegated OAuth token.
package auth

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrMissingAuthHeader  = errors.New("missing or malformed Authorization header")
	ErrInvalidTokenFormat = errors.New("token format is not a valid 3-part JWT")
	ErrUnsupportedAlg     = errors.New("unsupported signing algorithm, expected RS256")
	ErrMissingKid         = errors.New("token header missing kid (Key ID)")
	ErrInvalidSignature   = errors.New("cryptographic signature verification failed")
	ErrInvalidIssuer      = errors.New("invalid token issuer (expected forge/invocation-token)")
	ErrInvalidAudience    = errors.New("invalid token audience, does not match configured app ARI")
	ErrTokenExpired       = errors.New("token has expired")
	ErrTokenNotYetValid   = errors.New("token is not yet valid (nbf in future)")
	ErrAppIDMismatch      = errors.New("token app.id claim does not match configured app ARI")
)

// VerifiedFIT contains the authenticated identity, tenant, and environment claims
// extracted from a cryptographically verified Forge Invocation Token.
type VerifiedFIT struct {
	// AppID is the verified Forge App ARI.
	AppID string

	// InstallationID is the tenant's Forge installation identifier.
	InstallationID string

	// CloudID is the Atlassian Cloud site ID (e.g. 974d6bf4-e94a-444e-a71a-b622e95909d1).
	CloudID string

	// ApiBaseUrl is the product REST API base path (e.g. https://api.atlassian.com/ex/jira/...).
	ApiBaseUrl string

	// Principal is the invoking account ID if supplied in the token.
	Principal string

	// EnvironmentType is the deployment environment (e.g. DEVELOPMENT, PRODUCTION).
	EnvironmentType string
}

// TokenHeader represents the JOSE header of the JWT.
type TokenHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

// TokenPayload represents the claims of a Forge Invocation Token.
type TokenPayload struct {
	Iss       string `json:"iss"`
	Aud       string `json:"aud"`
	Exp       int64  `json:"exp"`
	Nbf       int64  `json:"nbf"`
	Iat       int64  `json:"iat"`
	Principal string `json:"principal"`

	App struct {
		ID             string `json:"id"`
		InstallationID string `json:"installationId"`
		ApiBaseUrl     string `json:"apiBaseUrl"`
		Environment    struct {
			Type string `json:"type"`
		} `json:"environment"`
		Installation struct {
			ID       string `json:"id"`
			Contexts []struct {
				CloudID    string `json:"cloudId"`
				ApiBaseUrl string `json:"apiBaseUrl"`
			} `json:"contexts"`
		} `json:"installation"`
	} `json:"app"`

	Context struct {
		CloudID string `json:"cloudId"`
	} `json:"context"`
}

// FITValidator validates incoming Forge Invocation Tokens against Atlassian JWKS and local policy.
type FITValidator struct {
	expectedAppID       string
	keys                KeyProvider
	clockSkew           time.Duration
	skipFITVerification bool
}

// NewFITValidator creates a new validator pinned to the trusted expectedAppID.
func NewFITValidator(expectedAppID string, keys KeyProvider, skipVerification bool) *FITValidator {
	return &FITValidator{
		expectedAppID:       expectedAppID,
		keys:                keys,
		clockSkew:           1 * time.Minute,
		skipFITVerification: skipVerification,
	}
}

// Validate parses and cryptographically validates the token from the HTTP Authorization header.
func (v *FITValidator) Validate(ctx context.Context, authHeader string) (*VerifiedFIT, error) {
	// For local offline development with SKIP_FIT_VERIFICATION=true, allow bypassing the header
	if v.skipFITVerification && (authHeader == "" || authHeader == "Bearer dummy") {
		return &VerifiedFIT{
			AppID:           v.expectedAppID,
			InstallationID:  "dev-local-installation",
			CloudID:         "dev-local-cloud",
			EnvironmentType: "DEVELOPMENT",
		}, nil
	}

	if authHeader == "" || !strings.HasPrefix(authHeader, "Bearer ") {
		return nil, ErrMissingAuthHeader
	}

	tokenStr := strings.TrimPrefix(authHeader, "Bearer ")
	parts := strings.Split(tokenStr, ".")
	if len(parts) != 3 {
		return nil, ErrInvalidTokenFormat
	}

	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("failed to decode token header: %w", err)
	}

	var header TokenHeader
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return nil, fmt.Errorf("failed to unmarshal token header: %w", err)
	}

	if header.Alg != "RS256" {
		return nil, ErrUnsupportedAlg
	}
	if header.Kid == "" {
		return nil, ErrMissingKid
	}

	// Signature verification (unless explicitly bypassed for offline test fixtures)
	if !v.skipFITVerification {
		sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
		if err != nil {
			return nil, fmt.Errorf("failed to decode signature: %w", err)
		}

		pubKey, err := v.keys.GetKey(ctx, header.Kid)
		if err != nil {
			return nil, fmt.Errorf("failed to obtain verification key: %w", err)
		}

		signedData := parts[0] + "." + parts[1]
		hashed := sha256.Sum256([]byte(signedData))

		if err := rsa.VerifyPKCS1v15(pubKey, crypto.SHA256, hashed[:], sigBytes); err != nil {
			return nil, ErrInvalidSignature
		}
	}

	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("failed to decode token payload: %w", err)
	}

	var payload TokenPayload
	if err := json.Unmarshal(payloadBytes, &payload); err != nil {
		return nil, fmt.Errorf("failed to unmarshal token payload: %w", err)
	}

	now := time.Now().Unix()

	// 1. Validate issuer
	if payload.Iss != "forge/invocation-token" {
		return nil, ErrInvalidIssuer
	}

	// 2. Validate audience against trusted App ARI
	if payload.Aud != v.expectedAppID {
		return nil, ErrInvalidAudience
	}

	// 3. Validate app.id against trusted App ARI
	if payload.App.ID != v.expectedAppID {
		return nil, ErrAppIDMismatch
	}

	// 4. Validate expiration (with clock skew allowance)
	if payload.Exp != 0 && now > (payload.Exp+int64(v.clockSkew.Seconds())) {
		return nil, ErrTokenExpired
	}

	// 5. Validate not-before (with clock skew allowance)
	if payload.Nbf != 0 && now < (payload.Nbf-int64(v.clockSkew.Seconds())) {
		return nil, ErrTokenNotYetValid
	}

	// Extract primary context values
	installationID := payload.App.InstallationID
	if installationID == "" {
		installationID = payload.App.Installation.ID
	}

	cloudID := payload.Context.CloudID
	apiBaseUrl := payload.App.ApiBaseUrl
	if len(payload.App.Installation.Contexts) > 0 {
		ctx0 := payload.App.Installation.Contexts[0]
		if cloudID == "" {
			cloudID = ctx0.CloudID
		}
		if apiBaseUrl == "" {
			apiBaseUrl = ctx0.ApiBaseUrl
		}
	}

	return &VerifiedFIT{
		AppID:           payload.App.ID,
		InstallationID:  installationID,
		CloudID:         cloudID,
		ApiBaseUrl:      apiBaseUrl,
		Principal:       payload.Principal,
		EnvironmentType: payload.App.Environment.Type,
	}, nil
}
