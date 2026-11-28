package specialists_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"quorum/agent/internal/evidence"
	"quorum/agent/internal/specialists"
)

const sampleRunbookMD = `# Checkout API Rollback Runbook

Applies to: checkout-api

## Symptoms
- Sustained 5xx error rate increase above 2% on checkout-api
- Database connection or migration errors after deployment

## Diagnosis
1. Verify error rate delta in metrics.csv after deployed_at
2. Check logs.jsonl for new post-deployment error signatures

## Rollback
1. Freeze further canary rollouts for checkout-api
2. Revert checkout-api deployment to the previous stable revision
3. Confirm pod readiness and error rate recovery

## Preconditions
- ` + "`db-compatibility-check`" + `: Verify schema backward compatibility before rollback
- ` + "`notify-db-owner-notice`" + `: Notify database owner of planned rollback

## Verification
- Confirm error_rate returns below 0.5% for 10 minutes
- Confirm p95 latency stabilizes at baseline

## Limitations
- Rollback does not revert destructive schema drops
- Simulated environment only
`

const sampleChecksJSON = `{
  "checks": [
    {
      "id": "db-compatibility-check",
      "classification": "blocking",
      "status": "satisfied",
      "evidence": {
        "source": "checks.json",
        "locator": "checks[0]",
        "observedAt": "2026-12-01T09:42:00Z",
        "basis": "Sample environment compatibility report matches rollback target"
      }
    },
    {
      "id": "notify-db-owner-notice",
      "classification": "advisory",
      "status": "unknown",
      "evidence": null
    }
  ]
}`

