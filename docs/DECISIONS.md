# Architecture decision records (ADR log)

Format: ID, status, date, decision, reason and consequences. Do not delete an ADR; supersede it with a newer entry. An accepted ADR is the design source of truth until implementation evidence requires a change.

## ADR-001 — Jira context retrieval

**Status:** Proposed pending G0 (19 Nov 2026).  
**Decision:** Retrieve issue attachments and additional Jira fields from the remote Go service using the invoking user's `x-forge-oauth-user` token and the verified Jira `apiBaseUrl` in the FIT.  
**Reason:** The initial A2A payload is incomplete, and Jira permissions must remain those of the invoking user.  
**Consequences:** Require `read:app-user-token` and relevant Jira read scopes. Missing access is a typed finding; no system-token fallback. Confirm in S2.

## ADR-002 — No LLM in the evidence path

**Status:** Accepted.  
**Decision:** Specialists, parsing, correlation, evidence confidence and remediation gating are deterministic.  
**Reason:** Zero spend, reproducibility, testability, auditable findings and no hallucinated evidence.  
**Consequences:** Do not market Quorum as an LLM-powered diagnosis engine. A future optional explanation layer would need a separate ADR and could not create or alter evidence.

## ADR-003 — Specialists are in-process roles

**Status:** Accepted.  
**Decision:** Run Telemetry, Logs and Runbook Assessor in one Go service behind separate interfaces with distinct inputs, algorithms, deadlines and panic boundaries.  
**Reason:** A single free host and solo schedule do not justify separate worker services.  
**Consequences:** Describe them as three independent analytical specialists within a deterministic orchestration engine, not three separately deployed agents. The Runbook Assessor does not vote on diagnosis.

## ADR-004 — UI approach

**Status:** Accepted (5 Dec 2026, resolves P4-02b).  
**Decision:** Use Forge **UI Kit (`render: native` with `@forge/react` and `@forge/bridge` `invokeRemote`)** for both `jira:issuePanel` and `jira:adminPage`. Do not use Custom UI iframes in v1.  
**Reason:** Live Jira testing showed Custom UI iframes depend on dynamic `*.cdn.prod.atlassian-dev.net` hostnames that failed DNS resolution (`ERR_NAME_NOT_RESOLVED` -> 20s iframe bridge handshake timeout). Native UI Kit renders directly inside Jira's DOM with zero external CDN iframe dependency while supporting tabs, tables, lozenges, section messages, source links, and live remote polling.  
**Consequences:** The panel remains strictly read-only for evidence, state, recovery gates, and audit in v1; approval takes place in the same Rovo Chat context. Removed `permissions.content.styles` (`unsafe-inline`) from `forge-app/manifest.yml`.

## ADR-005 — Hosting and persistence

**Status:** Accepted (21 Nov 2026, resolves P0-07 / S5 and P1-03).  
**Decision:** Deploy the Go backend as a container on Render free web service; use embedded SQLite (`modernc.org/sqlite`) for durable persistence alongside an in-memory test store (`store.MemoryStore`).  
**Reason:** Render provides zero-spend ($0.00), no-card HTTPS with unbuffered SSE streaming. `modernc.org/sqlite` is 100% pure Go (zero CGO requirements), enabling seamless static binary compilation for Alpine containers with full ACID transaction guarantees and restart recovery for tasks, event streams, and audit logs.  
**Consequences:** Multi-stage Dockerfile uses `golang:alpine` builder and `alpine:3.21` runtime. State persists to SQLite file if configured via `DATABASE_PATH` or runs in-memory for testing. Uptime monitoring via `/healthz` prevents free-tier sleep during evaluation.

## ADR-006 — Remediation is simulated only

**Status:** Accepted.  
**Decision:** The executor changes only sample environment state and writes a simulated audit record / permitted Jira result. It never calls production infrastructure.  
**Reason:** Safety, honesty and zero credentials for infrastructure access.  
**Consequences:** Every user-visible place says "simulated". No shell, deploy, rollback or infrastructure client exists in v1.

## ADR-007 — Diagnostic quorum and proposal threshold

