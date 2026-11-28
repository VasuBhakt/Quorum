package specialists_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"quorum/agent/internal/evidence"
	"quorum/agent/internal/specialists"
)

func TestLogsSpecialist(t *testing.T) {
	deployedAt := time.Date(2026, 12, 1, 9, 12, 0, 0, time.UTC)
	spec := specialists.NewLogsSpecialist(specialists.DefaultLogsConfig())

	t.Run("clusters new post-deploy signature with redaction and passes validator", func(t *testing.T) {
		jsonl := strings.Join([]string{
			`{"timestamp":"2026-12-01T09:05:00Z","level":"ERROR","service":"checkout-api","message":"Cache miss for key 101"}`,
			`{"timestamp":"2026-12-01T09:13:00Z","level":"ERROR","service":"checkout-api","message":"DB timeout connecting to 10.0.4.12:5432 req 550e8400-e29b-41d4-a716-446655440000"}`,
			`{"timestamp":"2026-12-01T09:13:10Z","level":"ERROR","service":"checkout-api","message":"DB timeout connecting to 10.0.4.19:5432 req 123e4567-e89b-12d3-a456-426614174000"}`,
			`{"timestamp":"2026-12-01T09:13:20Z","level":"ERROR","service":"checkout-api","message":"DB timeout connecting to 10.0.4.25:5432 req 999e4567-e89b-12d3-a456-426614174999"}`,
			`{"timestamp":"2026-12-01T09:13:30Z","level":"ERROR","service":"checkout-api","message":"DB timeout connecting to 10.0.4.30:5432 req 888e4567-e89b-12d3-a456-426614174888"}`,
			`{"timestamp":"2026-12-01T09:13:40Z","level":"ERROR","service":"checkout-api","message":"Cache miss for key 202"}`,
			`{"timestamp":"2026-12-01T09:13:50Z","level":"ERROR","service":"other-service","message":"Unrelated crash"}`,
		}, "\n")

		res, err := spec.Investigate(context.Background(), specialists.Input{
			TaskID:      "t-logs-1",
			Service:     "checkout-api",
			Deployment:  "release-2.8.1",
			DeployedAt:  deployedAt,
			Attachments: map[string][]byte{"logs.jsonl": []byte(jsonl)},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res.Findings) != 1 || res.Findings[0].Support != specialists.SupportSupported {
			t.Fatalf("expected SupportSupported, got %+v", res)
		}
		// Ensure volatile IP/UUID were normalized (redacted) in the claim
		claim := res.Findings[0].Claim
		if strings.Contains(claim, "10.0.4.12") || strings.Contains(claim, "550e8400") {
			t.Errorf("expected normalized/redacted signature, got raw IP/UUID in %q", claim)
		}
		if !strings.Contains(claim, "80%") || !strings.Contains(claim, "(4/5)") {
			t.Errorf("expected 80%% (4/5) share in claim, got %q", claim)
		}

		// Validate emitted evidence passes P2-03 validator
		evs := specialists.ToEvidence(res, deployedAt)
		if err := evidence.ValidateSet(evs, map[string]bool{"logs.jsonl": true}, nil); err != nil {
			t.Fatalf("logs evidence failed validator: %v", err)
		}
	})

	t.Run("all signatures pre-existing yields SupportInconclusive", func(t *testing.T) {
		jsonl := strings.Join([]string{
			`{"timestamp":"2026-12-01T09:01:00Z","level":"ERROR","service":"checkout-api","message":"DB timeout"}`,
			`{"timestamp":"2026-12-01T09:13:00Z","level":"ERROR","service":"checkout-api","message":"DB timeout"}`,
			`{"timestamp":"2026-12-01T09:14:00Z","level":"ERROR","service":"checkout-api","message":"DB timeout"}`,
			`{"timestamp":"2026-12-01T09:15:00Z","level":"ERROR","service":"checkout-api","message":"DB timeout"}`,
			`{"timestamp":"2026-12-01T09:16:00Z","level":"ERROR","service":"checkout-api","message":"DB timeout"}`,
			`{"timestamp":"2026-12-01T09:17:00Z","level":"ERROR","service":"checkout-api","message":"DB timeout"}`,
		}, "\n")

		res, err := spec.Investigate(context.Background(), specialists.Input{
			TaskID:      "t-logs-2",
			Service:     "checkout-api",
			DeployedAt:  deployedAt,
			Attachments: map[string][]byte{"logs.jsonl": []byte(jsonl)},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res.Findings) != 1 || res.Findings[0].Support != specialists.SupportInconclusive {
			t.Fatalf("expected SupportInconclusive for pre-existing signature, got %+v", res)
		}
	})

	t.Run("handles malformed JSONL lines with bounded sample and rate cap", func(t *testing.T) {
		jsonl := strings.Join([]string{
			`not-json-line-1`,
			`{"timestamp":"bad-ts","level":"ERROR","service":"checkout-api","message":"oops"}`,
			`{"timestamp":"2026-12-01T09:13:00Z","level":"ERROR","service":"checkout-api","message":"ok"}`,
		}, "\n")

		res, err := spec.Investigate(context.Background(), specialists.Input{
			TaskID:      "t-logs-3",
			Service:     "checkout-api",
			DeployedAt:  deployedAt,
			Attachments: map[string][]byte{"logs.jsonl": []byte(jsonl)},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res.Findings) != 0 {
			t.Fatalf("expected 0 findings when malformed rate exceeded, got %+v", res.Findings)
		}
		joined := strings.Join(res.Unknowns, " | ")
		if !strings.Contains(joined, "sample lines: 1,2") || !strings.Contains(joined, "exceeds threshold") {
			t.Fatalf("expected bounded malformed line sample & rate error in Unknowns, got %+v", res.Unknowns)
		}
	})
}