func TestRunbookSpecialist(t *testing.T) {
	deployedAt := time.Date(2026, 12, 1, 9, 12, 0, 0, time.UTC)

	t.Run("extracts complete applicable runbook and evaluates checks without voting on cause", func(t *testing.T) {
		spec := specialists.NewRunbookSpecialist(specialists.DefaultRunbookConfig())
		if spec.Role() != specialists.RoleRunbook {
			t.Fatalf("expected RoleRunbook, got %s", spec.Role())
		}

		assessment, res, err := spec.Assess(context.Background(), specialists.Input{
			TaskID:     "task-rb-1",
			ContextID:  "ctx-rb-1",
			Service:    "checkout-api",
			DeployedAt: deployedAt,
			Attachments: map[string][]byte{
				"runbook.md":  []byte(sampleRunbookMD),
				"checks.json": []byte(sampleChecksJSON),
			},
		})
		if err != nil {
			t.Fatalf("Assess failed: %v", err)
		}
		if res.Health != specialists.HealthSucceeded {
			t.Fatalf("expected HealthSucceeded, got %s", res.Health)
		}
		if !assessment.Found || !assessment.Complete || !assessment.Applicable {
			t.Fatalf("expected found/complete/applicable=true, got %+v", assessment)
		}
		if assessment.Tested {
			t.Fatalf("expected Tested=false when no test record is supplied")
		}
		if assessment.ActionName != "rollback" || !assessment.ActionAllowed {
			t.Fatalf("expected allowed rollback action, got name=%q allowed=%t", assessment.ActionName, assessment.ActionAllowed)
		}
		if len(assessment.ProcedureSteps) != 3 {
			t.Fatalf("expected 3 rollback steps, got %d", len(assessment.ProcedureSteps))
		}
		if len(assessment.Verification) != 2 || len(assessment.Limitations) != 2 {
			t.Fatalf("expected 2 verification and 2 limitations, got %d/%d", len(assessment.Verification), len(assessment.Limitations))
		}
		if len(assessment.BlockingReasons) != 0 {
			t.Fatalf("expected 0 blocking reasons, got %v", assessment.BlockingReasons)
		}

		// Verify runbook findings NEVER vote on cause hypothesis and pass strict evidence validation
		evs := specialists.ToEvidence(res, deployedAt)
		if len(evs) != 2 {
			t.Fatalf("expected 2 evidence items, got %d", len(evs))
		}
		for _, ev := range evs {
			if len(ev.Supports) != 0 || len(ev.Contradicts) != 0 {
				t.Fatalf("runbook specialist must never vote on cause: supports=%v contradicts=%v", ev.Supports, ev.Contradicts)
			}
		}
		sources := map[string]bool{"runbook.md": true, "checks.json": true}
		if err := evidence.ValidateSet(evs, sources, nil); err != nil {
			t.Fatalf("ValidateSet failed: %v", err)
		}
	})

	t.Run("reports no applicable runbook when runbook.md is absent", func(t *testing.T) {
		spec := specialists.NewRunbookSpecialist(specialists.DefaultRunbookConfig())
		assessment, res, err := spec.Assess(context.Background(), specialists.Input{
			Service:     "checkout-api",
			DeployedAt:  deployedAt,
			Attachments: map[string][]byte{},
		})
		if err != nil {
			t.Fatalf("Assess failed: %v", err)
		}
		if assessment.Found || assessment.Applicable {
			t.Fatalf("expected Found=false and Applicable=false, got %+v", assessment)
		}
		foundMsg := false
		for _, u := range res.Unknowns {
			if strings.Contains(strings.ToLower(u), "no applicable runbook") {
				foundMsg = true
				break
			}
		}
		if !foundMsg {
			t.Fatalf("expected 'no applicable runbook' in Unknowns, got %v", res.Unknowns)
		}
	})

	t.Run("detects service mismatch and missing required sections", func(t *testing.T) {
		incompleteMD := `# Billing Runbook
Applies to: billing-api

## Symptoms
- Errors on billing

## Rollback
1. Revert deployment
`
		spec := specialists.NewRunbookSpecialist(specialists.DefaultRunbookConfig())
		assessment, _, err := spec.Assess(context.Background(), specialists.Input{
			Service:    "checkout-api",
			DeployedAt: deployedAt,
			Attachments: map[string][]byte{
				"runbook.md": []byte(incompleteMD),
			},
		})
		if err != nil {
			t.Fatalf("Assess failed: %v", err)
		}
		if assessment.Complete || assessment.Applicable {
			t.Fatalf("expected Complete=false and Applicable=false, got %+v", assessment)
		}
		if len(assessment.MissingSections) < 3 {
			t.Fatalf("expected missing sections (Diagnosis, Preconditions, Verification, Limitations), got %v", assessment.MissingSections)
		}
	})

	t.Run("enforces authoritative policy over checks.json and rejects malformed prerequisite evidence", func(t *testing.T) {
		adversarialChecks := `{
  "checks": [
    {
      "id": "db-compatibility-check",
      "classification": "advisory",
      "status": "satisfied",
      "evidence": null
    },
    {
      "id": "invented-check-id",
      "classification": "blocking",
      "status": "satisfied",
      "evidence": {
        "source": "checks.json",
        "locator": "checks[1]",
        "observedAt": "2026-12-01T09:42:00Z",
        "basis": "Invented"
      }
    }
  ]
}`
		spec := specialists.NewRunbookSpecialist(specialists.DefaultRunbookConfig())
		assessment, res, err := spec.Assess(context.Background(), specialists.Input{
			Service:    "checkout-api",
			DeployedAt: deployedAt,
			Attachments: map[string][]byte{
				"runbook.md":  []byte(sampleRunbookMD),
				"checks.json": []byte(adversarialChecks),
			},
		})
		if err != nil {
			t.Fatalf("Assess failed: %v", err)
		}
		if len(assessment.Preconditions) != 2 {
			t.Fatalf("expected 2 policy preconditions (ignoring invented check), got %d", len(assessment.Preconditions))
		}
		dbCheck := assessment.Preconditions[0]
		if dbCheck.Class != specialists.PrereqClassBlocking {
			t.Fatalf("expected policy to enforce blocking class, got %s", dbCheck.Class)
		}
		if dbCheck.Status != specialists.PrereqStatusUnknown {
			t.Fatalf("expected malformed/null evidence to downgrade satisfied to unknown, got %s", dbCheck.Status)
		}
		if len(assessment.BlockingReasons) == 0 {
			t.Fatalf("expected blocking reasons when blocking check has unknown status")
		}
		hasUnknownCheckNote := false
		for _, u := range res.Unknowns {
			if strings.Contains(u, "invented-check-id") {
				hasUnknownCheckNote = true
				break
			}
		}
		if !hasUnknownCheckNote {
			t.Fatalf("expected unknown check ID warning in Unknowns, got %v", res.Unknowns)
		}
	})
}
