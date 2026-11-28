package specialists_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"quorum/agent/internal/config"
	"quorum/agent/internal/specialists"
)

type stubSpec struct {
	id   string
	role specialists.Role
}

func (s *stubSpec) ID() string             { return s.id }
func (s *stubSpec) Role() specialists.Role { return s.role }
func (s *stubSpec) Investigate(_ context.Context, _ specialists.Input) (specialists.Result, error) {
	return specialists.Result{
		SpecialistID: s.id,
		Role:         s.role,
		Health:       specialists.HealthSucceeded,
		Findings: []specialists.Finding{
			{ID: "f-1", Claim: "normal execution"},
		},
	}, nil
}

func TestFaultInjector(t *testing.T) {
	base := &stubSpec{id: "telemetry-specialist", role: specialists.RoleTelemetry}

	t.Run("off by default returns inner specialist directly", func(t *testing.T) {
		wrapped := specialists.WrapWithFault(base, specialists.FaultNone, 0)
		if wrapped != base {
			t.Fatalf("expected WrapWithFault with FaultNone to return inner directly")
		}
		wrappedNone := specialists.WrapWithFault(base, specialists.FaultOff, 0)
		if wrappedNone != base {
			t.Fatalf("expected WrapWithFault with FaultOff to return inner directly")
		}
	})

	t.Run("hang mode blocks until context deadline exceeded", func(t *testing.T) {
		wrapped := specialists.WrapWithFault(base, specialists.FaultHang, 0)
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
		defer cancel()

		res, err := wrapped.Investigate(ctx, specialists.Input{})
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected context.DeadlineExceeded, got %v", err)
		}
		if res.Health != specialists.HealthTimedOut {
			t.Fatalf("expected HealthTimedOut, got %s", res.Health)
		}
	})

	t.Run("crash mode panics deterministically", func(t *testing.T) {
		wrapped := specialists.WrapWithFault(base, specialists.FaultCrash, 0)
		defer func() {
			r := recover()
			if r == nil {
				t.Fatalf("expected panic in FaultCrash mode, got nil")
			}
		}()
		_, _ = wrapped.Investigate(context.Background(), specialists.Input{})
	})

	t.Run("slow mode delays then delegates when deadline allows", func(t *testing.T) {
		wrapped := specialists.WrapWithFault(base, specialists.FaultSlow, 35*time.Millisecond)
		start := time.Now()
		res, err := wrapped.Investigate(context.Background(), specialists.Input{})
		elapsed := time.Since(start)
		if err != nil {
			t.Fatalf("unexpected error in slow mode: %v", err)
		}
		if elapsed < 25*time.Millisecond {
			t.Fatalf("expected slow delay >= 25ms, got %v", elapsed)
		}
		if res.Health != specialists.HealthSucceeded || len(res.Findings) != 1 {
			t.Fatalf("expected normal delegated result after delay, got %+v", res)
		}
	})

	t.Run("config rejects invalid fault injection mode", func(t *testing.T) {
		os.Setenv("FAULT_INJECT_TELEMETRY", "explode")
		defer os.Unsetenv("FAULT_INJECT_TELEMETRY")

		if _, err := config.Load(); err == nil {
			t.Fatalf("expected config.Load() to reject invalid FAULT_INJECT_TELEMETRY value")
		}
	})
}
