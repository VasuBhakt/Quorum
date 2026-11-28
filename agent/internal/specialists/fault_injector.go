// Package specialists defines Quorum's deterministic analytical specialists.
//
// This file (fault_injector.go) implements configurable per-specialist fault injection
// (P2-08) for resilience and Gate G2 partial-failure testing.
//
// Fault injection is strictly OFF by default (FaultNone / ""). When enabled via
// FAULT_INJECT_TELEMETRY, FAULT_INJECT_LOGS, or FAULT_INJECT_RUNBOOK, a specialist can
// simulate:
//   - "hang":  blocks until ctx.Done() (triggers Supervisor PerSpecialistTimeout -> HealthTimedOut)
//   - "crash": panics deterministically (caught by Supervisor recover() -> HealthPanicked)
//   - "slow":  sleeps for SlowDelay (respecting ctx cancellation) before running normally
package specialists

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// FaultMode selects an optional deterministic fault behavior for a wrapped specialist.
type FaultMode string

const (
	FaultNone  FaultMode = ""
	FaultOff   FaultMode = "none"
	FaultHang  FaultMode = "hang"
	FaultCrash FaultMode = "crash"
	FaultSlow  FaultMode = "slow"
)

// FaultInjector decorates a Specialist to inject hang, crash, or slow behavior when enabled.
type FaultInjector struct {
	inner     Specialist
	mode      FaultMode
	slowDelay time.Duration
}

// WrapWithFault wraps inner with fault injection if mode is active ("hang", "crash", "slow").
// When mode is empty or "none", inner is returned directly with zero overhead.
func WrapWithFault(inner Specialist, mode FaultMode, slowDelay time.Duration) Specialist {
	normalized := FaultMode(strings.ToLower(strings.TrimSpace(string(mode))))
	if inner == nil || normalized == FaultNone || normalized == FaultOff {
		return inner
	}
	if slowDelay <= 0 {
		slowDelay = 2 * time.Second
	}
	return &FaultInjector{
		inner:     inner,
		mode:      normalized,
		slowDelay: slowDelay,
	}
}

// ID delegates to the underlying specialist's identifier.
func (f *FaultInjector) ID() string { return f.inner.ID() }

// Role delegates to the underlying specialist's analytical role.
func (f *FaultInjector) Role() Role { return f.inner.Role() }

// Investigate executes the configured fault mode before (or instead of) calling the inner specialist.
func (f *FaultInjector) Investigate(ctx context.Context, input Input) (Result, error) {
	switch f.mode {
	case FaultHang:
		<-ctx.Done()
		return Result{
			SpecialistID: f.inner.ID(),
			Role:         f.inner.Role(),
			Health:       HealthTimedOut,
			Error:        ctx.Err().Error(),
		}, ctx.Err()

	case FaultCrash:
		panic(fmt.Sprintf("injected fault: specialist crash (%s)", f.inner.ID()))

	case FaultSlow:
		timer := time.NewTimer(f.slowDelay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return Result{
				SpecialistID: f.inner.ID(),
				Role:         f.inner.Role(),
				Health:       HealthTimedOut,
				Error:        ctx.Err().Error(),
			}, ctx.Err()
		case <-timer.C:
			return f.inner.Investigate(ctx, input)
		}

	default:
		return f.inner.Investigate(ctx, input)
	}
}
