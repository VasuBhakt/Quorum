// Package evidence defines the canonical deterministic evidence schema and strict
// provenance validator per docs/04-SPECIALISTS-AND-EVIDENCE.md Section 4.
package evidence

import (
	"errors"
	"fmt"
	"strings"
)

var (
	// ErrMissingField is returned when any required provenance field is blank or zero.
	ErrMissingField = errors.New("missing required evidence field")

	// ErrInvalidKind is returned when Kind is neither observation nor inference.
	ErrInvalidKind = errors.New("invalid evidence kind")

	// ErrMissingDerivedFrom is returned when an inference lacks derivedFrom IDs.
	ErrMissingDerivedFrom = errors.New("inference evidence must declare derivedFrom IDs")

	// ErrDanglingReference is returned when derivedFrom, supports, or contradicts points to an unknown ID.
	ErrDanglingReference = errors.New("dangling evidence or hypothesis reference")

	// ErrUnauthorizedSource is returned when evidence cites a source not retrieved by the authorized adapter.
	ErrUnauthorizedSource = errors.New("evidence cites unretrieved or unauthorized source")

	// ErrDuplicateID is returned when two evidence items share the same ID.
	ErrDuplicateID = errors.New("duplicate evidence ID")
)

// DefaultHypotheses returns the known v1 hypothesis set.
func DefaultHypotheses() map[string]bool {
	return map[string]bool{
		HypothesisDeployRegression: true,
	}
}

// ValidateOne validates all required provenance and structural fields on a single Evidence item.
// If retrievedSources is non-nil, ev.Source.Reference must exist in retrievedSources.
func ValidateOne(ev Evidence, retrievedSources map[string]bool) error {
	if strings.TrimSpace(ev.ID) == "" {
		return fmt.Errorf("%w: id", ErrMissingField)
	}
	if strings.TrimSpace(ev.Specialist) == "" {
		return fmt.Errorf("%w: specialist", ErrMissingField)
	}
	if strings.TrimSpace(ev.Claim) == "" {
		return fmt.Errorf("%w: claim", ErrMissingField)
	}
	if ev.Kind != KindObservation && ev.Kind != KindInference {
		return fmt.Errorf("%w: %q", ErrInvalidKind, ev.Kind)
	}
	if strings.TrimSpace(ev.Source.Type) == "" {
		return fmt.Errorf("%w: source.type", ErrMissingField)
	}
	if strings.TrimSpace(ev.Source.Reference) == "" {
		return fmt.Errorf("%w: source.reference", ErrMissingField)
	}
	if strings.TrimSpace(ev.Source.Locator) == "" {
		return fmt.Errorf("%w: source.locator", ErrMissingField)
	}
	if ev.ObservedAt.IsZero() {
		return fmt.Errorf("%w: observedAt", ErrMissingField)
	}
	if ev.CreatedAt.IsZero() {
		return fmt.Errorf("%w: createdAt", ErrMissingField)
	}
	if strings.TrimSpace(ev.Confidence.Basis) == "" {
		return fmt.Errorf("%w: confidence.basis", ErrMissingField)
	}
	if ev.Confidence.Label != ConfidenceHigh &&
		ev.Confidence.Label != ConfidenceMedium &&
		ev.Confidence.Label != ConfidenceLow {
		return fmt.Errorf("%w: confidence.label (%q)", ErrMissingField, ev.Confidence.Label)
	}
	if ev.Kind == KindInference && len(ev.DerivedFrom) == 0 {
		return fmt.Errorf("%w: %s", ErrMissingDerivedFrom, ev.ID)
	}
	if retrievedSources != nil && !retrievedSources[ev.Source.Reference] {
		return fmt.Errorf("%w: %q", ErrUnauthorizedSource, ev.Source.Reference)
	}
	return nil
}

// ValidateSet validates a complete slice of Evidence items, checking per-item provenance,
// duplicate IDs, non-dangling derivedFrom references, and valid hypothesis IDs.
func ValidateSet(items []Evidence, retrievedSources map[string]bool, knownHypotheses map[string]bool) error {
	if knownHypotheses == nil {
		knownHypotheses = DefaultHypotheses()
	}

	byID := make(map[string]Evidence, len(items))
	for _, ev := range items {
		if err := ValidateOne(ev, retrievedSources); err != nil {
			return err
		}
		if _, dup := byID[ev.ID]; dup {
			return fmt.Errorf("%w: %s", ErrDuplicateID, ev.ID)
		}
		byID[ev.ID] = ev
	}

	for _, ev := range items {
		for _, depID := range ev.DerivedFrom {
			if depID == ev.ID {
				return fmt.Errorf("%w: %s cannot derive from itself", ErrDanglingReference, ev.ID)
			}
			if _, ok := byID[depID]; !ok {
				return fmt.Errorf("%w: derivedFrom %q on %s does not exist", ErrDanglingReference, depID, ev.ID)
			}
		}
		for _, hID := range ev.Supports {
			if !knownHypotheses[hID] {
				return fmt.Errorf("%w: unknown hypothesis %q in supports on %s", ErrDanglingReference, hID, ev.ID)
			}
		}
		for _, hID := range ev.Contradicts {
			if !knownHypotheses[hID] {
				return fmt.Errorf("%w: unknown hypothesis %q in contradicts on %s", ErrDanglingReference, hID, ev.ID)
			}
		}
	}

	return nil
}
