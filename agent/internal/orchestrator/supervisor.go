// Package orchestrator implements task lifecycle coordination, deterministic state
// transitions, specialist supervision, and fault-isolated parallel dispatch for Quorum.
//
// This file (supervisor.go) runs deterministic specialists concurrently with:
//   - Bounded concurrency (semaphore)
//   - Per-specialist deadlines (context.WithTimeout)
//   - Panic recovery boundaries (defer recover())
//   - Partial result retention (one failure never erases sibling findings)
package orchestrator

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"quorum/agent/internal/specialists"
)

// SupervisorConfig controls bounded parallelism and per-specialist deadlines.
type SupervisorConfig struct {
	PerSpecialistTimeout time.Duration
	MaxConcurrent        int
}

// SupervisorReport aggregates deterministic specialist outcomes, preserving
// partial findings and individual health states even when some specialists fail.
type SupervisorReport struct {
	OrderedResults []specialists.Result
	ResultsByID    map[string]specialists.Result
	TotalDuration  time.Duration
	AllSucceeded   bool
	Partial        bool
}

// Supervisor executes a slice of specialists under isolated timeout, concurrency,
// and panic boundaries.
type Supervisor struct {
	cfg SupervisorConfig
}

// NewSupervisor constructs a Supervisor with safe defaults for unset config values.
func NewSupervisor(cfg SupervisorConfig) *Supervisor {
	if cfg.PerSpecialistTimeout <= 0 {
		cfg.PerSpecialistTimeout = 10 * time.Second
	}
	if cfg.MaxConcurrent <= 0 {
		cfg.MaxConcurrent = 3
	}
	return &Supervisor{cfg: cfg}
}

// Run dispatches all specialists in parallel (up to MaxConcurrent), waits for all
// to finish or time out, and returns a deterministic SupervisorReport.
func (s *Supervisor) Run(
	ctx context.Context,
	input specialists.Input,
	specs []specialists.Specialist,
) SupervisorReport {
	startAll := time.Now()
	n := len(specs)
	ordered := make([]specialists.Result, n)
	resultsByID := make(map[string]specialists.Result, n)

	if n == 0 {
		return SupervisorReport{
			OrderedResults: ordered,
			ResultsByID:    resultsByID,
			AllSucceeded:   true,
		}
	}

	sem := make(chan struct{}, s.cfg.MaxConcurrent)
	var wg sync.WaitGroup

	for i, spec := range specs {
		wg.Add(1)
		go func(idx int, sp specialists.Specialist) {
			defer wg.Done()

			// Acquire bounded concurrency slot, respecting parent cancellation
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				ordered[idx] = specialists.Result{
					SpecialistID: sp.ID(),
					Role:         sp.Role(),
					Health:       specialists.HealthTimedOut,
					Error:        ctx.Err().Error(),
					Unknowns:     []string{fmt.Sprintf("%s did not start before context canceled", sp.ID())},
				}
				return
			}

			ordered[idx] = s.runOne(ctx, input, sp)
		}(i, spec)
	}

	wg.Wait()

	succeededCount := 0
	for _, r := range ordered {
		resultsByID[r.SpecialistID] = r
		if r.Health == specialists.HealthSucceeded {
			succeededCount++
		}
	}

	return SupervisorReport{
		OrderedResults: ordered,
		ResultsByID:    resultsByID,
		TotalDuration:  time.Since(startAll),
		AllSucceeded:   succeededCount == n,
		Partial:        succeededCount > 0 && succeededCount < n,
	}
}

func (s *Supervisor) runOne(
	parentCtx context.Context,
	input specialists.Input,
	sp specialists.Specialist,
) (res specialists.Result) {
	started := time.Now()
	specCtx, cancel := context.WithTimeout(parentCtx, s.cfg.PerSpecialistTimeout)
	defer cancel()

	defer func() {
		if rec := recover(); rec != nil {
			log.Printf("[SUPERVISOR PANIC] task=%s specialist=%s role=%s panic=%v",
				input.TaskID, sp.ID(), sp.Role(), rec)
			res = specialists.Result{
				SpecialistID: sp.ID(),
				Role:         sp.Role(),
				Health:       specialists.HealthPanicked,
				Duration:     time.Since(started),
				Error:        fmt.Sprintf("specialist panicked: %v", rec),
				Unknowns:     []string{fmt.Sprintf("%s panicked during analysis", sp.ID())},
			}
		}
	}()

	out, err := sp.Investigate(specCtx, input)
	out.SpecialistID = sp.ID()
	out.Role = sp.Role()
	out.Duration = time.Since(started)

	if err != nil {
		if errors.Is(specCtx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
			out.Health = specialists.HealthTimedOut
		} else {
			out.Health = specialists.HealthFailed
		}
		if out.Error == "" {
			out.Error = err.Error()
		}
		return out
	}

	if out.Health == "" {
		out.Health = specialists.HealthSucceeded
	}
	return out
}
