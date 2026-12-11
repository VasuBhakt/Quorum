# Quorum — Setup & Admin Guide

This guide covers everything needed for an administrator or evaluator to install Quorum on a Jira Cloud site, run the built-in simulated incident investigation, test custom incident attachments, and troubleshoot common issues without developer assistance.

---

## 1. What Quorum Does (and Does Not Do)

- **Deterministic consensus diagnosis:** Runs two independent diagnostic specialists (**Telemetry** on `metrics.csv` and **Logs** on `logs.jsonl`) in parallel. A third role (**Runbook Assessor** on `runbook.md` and `checks.json`) checks recovery applicability and prerequisites but **never votes on cause**.
- **Strict evidence provenance:** Every finding links back to its Jira attachment and row/line locator. Missing inputs and specialist conflicts are surfaced explicitly rather than hidden.
- **User-scoped permissions only:** Quorum reads and creates Jira data strictly using the invoking user's delegated OAuth token (`x-forge-oauth-user`). It never uses `appSystemToken` or elevated fallback credentials.
- **Simulated remediation only:** No real infrastructure, deployment, or database is modified. A remediation proposal is eligible only when the diagnosis is `supported` and all blocking prerequisites pass, and execution requires a single-use typed command in Rovo Chat.

---

## 2. Prerequisites

1. **Jira Cloud site with Rovo enabled** (required for `rovo:agentConnector` chat invocations).
2. **Quorum Forge app installed** via the provided Forge installation/distribution link (scopes: `read:jira-work`, `write:jira-work`, `read:jira-user`, `read:app-user-token`).
3. **Standard Jira user permissions** on at least one Jira project if you want to use the one-click sample generator:
   - `Browse projects`
   - `Create issues`
   - `Create attachments`

> Confluence is **not** required. All sample inputs live directly on the Jira issue.

---

## 3. First-Run Setup Wizard (Under 10 Minutes)

### Step 1 — Open Quorum Setup & Test Connection
1. In Jira, click the **Settings gear (⚙)** → **Jira apps** (or **Marketplace apps**).
2. In the left sidebar under **Apps**, open **Quorum**.
3. Confirm the status badge shows **`A2A 1.0 Connected`**.
   - Site installation is auto-provisioned from your verified Forge Invocation Token (FIT) — you do not need to paste any secret or Cloud ID.
   - If the service just woke up from idle sleep, click **Test Connection** once to confirm reachability.

### Step 2 — Load Sample Incident
1. Under **Step 2: Load Sample Incident (Simulated)**, choose a **Target Jira Project** from the dropdown.
2. Click **Load Sample Incident**.
3. Quorum creates a real Jira issue (e.g. `ITO-101`) containing:
   - The `Quorum context` block (`service: checkout-api`, `deployment: release-2.8.1`, `deployed_at: 2026-12-01T09:12:00Z`)
   - Four attached evidence files: `metrics.csv`, `logs.jsonl`, `runbook.md`, and `checks.json`
   - Matching simulated environment state (`release-2.8.1`, `degraded (simulated)`).

### Step 3 — Run Deterministic Investigation
1. Click the generated issue link (e.g. `ITO-101`) to open it in Jira.
2. Open **Ask Rovo** (or **Agents** on Jira Service Management issues), select **Quorum**, and send:
   ```text
   @Quorum please investigate <ISSUE-KEY>
   ```
3. Open the **Quorum** panel on the Jira issue (via the **Quorum** action button or issue panel list) and review its four tabs:
   - **Diagnosis:** Hypothesis (`H-deploy-associated-regression`), support level (`supported` / `plausible` / `unknown`), and specialist health table.
   - **Evidence:** Source-linked findings and **Unknowns & Input Gaps** (such as the missing advisory check `notify-db-owner-notice`).
   - **Remediation:** Read-only proposal status (`eligible` or `blocked`), proposal hash, and blocking vs. advisory prerequisites.
   - **Audit:** Append-only timeline scoped to your account and installation.

### Step 4 — Typed Human Approval & Reset
1. The **Quorum** issue panel is strictly read-only in v1. Copy the exact single-use approval command displayed in the panel banner or Rovo Chat, for example:
   ```text
   APPROVE CONFIRM-XXXXXX ACK notify-db-owner-notice
   ```
2. Paste and send that exact command in the **same Rovo Chat thread**.
   - Plain-language replies (e.g. `yes`, `looks good`, `go ahead`) are rejected.
   - To decline without executing, send `REJECT CONFIRM-XXXXXX`.
