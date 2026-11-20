package auth_test

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"quorum/agent/internal/auth"
)

// mockKeyProvider implements auth.KeyProvider for testing.
type mockKeyProvider struct {
	keys map[string]*rsa.PublicKey
}

func (m *mockKeyProvider) GetKey(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	key, found := m.keys[kid]
	if !found {
		return nil, fmt.Errorf("mock: key %q not found", kid)
	}
	return key, nil
}

// generateTestToken mints an RS256 signed JWT for unit testing.
func generateTestToken(t *testing.T, privKey *rsa.PrivateKey, kid string, headerOverride, payloadOverride map[string]interface{}) string {
	t.Helper()

	header := map[string]interface{}{
		"alg": "RS256",
		"kid": kid,
		"typ": "JWT",
	}
	for k, v := range headerOverride {
		header[k] = v
	}

	payload := map[string]interface{}{
		"iss":       "forge/invocation-token",
		"aud":       "ari:cloud:ecosystem::app/test-app-id",
		"exp":       time.Now().Add(10 * time.Minute).Unix(),
		"nbf":       time.Now().Add(-1 * time.Minute).Unix(),
		"iat":       time.Now().Unix(),
		"principal": "712020:test-account-id",
		"app": map[string]interface{}{
			"id":             "ari:cloud:ecosystem::app/test-app-id",
			"installationId": "ari:cloud:ecosystem::installation/test-inst-id",
			"apiBaseUrl":     "https://api.atlassian.com/ex/jira/test-cloud-id",
			"environment": map[string]interface{}{
				"type": "DEVELOPMENT",
			},
		},
		"context": map[string]interface{}{
			"cloudId": "test-cloud-id",
		},
	}
	for k, v := range payloadOverride {
		payload[k] = v
	}

	hBytes, err := json.Marshal(header)
	if err != nil {
		t.Fatalf("marshal header: %v", err)
	}
	pBytes, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	hEncoded := base64.RawURLEncoding.EncodeToString(hBytes)
	pEncoded := base64.RawURLEncoding.EncodeToString(pBytes)
	signingInput := hEncoded + "." + pEncoded

	hashed := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, privKey, crypto.SHA256, hashed[:])
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}

	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestFITValidator_Table(t *testing.T) {
	privKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}

	altPrivKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate alt rsa key: %v", err)
	}

	trustedAppID := "ari:cloud:ecosystem::app/test-app-id"
	keyProvider := &mockKeyProvider{
		keys: map[string]*rsa.PublicKey{
			"key-1": &privKey.PublicKey,
		},
	}

	validator := auth.NewFITValidator(trustedAppID, keyProvider, false)
	ctx := context.Background()

	tests := []struct {
		name        string
		authHeader  string
		expectedErr error
	}{
		{
			name:        "valid token passes verification",
			authHeader:  "Bearer " + generateTestToken(t, privKey, "key-1", nil, nil),
			expectedErr: nil,
		},
		{
			name:        "missing auth header",
			authHeader:  "",
			expectedErr: auth.ErrMissingAuthHeader,
		},
		{
			name:        "non-bearer auth header",
			authHeader:  "Basic dXNlcjpwYXNz",
			expectedErr: auth.ErrMissingAuthHeader,
		},
		{
			name:        "malformed token parts",
			authHeader:  "Bearer not.a.valid.jwt.token",
			expectedErr: auth.ErrInvalidTokenFormat,
		},
		{
			name: "unsupported algorithm",
			authHeader: "Bearer " + generateTestToken(t, privKey, "key-1", map[string]interface{}{
				"alg": "HS256",
			}, nil),
			expectedErr: auth.ErrUnsupportedAlg,
		},
		{
			name: "missing kid in header",
			authHeader: "Bearer " + generateTestToken(t, privKey, "", map[string]interface{}{
				"kid": "",
			}, nil),
			expectedErr: auth.ErrMissingKid,
		},
		{
			name: "tampered signature signed with wrong key",
			authHeader: "Bearer " + generateTestToken(t, altPrivKey, "key-1", nil, nil),
			expectedErr: auth.ErrInvalidSignature,
		},
		{
			name: "invalid issuer",
			authHeader: "Bearer " + generateTestToken(t, privKey, "key-1", nil, map[string]interface{}{
				"iss": "rogue-issuer",
			}),
			expectedErr: auth.ErrInvalidIssuer,
		},
		{
			name: "invalid audience (app ARI mismatch)",
			authHeader: "Bearer " + generateTestToken(t, privKey, "key-1", nil, map[string]interface{}{
				"aud": "ari:cloud:ecosystem::app/different-app-id",
			}),
			expectedErr: auth.ErrInvalidAudience,
		},
		{
			name: "app.id mismatch",
			authHeader: "Bearer " + generateTestToken(t, privKey, "key-1", nil, map[string]interface{}{
				"app": map[string]interface{}{
					"id": "ari:cloud:ecosystem::app/different-app-id",
				},
			}),
			expectedErr: auth.ErrAppIDMismatch,
		},
		{
			name: "expired token",
			authHeader: "Bearer " + generateTestToken(t, privKey, "key-1", nil, map[string]interface{}{
				"exp": time.Now().Add(-10 * time.Minute).Unix(),
			}),
			expectedErr: auth.ErrTokenExpired,
		},
		{
			name: "not yet valid token (nbf in future)",
			authHeader: "Bearer " + generateTestToken(t, privKey, "key-1", nil, map[string]interface{}{
				"nbf": time.Now().Add(10 * time.Minute).Unix(),
			}),
			expectedErr: auth.ErrTokenNotYetValid,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fit, err := validator.Validate(ctx, tt.authHeader)
			if tt.expectedErr != nil {
				if err == nil {
					t.Fatalf("expected error %v, got nil", tt.expectedErr)
				}
				if err != tt.expectedErr && err.Error() != tt.expectedErr.Error() {
					t.Fatalf("expected error %v, got %v", tt.expectedErr, err)
				}
				if fit != nil {
					t.Fatalf("expected nil fit on error, got %+v", fit)
				}
			} else {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if fit == nil {
					t.Fatal("expected non-nil fit")
				}
				if fit.AppID != trustedAppID {
					t.Errorf("expected AppID %q, got %q", trustedAppID, fit.AppID)
				}
				if fit.CloudID != "test-cloud-id" {
					t.Errorf("expected CloudID test-cloud-id, got %q", fit.CloudID)
				}
				if fit.Principal != "712020:test-account-id" {
					t.Errorf("expected Principal 712020:test-account-id, got %q", fit.Principal)
				}
			}
		})
	}
}
