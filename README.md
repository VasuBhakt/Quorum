<p align="center">
  <img src="forge-app/resources/icons/quorum-logo.svg" alt="Quorum logo" width="84" height="84" />
</p>

# Quorum

> **Evidence before action.** A Jira-native incident investigator that shows what the evidence supports, what remains unknown, and whether the documented recovery path is applicable—before a human authorizes a simulated action.

[![Competition](https://img.shields.io/badge/Atlassian_Codegeist-2026-0052CC?style=flat-square&logo=atlassian&logoColor=white)](https://developer.atlassian.com)
[![Forge](https://img.shields.io/badge/Forge-rovo:agentConnector-2684FF?style=flat-square&logo=jira&logoColor=white)](forge-app/manifest.yml)
[![Protocol](https://img.shields.io/badge/A2A-1.0_JSON--RPC_%2B_SSE-00875A?style=flat-square)](docs/01-ARCHITECTURE.md)
[![Go](https://img.shields.io/badge/Go-1.22%2B-00ADD8?style=flat-square&logo=go&logoColor=white)](go.mod)
[![Consensus](https://img.shields.io/badge/Evidence-Deterministic_Consensus-6554C0?style=flat-square)](docs/04-SPECIALISTS-AND-EVIDENCE.md)
[![Safety](https://img.shields.io/badge/Remediation-Simulated_Only-FF8B00?style=flat-square)](docs/SETUP-GUIDE.md)
[![License: MIT](https://img.shields.io/badge/License-MIT-green?style=flat-square)](LICENSE)

- 🏆 **Competition:** Atlassian Codegeist 2026 (*Apps for Software Teams* / `rovo:agentConnector`)
- 👤 **Team & Maintainer:** Solo Builder — **Swastik Bose** ([`@VasuBhakt`](https://github.com/VasuBhakt))

Quorum is a Jira-native remote incident investigation agent built with **Forge `rovo:agentConnector`** and **Agent2Agent (A2A) 1.0** over JSON-RPC 2.0 + Server-Sent Events (SSE).

When invoked on a Jira incident, Quorum retrieves only the issue context and attachments the invoking user is permitted to read, runs two independent deterministic diagnostic specialists in parallel (**Telemetry** and **Logs**) alongside a separate **Runbook Assessor**, reconciles their findings with source-linked provenance, and permits a **simulated** remediation proposal only when diagnostic consensus and all blocking recovery prerequisites pass. Execution requires an explicit, single-use typed command from the context owner in Rovo Chat.

---

## Core Design & Safety Guarantees

- **Deterministic consensus (no LLM in the evidence path):**
  - **Telemetry Specialist (`metrics.csv`):** Computes pre/post-deploy error rate medians, p95 latency, and sustained onset windows.
  - **Logs Specialist (`logs.jsonl`):** Normalizes/redacts dynamic tokens (`UUID`, `IP`, hex, numeric IDs) and detects new post-deploy error signatures.
  - **Runbook Assessor (`runbook.md`, `checks.json`):** Verifies recovery applicability and blocking vs. advisory prerequisites. **Never votes on cause.**
  - A hypothesis (`H-deploy-associated-regression`) is `supported` only when Telemetry and Logs agree within the configured onset tolerance without contradicting each other.
- **5-Gate Remediation & Single-Use Typed Approval:**
  - Proposals are `eligible` only when diagnosis is `supported`, the runbook assessor succeeded with an applicable runbook, all blocking checks are `satisfied`, and the action is allow-listed (`rollback`).
  - Tasks pause in `TASK_STATE_INPUT_REQUIRED` and require an exact single-use command in the same Rovo Chat thread (`APPROVE CONFIRM-XXXXXX ACK <advisory-id>` or `REJECT CONFIRM-XXXXXX`), bound to `installationId`, `cloudId`, `userAccountId`, `contextId`, `taskId`, `proposalHash`, and TTL. Plain-language approvals are rejected.
- **Simulated Remediation Only:**
  - v1 never modifies real production infrastructure; execution updates simulated sample deployment state (`release-2.8.1` → `release-2.8.0`) and appends an immutable audit timeline.
- **Strict Tenant & User Isolation:**
  - Verifies every inbound Forge Invocation Token (FIT) against Atlassian JWKS (`forge/invocation-token`, app ARI, expiry).
  - Resolves caller identity via Jira `GET /rest/api/3/myself` using `x-forge-oauth-user` only (never `appSystemToken` / `x-forge-oauth-system`).
  - Scopes installations, contexts, tasks, evidence, samples, approvals, and audit records by `installationId`, `cloudId`, and `userAccountId`.

---

## Architecture

| Component | Path | Purpose |
|---|---|---|
| **Forge App (UI Kit + Connector)** | [`forge-app/`](forge-app/) | Registers `rovo:agentConnector`, `jira:adminPage` (4-step Setup Wizard), `jira:issuePanel` (read-only 4-tab view: Diagnosis, Evidence, Remediation, Audit), and install/uninstall triggers (`render: native`, `@forge/react`). |
| **Go A2A 1.0 Service** | [`agent/`](agent/) | JSON-RPC 2.0 + SSE server (`SendMessage`, `SendStreamingMessage`, `GetTask`, `SubscribeToTask`, `CancelTask`), FIT + `/myself` auth middleware, deterministic specialists, correlation engine, approval gate, sample generator (`/api/sample*`), panel API (`/api/panel`), and `/healthz` / `/readyz` probes. |
| **Sample Fixtures** | [`fixtures/default/`](fixtures/default/) | Embedded default incident dataset (`metrics.csv`, `logs.jsonl`, `runbook.md`, `checks.json`) used by the one-click sample generator and E2E tests. |

---

## Quick Start for Jira Admins & Evaluators

> **Prerequisite:** A Jira Cloud site with **Rovo enabled** and Jira Admin access (for the Setup Wizard).

1. **[Install Quorum on Jira Cloud](https://developer.atlassian.com/console/install/021e1d66-e13e-4268-b459-94af2a451069?signature=AYABeO8bwdE%2Fw6J5ldq1SLC31pgAAAADAAdhd3Mta21zAEthcm46YXdzOmttczp1cy13ZXN0LTI6NzA5NTg3ODM1MjQzOmtleS83MDVlZDY3MC1mNTdjLTQxYjUtOWY5Yi1lM2YyZGNjMTQ2ZTcAuAECAQB4CxqLTo9l4lqXuFjNim1xJM%2Bp%2F3TVP9xHS2BrU5DRRucBPjRzTK7uzneurKBRBmHMfAAAAH4wfAYJKoZIhvcNAQcGoG8wbQIBADBoBgkqhkiG9w0BBwEwHgYJYIZIAWUDBAEuMBEEDGwe2Nkz6PpYkwaTrAIBEIA7paKnJKeaDsJ9kFZPXSjs92B66aqzgF0QM%2BnfuNigUCy1xtgJTh8%2Fbq0xb66M0IxemLaP9lf7iVJy%2FzYAB2F3cy1rbXMAS2Fybjphd3M6a21zOmV1LXdlc3QtMTo3MDk1ODc4MzUyNDM6a2V5LzQ2MzBjZTZiLTAwYzMtNGRlMi04NzdiLTYyN2UyMDYwZTVjYwC4AQICAHi9bVMAkme4qVQX1fQHo6ePw3H40A7cGfz7yrmSfBWMXgHN7ko4wqVSmJmtPlSdPgBwAAAAfjB8BgkqhkiG9w0BBwagbzBtAgEAMGgGCSqGSIb3DQEHATAeBglghkgBZQMEAS4wEQQMbsaCdpbTCByUXeK8AgEQgDvpMjY%2B3dAeI2di1ZZxBIWojwV41Kcs012dmKMGQNSgBve5tJ52mpWxQnIOQ9308Ie9BPAMo47BllIC9wAHYXdzLWttcwBLYXJuOmF3czprbXM6dXMtZWFzdC0xOjcwOTU4NzgzNTI0MzprZXkvNmMxMjBiYTAtNGNkNS00OTg1LWI4MmUtNDBhMDQ5NTJjYzU3ALgBAgIAeDYASx0XCjkny4iLV6vz%2BKtEGSGT6kdt0QRpkn6D%2FlVEATerbegHcD8h%2B3EQEDgfBhcAAAB%2BMHwGCSqGSIb3DQEHBqBvMG0CAQAwaAYJKoZIhvcNAQcBMB4GCWCGSAFlAwQBLjARBAxMG8DWfUr%2FxZCH0ekCARCAO8en7Q2XmCdoU2iV5QzYQA7Mxf7Sk3mY4sLl1AKJnTE%2BkqVTgd39Xu8pDuxjuJEi15Id46B8LdYdD8HOAgAAAAAMAAAQAAAAAAAAAAAAAAAAAJFp49jtPa52FY173fV7YDv%2F%2F%2F%2F%2FAAAAAQAAAAAAAAAAAAAAAQAAADIoODAtxAPkZRPa9kc6fW5txATOVKvWPFIfbgWO7SDstGZcHxnVVpNbDQGZDY0n7HZSjqccsjoVi6NISq%2B3OBJ0MGs%3D&product=jira)** using the Forge Distribution link (scopes: `read:jira-work`, `write:jira-work`, `read:jira-user`, `read:app-user-token`).
2. **Open the Setup Wizard:** In Jira, go to **Settings (⚙) → Jira apps → Quorum** and confirm **`A2A 1.0 Connected`** (click **Test Connection** if the backend is waking from idle).
3. **Load Sample Incident:** Select a target Jira project and click **Load Sample Incident** to create a real Jira issue with the `Quorum context` block and all four evidence attachments.
4. **Investigate & Approve in Rovo Chat:**
   - Open the created issue → **Ask Rovo → Quorum** → send `@Quorum please investigate <ISSUE-KEY>`.
   - Inspect the **Quorum** issue panel (**Diagnosis**, **Evidence**, **Remediation**, **Audit**).
   - Send the exact displayed approval command (e.g. `APPROVE CONFIRM-XXXXXX ACK notify-db-owner-notice`) in the same Rovo Chat thread to run the simulated rollback.

For Bring-Your-Own-Incident schemas and troubleshooting, see [docs/SETUP-GUIDE.md](docs/SETUP-GUIDE.md).

---

## Local Development & Verification

### Prerequisites
- Go `1.22+`
- Node.js `22.x` or `24.x` (for Forge UI Kit bundling / Forge CLI)

### Configuration
Copy [`agent/.env.example`](agent/.env.example) to `.env` for local runs. All thresholds, timeouts, URLs, and fault-injection flags are environment-configured (`agent/internal/config/config.go`).

### Run & Test
```bash
# Static analysis & full Go test suite (13 test packages)
go vet ./...
go test -count=1 ./...

# Gate G5: 10-run reliability suite (Scenario A rollback + Scenario B specialist crashes)
go test -race -count=1 -v ./agent/internal/orchestrator -run TestTenRunReliability_P409

# Headless end-to-end verification (in-memory SQLite + embedded fixtures)
go run ./agent/cmd/e2e

# Build Forge UI Kit bundles (admin & issue panel)
cd forge-app && npm run build
```

---

## Key Documentation

- [Documentation Index](docs/INDEX.md)
- [Setup & Admin Guide](docs/SETUP-GUIDE.md)
- [Hosting Hardening & Operations Runbook](docs/OPERATIONS-RUNBOOK.md)
- [Architecture Specification](docs/01-ARCHITECTURE.md)
- [Master Plan](docs/02-MASTER-PLAN.md)
- [Project Status & Gate Evidence](docs/STATUS.md)
- [Architecture Decision Records](docs/DECISIONS.md)

---

## License

Licensed under the [MIT License](LICENSE) (`Copyright (c) 2026 Swastik Bose`).
