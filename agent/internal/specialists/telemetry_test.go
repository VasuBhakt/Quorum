package specialists_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"quorum/agent/internal/evidence"
	"quorum/agent/internal/specialists"
)

func TestTelemetrySpecialist(t *testing.T) {
	deployedAt := time.Date(2026, 12, 1, 9, 12, 0, 0, time.UTC)
	spec := specialists.NewTelemetrySpecialist(specialists.DefaultTelemetryConfig())

	t.Run("post-deploy step change supports hypothesis and passes evidence validator", func(t *testing.T) {
		csvData := strings.Join([]string{
			"timestamp,service,error_rate,p95_ms",
			"2026-12-01T09:00:00Z,checkout-api,0.004,120",
			"2026-12-01T09:02:00Z,checkout-api,0.005,125",
			"2026-12-01T09:04:00Z,checkout-api,0.003,118",
			"2026-12-01T09:06:00Z,checkout-api,0.004,122",
			"2026-12-01T09:08:00Z,checkout-api,0.004,121",
			"2026-12-01T09:13:00Z,checkout-api,0.075,680",
			"2026-12-01T09:14:00Z,checkout-api,0.080,710",
			"2026-12-01T09:15:00Z,checkout-api,0.079,705",
			"2026-12-01T09:16:00Z,checkout-api,0.082,720",
			"2026-12-01T09:17:00Z,checkout-api,0.078,695",
		}, "\n")

		res, err := spec.Investigate(context.Background(), specialists.Input{
			TaskID:      "t-1",
			Service:     "checkout-api",
			Deployment:  "release-2.8.1",
			DeployedAt:  deployedAt,
			Attachments: map[string][]byte{"metrics.csv": []byte(csvData)},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Health != specialists.HealthSucceeded || len(res.Findings) != 1 {
			t.Fatalf("expected 1 finding & SUCCEEDED, got %+v", res)
		}
		if res.Findings[0].Support != specialists.SupportSupported {
			t.Fatalf("expected SupportSupported, got %s (%s)", res.Findings[0].Support, res.Findings[0].Claim)
		}

		// Validate emitted evidence passes P2-03 validator
		evs := specialists.ToEvidence(res, deployedAt)
		if err := evidence.ValidateSet(evs, map[string]bool{"metrics.csv": true}, nil); err != nil {
			t.Fatalf("emitted evidence failed validator: %v", err)
		}
	})

	t.Run("second independent CSV with version column and non-target rows", func(t *testing.T) {
		csvData := strings.Join([]string{
			"timestamp,service,error_rate,p95_ms,version",
			"2026-12-01T08:50:00Z,payments-api,0.010,90,v1.0",
			"2026-12-01T08:52:00Z,auth-api,0.500,900,v3.0",
			"2026-12-01T08:55:00Z,payments-api,0.012,95,v1.0",
			"2026-12-01T09:00:00Z,payments-api,0.011,92,v1.0",
			"2026-12-01T09:05:00Z,payments-api,0.009,88,v1.0",
			"2026-12-01T09:10:00Z,payments-api,0.010,91,v1.0",
			"2026-12-01T09:14:00Z,payments-api,0.140,420,v1.1",
			"2026-12-01T09:16:00Z,payments-api,0.160,440,v1.1",
			"2026-12-01T09:18:00Z,payments-api,0.150,430,v1.1",
			"2026-12-01T09:20:00Z,payments-api,0.155,435,v1.1",
			"2026-12-01T09:22:00Z,payments-api,0.148,428,v1.1",
		}, "\n")

		res, err := spec.Investigate(context.Background(), specialists.Input{
			TaskID:      "t-2",
			Service:     "payments-api",
			Deployment:  "v1.1",
			DeployedAt:  deployedAt,
			Attachments: map[string][]byte{"metrics.csv": []byte(csvData)},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Findings[0].Support != specialists.SupportSupported {
			t.Fatalf("expected SupportSupported on second CSV, got %s", res.Findings[0].Support)
		}
		if len(res.Unknowns) == 0 || !strings.Contains(res.Unknowns[0], "ignored 1 rows") {
			t.Errorf("expected ignored non-target service count in Unknowns, got %+v", res.Unknowns)
		}
	})

	t.Run("pre-deploy onset contradicts deployment hypothesis", func(t *testing.T) {
		csvData := strings.Join([]string{
			"timestamp,service,error_rate,p95_ms",
			"2026-12-01T08:40:00Z,checkout-api,0.005,100",
			"2026-12-01T08:45:00Z,checkout-api,0.005,100",
			"2026-12-01T08:50:00Z,checkout-api,0.005,100",
			"2026-12-01T08:55:00Z,checkout-api,0.005,100",
			"2026-12-01T09:00:00Z,checkout-api,0.005,100",
			// Elevated BEFORE deployedAt (09:12:00Z)
			"2026-12-01T09:05:00Z,checkout-api,0.090,500",
			"2026-12-01T09:07:00Z,checkout-api,0.095,520",
			"2026-12-01T09:09:00Z,checkout-api,0.092,510",
			"2026-12-01T09:13:00Z,checkout-api,0.091,505",
			"2026-12-01T09:15:00Z,checkout-api,0.089,500",
			"2026-12-01T09:17:00Z,checkout-api,0.094,515",
			"2026-12-01T09:19:00Z,checkout-api,0.093,510",
			"2026-12-01T09:21:00Z,checkout-api,0.092,508",
		}, "\n")

		res, err := spec.Investigate(context.Background(), specialists.Input{
			TaskID:      "t-3",
			Service:     "checkout-api",
			Deployment:  "release-2.8.1",
			DeployedAt:  deployedAt,
			Attachments: map[string][]byte{"metrics.csv": []byte(csvData)},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res.Findings) != 1 || res.Findings[0].Support != specialists.SupportContradicted {
			t.Fatalf("expected SupportContradicted for pre-deploy onset, got %+v", res.Findings)
		}
	})

	t.Run("insufficient samples yields explicit unknown instead of guess", func(t *testing.T) {
		csvData := "timestamp,service,error_rate,p95_ms\n2026-12-01T09:15:00Z,checkout-api,0.09,500\n"
		res, err := spec.Investigate(context.Background(), specialists.Input{
			TaskID:      "t-4",
			Service:     "checkout-api",
			Deployment:  "release-2.8.1",
			DeployedAt:  deployedAt,
			Attachments: map[string][]byte{"metrics.csv": []byte(csvData)},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(res.Findings) != 0 || len(res.Unknowns) == 0 {
			t.Fatalf("expected 0 findings and explicit unknown, got %+v", res)
		}
	})
}
