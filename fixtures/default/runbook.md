# Checkout API Rollback Runbook

Applies to: checkout-api

## Symptoms
- Sustained 5xx error rate delta >= 2% after deployment
- Database connection pool exhaustion errors in service logs

## Diagnosis
1. Inspect `metrics.csv` around `deployed_at` for sustained error rate and p95 latency regression
2. Inspect `logs.jsonl` for new post-deployment error signatures

## Rollback
1. Freeze progressive delivery for `checkout-api`
2. Revert `checkout-api` from `release-2.8.1` back to `release-2.8.0` (simulated)
3. Monitor pod readiness and error rate recovery for 10 minutes

## Preconditions
- `db-compatibility-check`: Confirm database schema compatibility with `release-2.8.0`
- `notify-db-owner-notice`: Notify database on-call owner of planned rollback

## Verification
- Error rate returns below 0.5% over 5 consecutive samples
- p95 latency stabilizes at <= 150ms baseline

## Limitations
- Rollback does not undo destructive schema migrations
- Applies only in simulated sample environment
