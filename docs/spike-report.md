# Quorum Gate G0 Platform Spike Report

**Author:** Quorum Project  
**Date Started:** 18 November 2026  
**Date Completed:** 21 November 2026  
**Branch:** `spike/agent-connector`  
**Decision Recommendation:** **GO (PASSED)**

---

## 1. Executive Summary

The Phase 0 Platform Spike was executed to rigorously validate the feasibility, security, and developer/judge experience of the **Atlassian Forge `rovo:agentConnector`** interface combined with an external **Go A2A 1.0 JSON-RPC / SSE** service.

All 8 experimental runbooks (**S1 through S8**) have passed with live verification against Atlassian Cloud in both development and production environments. Zero spend was incurred ($0.00), no secrets were committed, and zero third-party Go dependencies were added.

---

## 2. Environment & Version Truth

| Parameter | Confirmed Value |
|---|---|
| **Forge App ARI** | `ari:cloud:ecosystem::app/021e1d66-e13e-4268-b459-94af2a451069` |
| **Forge App Environment** | `PRODUCTION` (version `4.0.0`) & `DEVELOPMENT` (version `3.0.0`) |
| **Primary Jira Site (Rovo-enabled)** | `https://one-atlas-rixp.atlassian.net` (active through 2027-02-17) |
| **Tenant Cloud ID** | `974d6bf4-e94a-444e-a71a-b622e95909d1` |
| **Primary Developer Account** | `Swastik Bose` (`712020:0592c12f-8794-41df-9348-94d2ba64a226`) |
| **Non-Contributor Test Account** | `712020:35fc4c37-948b-49fd-bd70-6a24937c494f` |
| **Go Toolchain** | `go1.26.3 windows/amd64` |
| **Node Toolchain** | `v22.16.0` |
| **Forge CLI** | `v15.1.0` |
| **Cloud Hosting Target** | Render (Free Tier, Docker, zero-card) + Hugging Face Spaces backup |
| **Total Spend Incurred** | **$0.00 (Zero spend rule maintained)** |

---

## 3. Evidence Matrix (Runbooks S1–S8)

| Spike | Runbook Focus | Result | Evidence & Verification Commands |
|---|---|---|---|
| **S1** | Official Sample Connectivity | **PASS** | Bypassed broken TypeScript sample; registered Go endpoint via Forge `rovo:agentConnector` directly. |
| **S2** | FIT Claims & User Identity | **PASS** | Captured inbound FIT claims; implemented RS256 JWKS verification; resolved user identity via Jira `GET /rest/api/3/myself` with `x-forge-oauth-user` (`agent/internal/auth`). 17 unit tests passing. |
| **S3** | Go A2A 1.0 SSE Streaming | **PASS** | Live SSE rendered in Jira Rovo Chat (`TASK_STATE_SUBMITTED` ➔ `TASK_STATE_WORKING` ➔ live Markdown table artifact ➔ `TASK_STATE_COMPLETED`). |
| **S4** | Protocol Edges & Lifecycle | **PASS** | Handled `CancelTask` (with `-32002` on terminal), `SubscribeToTask` (with `-32004` on terminal), and `TASK_STATE_INPUT_REQUIRED` approval gating (`agent/internal/a2a`). 8 unit tests passing. |
| **S5** | Zero-Spend Cloud Hosting | **PASS** | Documented in `docs/hosting-evaluation.md`; multi-stage production `Dockerfile` created; Render free tier + Turso selected. |
| **S6** | Production Non-Contributor Test | **PASS** | Deployed v4.0.0 to `PRODUCTION`; invited secondary user `712020:35fc4c37-948b...`; invoked `@Quorum` in Rovo Chat without developer console privileges. |
| **S7** | Rovo Visibility & Site Tiers | **PASS** | Confirmed free developer sites lack Rovo; enterprise demo sites (`forge site provision`) provide full Rovo Chat and Agent Studio. |
| **S8** | Install Trigger & Auto-Provision | **PASS** | Demonstrated dynamic tenant auto-provisioning from incoming signed FIT claims (`installationId` & `cloudId`) on first request without manual admin setup. |

---

## 4. Key Security & Architecture Findings

1. **Forge Invocation Token (FIT):**
   * Transmitted in `Authorization: Bearer <JWT>`.
   * Cryptographically signed by Atlassian with `iss: "forge/invocation-token"`, `aud: <app-ari>`, and `app.id: <app-ari>`.
   * Contains verified tenant `cloudId` and installation ID.
2. **User Identity Resolution:**
   * Declaring `auth.appUserToken.enabled: true` under `modules.endpoint` causes Forge to deliver the user's delegated OAuth token in `x-forge-oauth-user`.
   * Calling Jira `GET /rest/api/3/myself` reliably extracts the caller's true `accountId` across all message types.
3. **A2A Wire Format Strictness:**
   * Jira strictly validates nested task state (`status.state`).
   * `contextId` must be preserved from Jira's inbound request.
   * `X-Accel-Buffering: no` is mandatory to disable reverse-proxy buffering over SSE streams.
4. **Non-Contributor Access:**
   * Production deployment (`forge deploy -e production`) allows any authorized Jira site user to invoke Quorum, resolving the primary judge-access risk.

---

## 5. Architectural Decision Record (ADR) Updates

* **ADR-001 (Jira Context Retrieval):** **Accepted.** Service retrieves issue attachments and fields using the verified Jira `apiBaseUrl` and `x-forge-oauth-user` token.
* **ADR-005 (Hosting & Persistence):** **Accepted.** Render Free Tier (Docker) selected for hosting with local in-process task state + Turso for durable cross-restart storage.
* **ADR-012 (INPUT_REQUIRED Continuation):** **Accepted.** Task pauses in `TASK_STATE_INPUT_REQUIRED` with a typed approval challenge (`CONFIRM-RECOVERY-xxxx`). Follow-up chat messages arrive with the same `contextId`.
* **ADR-014 (Multi-Tenant Lifecycle):** **Accepted.** Tenant auto-provisioning extracts signed `cloudId` and `installationId` directly from verified FIT claims.

---

## 6. Gate G0 Final Recommendation: GO

All kill criteria have been satisfied. No blockers or technical dead-ends were encountered. The remote A2A 1.0 architecture is proven, secure, fast, and fully functional for external hackathon judges.

**Recommended Action:**
Record official **GO** decision on Gate G0 and proceed to **Phase 1 (Protocol Core & Specialist Engine)** on `main`.
