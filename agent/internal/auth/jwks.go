// Package auth provides authentication, authorization, and cryptographic token verification
// for Quorum. It verifies Forge Invocation Tokens (FIT) using Atlassian's official JWKS
// and resolves the authenticated Jira user using the user-delegated OAuth token.
package auth

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"sync"
	"time"
)

// JWK represents a single JSON Web Key within Atlassian's JWKS.
type JWK struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
}

// JWKS represents a JSON Web Key Set returned by Atlassian's JWKS endpoint.
type JWKS struct {
	Keys []JWK `json:"keys"`
}

// KeyProvider defines the interface for retrieving an RSA public key by Key ID (kid).
type KeyProvider interface {
	GetKey(ctx context.Context, kid string) (*rsa.PublicKey, error)
}

// CachedKeySet manages fetching and caching Atlassian RSA public keys from a JWKS endpoint.
type CachedKeySet struct {
	jwksURL     string
	ttl         time.Duration
	client      *http.Client
	mu          sync.RWMutex
	keys        map[string]*rsa.PublicKey
	lastFetched time.Time
}

// NewCachedKeySet creates a new CachedKeySet with a target JWKS URL and cache duration.
func NewCachedKeySet(jwksURL string, ttl time.Duration, client *http.Client) *CachedKeySet {
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	return &CachedKeySet{
		jwksURL: jwksURL,
		ttl:     ttl,
		client:  client,
		keys:    make(map[string]*rsa.PublicKey),
	}
}

// GetKey retrieves the public key matching kid. If missing or cache expired, it refreshes from JWKS.
func (ks *CachedKeySet) GetKey(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	ks.mu.RLock()
	key, found := ks.keys[kid]
	fresh := time.Since(ks.lastFetched) < ks.ttl
	ks.mu.RUnlock()

	if found && fresh {
		return key, nil
	}

	// Lock for refresh
	ks.mu.Lock()
	defer ks.mu.Unlock()

	// Double-check after acquiring write lock
	if key, found = ks.keys[kid]; found && time.Since(ks.lastFetched) < ks.ttl {
		return key, nil
	}

	if err := ks.refreshLocked(ctx); err != nil {
		// If refresh failed but we have a stale key matching kid, use it as fallback
		if found {
			return key, nil
		}
		return nil, fmt.Errorf("failed to refresh JWKS: %w", err)
	}

	key, found = ks.keys[kid]
	if !found {
		return nil, fmt.Errorf("key ID %q not found in JWKS", kid)
	}
	return key, nil
}

// refreshLocked fetches the JWKS and parses all RSA keys into memory. Caller must hold mu.Lock().
func (ks *CachedKeySet) refreshLocked(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ks.jwksURL, nil)
	if err != nil {
		return err
	}

	resp, err := ks.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unexpected status %d fetching JWKS from %s", resp.StatusCode, ks.jwksURL)
	}

	var jwks JWKS
	if err := json.NewDecoder(resp.Body).Decode(&jwks); err != nil {
		return fmt.Errorf("failed to decode JWKS JSON: %w", err)
	}

	parsedKeys := make(map[string]*rsa.PublicKey)
	for _, k := range jwks.Keys {
		if k.Kty != "RSA" {
			continue
		}
		pubKey, err := parseRSAPublicKey(k.N, k.E)
		if err != nil {
			continue // Skip malformed keys, keep valid ones
		}
		parsedKeys[k.Kid] = pubKey
	}

	if len(parsedKeys) == 0 {
		return fmt.Errorf("no valid RSA keys parsed from JWKS at %s", ks.jwksURL)
	}

	ks.keys = parsedKeys
	ks.lastFetched = time.Now()
	return nil
}

// parseRSAPublicKey converts base64url-encoded modulus (N) and exponent (E) into an *rsa.PublicKey.
func parseRSAPublicKey(nStr, eStr string) (*rsa.PublicKey, error) {
	nBytes, err := base64.RawURLEncoding.DecodeString(nStr)
	if err != nil {
		// Try standard padding if raw fails
		nBytes, err = base64.URLEncoding.DecodeString(nStr)
		if err != nil {
			return nil, fmt.Errorf("failed to decode modulus: %w", err)
		}
	}

	eBytes, err := base64.RawURLEncoding.DecodeString(eStr)
	if err != nil {
		eBytes, err = base64.URLEncoding.DecodeString(eStr)
		if err != nil {
			return nil, fmt.Errorf("failed to decode exponent: %w", err)
		}
	}

	var eVal int
	for _, b := range eBytes {
		eVal = (eVal << 8) | int(b)
	}

	return &rsa.PublicKey{
		N: new(big.Int).SetBytes(nBytes),
		E: eVal,
	}, nil
}
