package evidence_test

import (
	"errors"
	"testing"
	"time"

	"quorum/agent/internal/evidence"
)

func validObservation() evidence.Evidence {
	now := time.Date(2026, 12, 1, 9, 41, 0, 0, time.UTC)
	return evidence.Evidence{
		ID:         "ev-telemetry-001",
		Specialist: "telemetry",
		Claim:      "Error rate rose from 0.4% to 7.9% after 09:14Z",
		Kind:       evidence.KindObservation,
		Source: evidence.Source{
			Type:      "attachment",
			Reference: "metrics.csv",
			Locator:   "rows 41-60",
		},
		ObservedAt: now.Add(-27 * time.Minute),
		CreatedAt:  now,
		Confidence: evidence.Confidence{
			Label: evidence.ConfidenceHigh,
			Basis: "n=30 post, n=40 pre; post median 19x baseline",
		},
		Supports: []string{evidence.HypothesisDeployRegression},
	}
}

func TestValidateSet_ValidObservationAndInference(t *testing.T) {
	obs := validObservation()
	inf := validObservation()
	inf.ID = "ev-telemetry-inf-001"
	inf.Kind = evidence.KindInference
	inf.Claim = "Step change coincides with release-2.8.1 window"
	inf.DerivedFrom = []string{obs.ID}

	sources := map[string]bool{"metrics.csv": true}
	if err := evidence.ValidateSet([]evidence.Evidence{obs, inf}, sources, nil); err != nil {
		t.Fatalf("expected valid observation + inference set to pass, got: %v", err)
	}
}

func TestValidateOne_RejectsMissingProvenance(t *testing.T) {
	sources := map[string]bool{"metrics.csv": true}

	mutate := func(fn func(*evidence.Evidence)) evidence.Evidence {
		ev := validObservation()
		fn(&ev)
		return ev
	}

	cases := []struct {
		name    string
		ev      evidence.Evidence
		wantErr error
	}{
		{"missing id", mutate(func(e *evidence.Evidence) { e.ID = "" }), evidence.ErrMissingField},
		{"missing specialist", mutate(func(e *evidence.Evidence) { e.Specialist = "" }), evidence.ErrMissingField},
		{"missing claim", mutate(func(e *evidence.Evidence) { e.Claim = "  " }), evidence.ErrMissingField},
		{"invalid kind", mutate(func(e *evidence.Evidence) { e.Kind = "guess" }), evidence.ErrInvalidKind},
		{"missing source.type", mutate(func(e *evidence.Evidence) { e.Source.Type = "" }), evidence.ErrMissingField},
		{"missing source.reference", mutate(func(e *evidence.Evidence) { e.Source.Reference = "" }), evidence.ErrMissingField},
		{"missing source.locator", mutate(func(e *evidence.Evidence) { e.Source.Locator = "" }), evidence.ErrMissingField},
		{"missing observedAt", mutate(func(e *evidence.Evidence) { e.ObservedAt = time.Time{} }), evidence.ErrMissingField},
		{"missing createdAt", mutate(func(e *evidence.Evidence) { e.CreatedAt = time.Time{} }), evidence.ErrMissingField},
		{"missing confidence.basis", mutate(func(e *evidence.Evidence) { e.Confidence.Basis = "" }), evidence.ErrMissingField},
		{"invalid confidence.label", mutate(func(e *evidence.Evidence) { e.Confidence.Label = "certain" }), evidence.ErrMissingField},
		{
			"inference without derivedFrom",
			mutate(func(e *evidence.Evidence) { e.Kind = evidence.KindInference }),
			evidence.ErrMissingDerivedFrom,
		},
		{
			"unauthorized unretrieved source",
			mutate(func(e *evidence.Evidence) { e.Source.Reference = "unfetched.csv" }),
			evidence.ErrUnauthorizedSource,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := evidence.ValidateOne(tc.ev, sources)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("expected error %v, got %v", tc.wantErr, err)
			}
		})
	}
}

func TestValidateSet_RejectsDanglingAndDuplicateReferences(t *testing.T) {
	sources := map[string]bool{"metrics.csv": true}

	t.Run("dangling derivedFrom", func(t *testing.T) {
		inf := validObservation()
		inf.ID = "ev-inf-bad"
		inf.Kind = evidence.KindInference
		inf.DerivedFrom = []string{"ev-does-not-exist"}

		err := evidence.ValidateSet([]evidence.Evidence{inf}, sources, nil)
		if !errors.Is(err, evidence.ErrDanglingReference) {
			t.Fatalf("expected ErrDanglingReference, got %v", err)
		}
	})

	t.Run("self-referential derivedFrom", func(t *testing.T) {
		inf := validObservation()
		inf.ID = "ev-inf-self"
		inf.Kind = evidence.KindInference
		inf.DerivedFrom = []string{"ev-inf-self"}

		err := evidence.ValidateSet([]evidence.Evidence{inf}, sources, nil)
		if !errors.Is(err, evidence.ErrDanglingReference) {
			t.Fatalf("expected ErrDanglingReference on self-reference, got %v", err)
		}
	})

	t.Run("unknown hypothesis in supports", func(t *testing.T) {
		obs := validObservation()
		obs.Supports = []string{"H-invented"}

		err := evidence.ValidateSet([]evidence.Evidence{obs}, sources, nil)
		if !errors.Is(err, evidence.ErrDanglingReference) {
			t.Fatalf("expected ErrDanglingReference on unknown hypothesis, got %v", err)
		}
	})

	t.Run("duplicate IDs", func(t *testing.T) {
		obs1 := validObservation()
		obs2 := validObservation()
		err := evidence.ValidateSet([]evidence.Evidence{obs1, obs2}, sources, nil)
		if !errors.Is(err, evidence.ErrDuplicateID) {
			t.Fatalf("expected ErrDuplicateID, got %v", err)
		}
	})
}