3. Verify the **Simulated Remediation Complete** message in Rovo Chat (`release-2.8.1` → `release-2.8.0`) and refresh the **Quorum** panel to see **`Completed`** and the updated **Audit** timeline.
4. To repeat the demo cleanly, return to **Jira apps → Quorum** and click **Reset Sample**. This idempotently restores the issue summary/description, ensures all four files are attached without duplicates, cancels any active task, and returns the issue panel to **`Ready`**.

---

## 4. Bring-Your-Own-Incident Format

You can also create your own Jira issue (no sample generator needed) with a `Quorum context` block in the description and attach your own files:

### Description (`Quorum context` block)
```text
Quorum context
service: checkout-api
deployment: release-2.8.1
deployed_at: 2026-12-01T09:12:00Z
```

### Attachments
1. **`metrics.csv`** — Header + rows with `timestamp,service,error_rate,p95_ms,version`:
   ```csv
   timestamp,service,error_rate,p95_ms,version
   2026-12-01T09:05:00Z,checkout-api,0.004,118,release-2.8.0
   2026-12-01T09:13:00Z,checkout-api,0.068,425,release-2.8.1
   ```
2. **`logs.jsonl`** — One JSON object per line with `timestamp`, `level`, `service`, and `message`:
   ```json
   {"timestamp":"2026-12-01T09:13:00Z","level":"error","service":"checkout-api","message":"db connection pool exhausted req=11111111-1111-1111-1111-111111111111 host=10.0.1.5:5432"}
   ```
3. **`runbook.md`** — Markdown containing `Applies to: <service>` and sections for `## Symptoms`, `## Diagnosis`, `## Rollback` (or `## Mitigation` with numbered steps), `## Preconditions`, `## Verification`, and `## Limitations`.
4. **`checks.json`** — Prerequisite verification records:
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
           "observedAt": "2026-12-01T09:20:00Z",
           "basis": "Compatibility report matches rollback target"
         }
       }
     ]
   }
   ```

---

## 5. Troubleshooting

| Symptom | Cause | Remedy |
|---|---|---|
| **Agent unreachable / `Agent Offline`** | Free-tier backend spun down after inactivity, `/healthz` is unreachable, or Forge browser CDN DNS (`*.cdn.prod.atlassian-dev.net`) is blocked by local DNS. | Click **Test Connection** on the Quorum Setup page to wake the backend and verify `/healthz`. If Jira panels stall on a grey skeleton with `ERR_NAME_NOT_RESOLVED`, ensure `*.cdn.prod.atlassian-dev.net` is allowed or enable DNS-over-HTTPS (`1.1.1.1` / `8.8.8.8`). |
| **Quorum not visible in Rovo Chat** | Rovo is not enabled on the Jira site, or a non-contributor is testing a `development` install instead of `production`. | Confirm Rovo is active on the Jira Cloud site. For external/non-contributor users, install the `production` Forge distribution link and run `forge install --upgrade` after scope updates. |
| **Missing attachments / `Unknowns & Input Gaps`** | One or more of `metrics.csv`, `logs.jsonl`, `runbook.md`, or `checks.json` is missing or misnamed on the issue. | Attach the exact filenames to the Jira issue (or click **Reset Sample** on the Quorum Setup page to re-upload missing sample files) and start a new Rovo Chat investigation. |
| **Insufficient issue permissions (`HTTP 403` or `permission_denied`)** | Quorum invokes Jira strictly with your `x-forge-oauth-user` token and never elevates privileges. | Confirm you have `Browse projects`, `Create issues`, and `Create attachments` on the chosen project (or select a different project in Step 2), and confirm you accepted the `write:jira-work` scope during `forge install --upgrade`. |
| **Expired or rejected approval challenge** | Approval challenges expire after `15m` (configurable via `APPROVAL_TTL`), bind to the original user/task/proposal hash, and reject plain-language text. | Send the exact typed `APPROVE CONFIRM-... ACK ...` command in the same Rovo Chat thread. If expired or if the server restarted, start a fresh investigation (`@Quorum please investigate <ISSUE-KEY>`). |
| **Reset Sample fails** | Project write permission missing, or the app was not upgraded after adding `write:jira-work`. | Run `forge install --upgrade` if needed, verify project permissions, and retry **Reset Sample** (if the original sample issue was deleted, Reset recreates a new one automatically). |

---

## 6. Privacy & Security Statement

> Quorum retrieves Jira data using the permissions of the person who invoked it (`x-forge-oauth-user`). Investigation conversations, evidence, approvals, and audit timelines are scoped to that user and site installation. Quorum does not use an app-wide system identity to read or write issues. All remediation actions change simulated state only and never execute changes against production infrastructure.
