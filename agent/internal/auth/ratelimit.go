// Package auth provides authentication, authorization, and cryptographic token verification
// for Quorum.
//
// This file (ratelimit.go) implements a pure-stdlib per-caller token-bucket rate limiter
// to protect the service from request floods without external dependencies.
package auth

import (
	"sync"
	"time"
)

type bucket struct {
	tokens     float64
	lastRefill time.Time
}

// RateLimiter enforces a configurable sustained requests-per-second limit with burst capacity
// independently per caller key (e.g., installationId:userAccountId).
type RateLimiter struct {
	mu      sync.Mutex
	rps     float64
	burst   float64
	buckets map[string]*bucket
	nowFn   func() time.Time
}

// NewRateLimiter constructs a token-bucket RateLimiter.
// If rps <= 0 or burst <= 0, rate limiting is disabled (all requests allowed).
func NewRateLimiter(rps float64, burst int) *RateLimiter {
	return &RateLimiter{
		rps:     rps,
		burst:   float64(burst),
		buckets: make(map[string]*bucket),
		nowFn:   time.Now,
	}
}

// Allow consumes one token for key, returning true if permitted or false if rate limited.
func (rl *RateLimiter) Allow(key string) bool {
	if rl == nil || rl.rps <= 0 || rl.burst <= 0 {
		return true
	}

	now := rl.nowFn()
	rl.mu.Lock()
	defer rl.mu.Unlock()

	b, exists := rl.buckets[key]
	if !exists {
		rl.buckets[key] = &bucket{
			tokens:     rl.burst - 1,
			lastRefill: now,
		}
		return true
	}

	elapsed := now.Sub(b.lastRefill).Seconds()
	if elapsed > 0 {
		b.tokens += elapsed * rl.rps
		if b.tokens > rl.burst {
			b.tokens = rl.burst
		}
		b.lastRefill = now
	}

	if b.tokens < 1.0 {
		return false
	}

	b.tokens -= 1.0
	return true
}
