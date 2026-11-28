package orchestrator_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"quorum/agent/internal/orchestrator"
	"quorum/agent/internal/specialists"
)

type stubSpecialist struct {
	id   string
	role specialists.Role
	fn   func(ctx context.Context, input specialists.Input) (specialists.Result, error)
}

func (s *stubSpecialist) ID() string          { return s.id }
func (s *stubSpecialist) Role() specialists.Role { return s.role }
func (s *stubSpecialist) Investigate(ctx context.Context, input specialists.Input) (specialists.Result, error) {
	return s.fn(ctx, input)
}

func TestSupervisor_AllSucceededAndBoundedConcurrency(t *testing.T) {
	var currentActive int32
	var maxObserved int32

	makeWorker := func(id string, role specialists.Role) specialists.Specialist {
		return &stubSpecialist{
			id:   id,
			role: role,
			fn: func(ctx context.Context, input specialists.Input) (specialists.Result, error) {
				cur := atomic.AddInt32(&currentActive, 1)
				for {
					prev := atomic.LoadInt32(&maxObserved)
					if cur <= prev || atomic.CompareAndSwapInt32(&maxObserved, prev, cur) {
						break
					}
				}
				time.Sleep(15 * time.Millisecond)
				atomic.AddInt32(&currentActive, -1)

				return specialists.Result{
					Findings: []specialists.Finding{
						{ID: "f-" + id, SpecialistID: id, Role: role, Claim: "ok", Support: specialists.SupportSupported},
					},
				}, nil
			},
		}
	}

	sup := orchestrator.NewSupervisor(orchestrator.SupervisorConfig{
		PerSpecialistTimeout: 1 * time.Second,
		MaxConcurrent:        2,
	})

	specs := []specialists.Specialist{
		makeWorker("s1", specialists.RoleTelemetry),
		makeWorker("s2", specialists.RoleLogs),
		makeWorker("s3", specialists.RoleRunbook),
		makeWorker("s4", specialists.RoleTelemetry),
		makeWorker("s5", specialists.RoleLogs),
	}

	report := sup.Run(context.Background(), specialists.Input{TaskID: "task-1"}, specs)

	if !report.AllSucceeded || report.Partial {
		t.Fatalf("expected AllSucceeded=true, Partial=false, got AllSucceeded=%v Partial=%v", report.AllSucceeded, report.Partial)
	}
	if len(report.OrderedResults) != 5 {
		t.Fatalf("expected 5 ordered results, got %d", len(report.OrderedResults))
	}
	if max := atomic.LoadInt32(&maxObserved); max > 2 {
		t.Fatalf("bounded concurrency violated: max observed %d > 2", max)
	}
	if report.OrderedResults[0].SpecialistID != "s1" || report.OrderedResults[4].SpecialistID != "s5" {
		t.Errorf("expected deterministic ordering preserved, got %+v", report.OrderedResults)
	}
}

func TestSupervisor_IsolatesTimeoutPanicAndFailure(t *testing.T) {
	sup := orchestrator.NewSupervisor(orchestrator.SupervisorConfig{
		PerSpecialistTimeout: 30 * time.Millisecond,
		MaxConcurrent:        4,
	})

	healthy := &stubSpecialist{
		id:   "telemetry-ok",
		role: specialists.RoleTelemetry,
		fn: func(_ context.Context, _ specialists.Input) (specialists.Result, error) {
			return specialists.Result{
				Findings: []specialists.Finding{
					{ID: "f-1", Claim: "Error spike detected", Support: specialists.SupportSupported},
				},
			}, nil
		},
	}

	slow := &stubSpecialist{
		id:   "logs-slow",
		role: specialists.RoleLogs,
		fn: func(ctx context.Context, _ specialists.Input) (specialists.Result, error) {
			select {
			case <-time.After(500 * time.Millisecond):
				return specialists.Result{}, nil
			case <-ctx.Done():
				return specialists.Result{
					Unknowns: []string{"log scan timed out"},
				}, ctx.Err()
			}
		},
	}

	panicker := &stubSpecialist{
		id:   "runbook-panic",
		role: specialists.RoleRunbook,
		fn: func(_ context.Context, _ specialists.Input) (specialists.Result, error) {
			panic("unexpected nil slice")
		},
	}

	errFail := &stubSpecialist{
		id:   "logs-err",
		role: specialists.RoleLogs,
		fn: func(_ context.Context, _ specialists.Input) (specialists.Result, error) {
			return specialists.Result{
				Unknowns: []string{"permission denied"},
			}, errors.New("403 forbidden")
		},
	}

	report := sup.Run(context.Background(), specialists.Input{TaskID: "task-fail-iso"}, []specialists.Specialist{
		healthy, slow, panicker, errFail,
	})

	if report.AllSucceeded {
		t.Fatal("expected AllSucceeded=false when 3 specialists failed")
	}
	if !report.Partial {
		t.Fatal("expected Partial=true because healthy specialist succeeded")
	}

	if r := report.ResultsByID["telemetry-ok"]; r.Health != specialists.HealthSucceeded || len(r.Findings) != 1 {
		t.Errorf("expected telemetry-ok SUCCEEDED with 1 finding, got %+v", r)
	}
	if r := report.ResultsByID["logs-slow"]; r.Health != specialists.HealthTimedOut || len(r.Unknowns) != 1 {
		t.Errorf("expected logs-slow TIMED_OUT with retained unknown, got %+v", r)
	}
	if r := report.ResultsByID["runbook-panic"]; r.Health != specialists.HealthPanicked {
		t.Errorf("expected runbook-panic PANICKED, got %+v", r)
	}
	if r := report.ResultsByID["logs-err"]; r.Health != specialists.HealthFailed || r.Error != "403 forbidden" {
		t.Errorf("expected logs-err FAILED with error, got %+v", r)
	}
}