**Status:** Accepted (revised 19 Nov 2026).  
**Decision:** Only Telemetry and Logs vote on cause. `supported` requires both to support the same hypothesis with no unresolved contradiction. `plausible` covers partial support, diagnostic failure or unresolved conflict. `unknown` means neither supports. A proposal requires `supported`, not merely `plausible`.  
**Reason:** A recovery procedure must not make a weak diagnosis actionable.  
**Consequences:** Any diagnostic failure/conflict blocks proposals. The Runbook Assessor is recovery-only.

## ADR-008 — Category and bonus target

**Status:** Accepted.  
**Decision:** Target Apps for Software Teams; target Best Agents through `rovo:agentConnector`.  
**Reason:** Incident investigation is a software-team workflow and the connector is the core integration.  
**Consequences:** MCP and Teamwork Graph remain stretch only; re-check official rules before submission.

## ADR-009 — Repository visibility and license

**Status:** Open; human decision before public release.  
**Decision:** Not yet chosen.  
**Reason:** Public source may improve credibility, but dependencies and rights must be reviewed.  
**Consequences:** Do not publish or add a license until the human accepts the choice and secrets are removed.

## ADR-010 — FIT and user identity resolution

**Status:** Accepted design; verify in S2.  
**Decision:** Verify FIT using JWKS with expected issuer, audience and trusted app ID. Derive installation and cloud context from verified claims. Resolve the user from `x-forge-oauth-user` by calling Jira `GET /rest/api/3/myself`. Cross-check the initial A2A `data.userAccountId` when present; for text-only chat follow-ups, match the authenticated account to the stored context owner.  
**Reason:** The FIT `principal` claim is documented for UI modules only; chat follow-ups have only a text part.  
**Consequences:** Add `read:jira-user`; no identity is inferred from text or browser data. A missing token / failed `/myself` check blocks user-scoped operations.

## ADR-011 — Minimal token scopes; no system token

**Status:** Accepted design; verify required endpoint scopes before deployment.  
**Decision:** Use `appUserToken` only. Do not enable `appSystemToken` or include `read:app-system-token` in v1. Expected scopes: `read:app-user-token`, `read:jira-work`, `read:jira-user`; add `write:jira-work` only if the app creates Jira sample issues/uploads or posts comments.  
**Reason:** No user-data read should exceed the invoking user's permissions.  
**Consequences:** Any permission failure is visible and typed. Re-run `forge lint` and consent / install tests after scope changes.

## ADR-012 — Human approval through Rovo Chat

**Status:** Proposed pending S4 behavior test.  
**Decision:** The user approves / rejects in the same Rovo Chat context using a strict typed command and a one-time challenge. The issue panel is read-only in v1.  
**Reason:** The follow-up message is part of the agent's authenticated context; a panel action would require an additional secure invocation and UX path.  
**Consequences:** Bind challenge to installation, cloud, authenticated user, context, task, proposal hash and expiry; consume once; reject natural-language approvals. Determine whether the existing interrupted task resumes or a new task is created within the context in S4. Preserve one active task per context.

## ADR-013 — Blocking and advisory prerequisites

**Status:** Accepted.  
**Decision:** A blocking prerequisite must be satisfied with evidence; unknown/unsatisfied blocks the proposal and cannot be acknowledged away. An unknown advisory prerequisite may be explicitly acknowledged by the context owner before approval; acknowledgement does not change its status.  
**Reason:** A user acknowledgement must not bypass an essential recovery precondition.  
**Consequences:** The policy, not `checks.json`, defines prerequisite classification. Test both classes independently.

## ADR-014 — Tenant / context ownership and installation lifecycle

**Status:** Proposed pending S8.  
**Decision:** Persist installations keyed by verified installation ID and contexts/tasks keyed by installation, cloud, user and context. Verify ownership on every operation. Store installation webhook data only after FIT validation. Define cleanup / reinstall behavior after observing lifecycle events.  
**Reason:** User contexts are private; a re-install may change installation ID.  
**Consequences:** No cross-user / cross-tenant task reads. Do not assume uninstallation delivery until tested; implement the documented Forge lifecycle trigger only.
