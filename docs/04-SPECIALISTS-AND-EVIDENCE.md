# 04. Specialists, evidence and remediation gates

**Status:** Product contract proposal. Algorithms and thresholds must be tested on more than the sample fixture.  
**Core principle:** deterministic evidence only; no LLM creates, modifies or corroborates evidence in v1.

## 1. Inputs

| Input | Source | Used by |
|---|---|---|
| Incident context | Jira issue: summary, description, labels and permitted fields | All roles |
| `metrics.csv` | Jira issue attachment (or local test fixture) | Telemetry |
| `logs.jsonl` | Jira issue attachment (or local test fixture) | Logs |
| `runbook.md` | Jira issue attachment (default / required for sample) | Runbook assessor |
| `checks.json` | Jira issue attachment (default / required for sample) | Runbook assessor |
| Optional Confluence runbook | User-authorized Confluence page | Runbook assessor only; stretch / optional |

The Go service obtains the files through Jira REST using `x-forge-oauth-user`. The initial A2A message does not contain attachments or a complete issue export. It must not use a privileged system token as a fallback. A missing or inaccessible file produces a typed input finding.

## 2. Jira issue context block

The issue description contains a block such as:

```text
Quorum context
service: checkout-api
deployment: release-2.8.1
deployed_at: 2026-12-01T09:12:00Z
```

Parse only documented keys. Missing values become explicit unknowns. Do not accept arbitrary URLs as trusted data sources; any URL-based Confluence lookup must validate the host, content ID, user permission and allow-listed Atlassian API origin.

## 3. File contracts

### `metrics.csv`

Header: `timestamp,service,error_rate,p95_ms[,version]`.

- `timestamp`: RFC 3339 timestamp with timezone (fixtures use UTC).
- `service`: service identifier; ignore non-target services and report their count.
- `error_rate`: fraction between 0 and 1.
- `p95_ms`: finite, non-negative number.
- Minimum usable sample count and window width are configuration values; insufficient data yields `unknown`, not a guessed result.

### `logs.jsonl`

One JSON object per line with `timestamp`, `level`, `service`, `message`; optional `version` and `request_id`. Invalid lines are counted and a bounded sample of line numbers is shown. Do not display full potentially sensitive log lines by default.

### `runbook.md`

Required sections: `Symptoms`, `Diagnosis`, `Mitigation` or `Rollback`, `Preconditions`, `Verification`, `Limitations`. Procedure steps are ordered list items. Include `Applies to: <service>` near the top. A found procedure is not proof it has been tested.

### `checks.json`

Contains machine-readable prerequisite evidence. Example:

```json
{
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
}
```

Only allow enumerated check IDs declared in the runbook / policy. An input file cannot invent that a check is blocking or change the action allow-list. The policy configuration is authoritative; `checks.json` supplies evidence status only.

## 4. Common evidence object

Every finding includes a stable ID, specialist, claim, kind, provenance, timestamp, basis, confidence label and explicit hypothesis relations.

```json
{
  "id": "ev-telemetry-001",
  "specialist": "telemetry",
  "claim": "Error rate rose from 0.4% to 7.9% after 09:14Z",
  "kind": "observation",
  "source": {
    "type": "attachment",
    "reference": "metrics.csv",
    "locator": "rows 41-60"
  },
  "observedAt": "2026-12-01T09:14:00Z",
  "createdAt": "2026-12-01T09:41:03Z",
  "timeRange": {
    "start": "2026-12-01T09:10:00Z",
    "end": "2026-12-01T09:40:00Z"
  },
  "confidence": {
    "label": "high",
    "basis": "n=30 post, n=40 pre; post median 19x baseline"
  },
  "supports": ["H-deploy-associated-regression"],
  "contradicts": [],
  "derivedFrom": []
}
```

Validation rules:

- `specialist`, `claim`, `kind`, `source.type`, `source.reference`, `source.locator`, `observedAt`, `createdAt`, `confidence.basis` are required.
- `kind` is `observation` (directly measured) or `inference` (computed from observations).
- Inference evidence must list `derivedFrom` evidence IDs.
- Every ID referenced by supports / contradicts / derivedFrom must exist.
- Unknown / permission denied / parse failure is represented as a typed role result, not a fabricated finding.
- No finding can cite a source not actually retrieved by the authorized adapter.

## 5. Diagnostic specialist algorithms

### 5.1 Telemetry

**Question:** Did the target service's health change, when did it change, and what magnitude is supported by the available sample?

Initial deterministic algorithm:

1. Parse and validate rows; select the target service.
2. Build pre-deployment and post-deployment windows from `deployed_at`.
3. Require configured minimum row counts in each window.
4. Compute robust baseline and post summaries (median and a high percentile); avoid mean-only scoring where outliers dominate.
5. Detect a sustained threshold crossing using a threshold derived from baseline spread and configured minimum effect.
6. Report onset, magnitude, persistence, sample sizes and exact row locators.
7. If onset precedes deployment, emit contradiction evidence for `H-deploy-associated-regression`.
8. If onset is within the configured post-deploy window, emit supporting evidence, phrased as temporal association, not causality.

Edge cases: too few rows, malformed time, flat data, gaps, multiple deployments, pre-deploy onset, service mismatch. These must produce typed uncertainty / conflict results.

### 5.2 Logs

**Question:** Did a new error signature appear after the deployment and become a material share of failures?

Initial deterministic algorithm:

1. Parse JSONL with line numbers; count invalid lines.
2. Filter to target service and error-level records under the configured policy.
3. Normalize volatile values in messages (numeric IDs, UUIDs, IPs, hex strings) into stable signatures.
4. Count signatures in pre- and post-deployment windows.
5. Find signatures first observed after deployment; calculate share of post-window errors and sample count.
6. Emit evidence only when minimum counts and configured share threshold are met.
7. Report top signatures with bounded, redacted examples and precise line locators.

Edge cases: no errors, all signatures pre-existing, tiny sample, high invalid-line rate, a new signature below threshold.

### 5.3 Runbook assessor (recovery only)

**Question:** Is there an applicable recovery procedure, and are its prerequisites evidenced?

1. Parse `runbook.md`; check service match, symptom match, procedure steps, preconditions, verification and limitations.
2. Resolve each precondition against policy-declared check IDs and `checks.json` evidence.
3. Classify each prerequisite as `blocking` or `advisory` based on the policy / runbook schema, not the user's assertion in the data file.
4. Mark status `satisfied`, `unsatisfied` or `unknown`; include source and locator for satisfied checks.
5. Determine procedure quality: `found`, `complete`, `applicable`; report `tested` only if a separate test record is supplied and verified.
6. Never infer that a procedure is safe merely because it is documented.

Failure cases: missing/inaccessible file, no applicable procedure, missing section, service mismatch, unknown check ID, malformed prerequisite evidence. Any assessor failure blocks remediation but does not change diagnostic cause support.

## 6. Correlation and quorum rules

The single v1 hypothesis is `H-deploy-associated-regression`.

- **R1 — Temporal association:** telemetry onset after deploy inside configured window supports the hypothesis; onset before deploy contradicts it.
- **R2 — New failure signature:** a material new post-deployment log signature supports the hypothesis.
- **R3 — Cross-signal consistency:** telemetry onset and log signature first-seen time must agree within configured tolerance; otherwise record conflict.
- **R4 — Diagnostic quorum:** both Telemetry and Logs must support the same hypothesis, neither may contradict, and no unresolved conflict may remain for support=`supported`.
- **R5 — Role failure:** if either diagnostic specialist fails or is inconclusive, support cannot exceed `plausible`. If both fail / neither supports, support=`unknown`.
- **R6 — Recovery applicability:** the runbook assessor checks applicability and prerequisites only; its findings never increase or decrease cause support.

| Result | Definition | Can a proposal be built? |
|---|---|---|
| `supported` | Both diagnostic specialists support, neither contradicts, and no unresolved diagnostic conflict | Only if all recovery gates also pass |
| `plausible` | Partial support, failed/inconclusive diagnostic, or unresolved conflict | **No** |
| `unknown` | No diagnostic support | **No** |

Do not call `supported` "confirmed". It is a rule-based evidence level, not proof of causation.

## 7. Recovery policy and prerequisite classes

Each recovery procedure contains an explicit action allow-list and prerequisites. Every prerequisite is either:

- **Blocking:** must be `satisfied` with evidence before a proposal may be built. `unknown` or `unsatisfied` blocks the proposal and cannot be waived in v1.
- **Advisory:** may remain `unknown`; the proposal can be built only if the context owner explicitly acknowledges that specific advisory uncertainty. Acknowledgement does not change the prerequisite status.

For the default sample:

| ID | Class | Default status | Behavior |
|---|---|---|---|
| `db-compatibility-check` | Blocking | Satisfied (fixture evidence) | Must have evidence; unknown/unsatisfied blocks |
| `notify-db-owner-notice` | Advisory | Unknown | User must acknowledge before approval |

The runbook assessor does not decide to downgrade a blocking prerequisite. The app's trusted policy defines the class. `checks.json` cannot change it.

## 8. Proposal eligibility rule

Build a remediation proposal if and only if:

1. Cause support is `supported`.
2. The recovery assessor completed successfully.
3. The procedure is applicable to the target service and symptoms.
4. Every blocking prerequisite is evidenced as `satisfied`.
5. The proposed action exists in the simulation allow-list.

Otherwise preserve findings and diagnosis but return `proposalStatus=blocked` with machine-readable reasons. A blocked informational suggestion must not expose an executable approval command.

## 9. Approval and simulation contract

If eligible, a proposal lists action, procedure source, preconditions and their classes/statuses, risk/limitations, expected simulated effect, and verification steps. Unknown advisory prerequisites appear prominently.

The approval service generates a one-time challenge and binds it to installation, cloud, authenticated user, context, task, proposal hash and expiry. Only exact typed commands in the same Rovo Chat context are accepted. See `docs/01-ARCHITECTURE.md` section 9. The executor changes sample state only and records before/after values. It has no network client for real infrastructure.

## 10. Default fixtures

```text
fixtures/
  default/
    incident-description.txt
    metrics.csv
    logs.jsonl
    runbook.md
    checks.json
  conflict/
    metrics.csv
    logs.jsonl
  no-runbook/
    metrics.csv
    logs.jsonl
  malformed/
    metrics.csv
    logs.jsonl
```

Fixtures power automated tests and the default demo. They are not the only supported input path. At least one second, different CSV and JSONL dataset must be tested before claiming bring-your-own-data support.
