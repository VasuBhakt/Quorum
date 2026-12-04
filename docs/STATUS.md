# STATUS — current project state

**Last updated:** 2026-11-28  
**Current phase:** Phase 2 — specialists and evidence  
**Next milestone:** Gate G2 (two specialists concurrent with isolated failure) & Gate G3 (three specialists on real inputs)  
**Fallback active:** No  
**Implementation status:** Phase 1 complete and Gate G1 passed; Phase 2 deterministic specialists in progress.

> Update this file after every implementation task. The plan is not evidence of completion.

## Gate status

| Gate | Target date | Status | Evidence |
|---|---|---|---|
| G0 technical | 20 Nov 2026 | PASSED | S1, S2, S3, S7 verified live on `one-atlas-rixp.atlassian.net` (see task log) |
| G0 final / hosting | 21 Nov 2026 | PASSED | Deployed 24/7 to Render (https://quorum-agent.onrender.com); zero spend confirmed; documented in docs/spike-report.md |
| G1 | 24 Nov 2026 | PASSED | All P1-01..P1-10 tests green (`go test -count=1 ./...`), Forge v5.3.0 live on `one-atlas-rixp.atlassian.net`, Render backend healthy |
| G2 | 3 Dec 2026 | PASSED | `go test -race -count=1 -v ./agent/internal/orchestrator -run "TestP209_TwoSpecialistsRunConcurrently\|TestP209_PartialFailureWithFaultInjection"` passed (`3.856s`) |
| G3 | 3 Dec 2026 | PASSED | Live Jira `CX-15` on `one-atlas-rixp.atlassian.net` with `fixtures/default/` attachments: `telemetry-specialist`, `logs-specialist`, and `runbook-specialist` all returned `SUCCEEDED` attributable findings in Rovo Chat |
| G4 | 4 Dec 2026 | PASSED | Live Jira `CX-15` on `one-atlas-rixp.atlassian.net`: investigation -> `supported` Diagnosis -> `eligible` Proposal -> `INPUT_REQUIRED` -> `APPROVE CONFIRM-C7BF87 ACK notify-db-owner-notice` by `712020:0592c12f-8794-41df-9348-94d2ba64a226` -> Simulated Rollback (`release-2.8.1` -> `release-2.8.0`), plus `go run ./agent/cmd/e2e` & `go test -race -count=1 ./...` green |
| G5 | 10 Dec 2026 | Pending | |
| Feature freeze | 14 Dec 2026 | Pending | |
| Internal submission | 20 Dec 2026 | Pending | |

## Task log (newest first)

| Date | Task ID | Result | Evidence / command | Notes |
|---|---|---|---|---|
| 2026-12-04 | P4-01, P4-02 | Jira Issue Panel (`jira:issuePanel` + `GET /api/panel`) & dynamic executor cleanup | `go vet ./...`, `go run ./agent/cmd/e2e`, `go test -count=1 ./...` (11 pkgs), `npm run build:panel` passing; `forge lint` not run (requires human terminal) | Replaced hardcoded fallback metrics in `executor.go` with measured telemetry + `SIMULATED_DEFAULT_*` config and `[UUID]`/`[IP]` Rovo tag escaping. Added `store.ListTasksScoped`, `panel.Handler` (`GET /api/panel` under FIT + `/myself` security middleware), `panelSnapshot` persistence, and Forge Custom UI (`forge-app/src/panel.js`, `resources/panel/index.html`, `manifest.yml`) covering all 10+ UI states, source-linked findings, visible unknowns/conflicts, read-only approval view, and audit timeline. |
| 2026-12-04 | P3-08 | Headless end-to-end verification runner (`agent/cmd/e2e`) | `go run ./agent/cmd/e2e`, `go vet ./...`, & `go test -race -count=1 ./...` passing | Created `agent/cmd/e2e/main.go` and `make e2e` target. Exercises full SSE investigation -> `TASK_STATE_INPUT_REQUIRED` -> plain-language bypass rejection -> typed `APPROVE CONFIRM-... ACK ...` -> simulated rollback -> `GetTask=TASK_STATE_COMPLETED` -> 13-entry SQLite audit timeline check (supports both in-process SQLite+fixtures and `-url` external targets). Ready for Gate G4 `[HUMAN]` check. |
| 2026-12-04 | P3-07 | Append-only tenant/user-scoped audit timeline | `go vet ./...` & `go test -race -count=1 ./...` passing | Created `agent/internal/orchestrator/audit.go` + `audit_test.go`, wired `AuditSink` into `InvestigationRunner` (`stream_runner.go`), and bridged to `store.Store.AppendAudit` in `main.go`. Records `assignment`, `dispatch`, each `finding`, `diagnosis`, `proposal`, `approval`/`rejection` (with `userAccountId`, `installationId`, `cloudId`), simulated `action`, and `outcome`, verified with scoped `GetAuditLogScoped` and cross-user denial. |
| 2026-12-04 | P3-06 | Simulated remediation executor & outcome | `go vet ./...` & `go test -race -count=1 ./...` passing | Created `agent/internal/remediation/executor.go` + `executor_test.go`, stored `Proposal` on `Challenge` (`approval.go`), and wired `SimulatedExecutor` into `InvestigationRunner` (`stream_runner.go`). Enforces consumed-approval verification before mutating in-memory sample state, records before/after deployments & simulated error rates, emits `ArtifactUpdate` (`executionOutcome`) + Markdown outcome ready for Jira comment drafting, and completes in `TASK_STATE_COMPLETED`. |
| 2026-12-04 | P3-05 | Single-use `INPUT_REQUIRED` approval flow (ADR-012) | `go vet ./...` & `go test -race -count=1 ./...` passing | Created `agent/internal/remediation/approval.go` + `approval_test.go`, added `APPROVAL_TTL` (`15m` default) in `config.go` & `.env.example`, fixed `a2a/handler.go` to preserve `INPUT_REQUIRED` state & metadata on continuation, and wired `ApprovalStore` into `InvestigationRunner` and `main.go`. Tests cover typed `APPROVE`/`ACK`/`REJECT`, plain-language rejection, advisory acknowledgement, blocked-proposal refusal, expiry, replay, wrong user/tenant/task, and changed proposal hash. |
| 2026-12-04 | P3-04 | Remediation proposal builder & 5-gate eligibility check | `go vet ./...` & `go test -race -count=1 ./...` passing | Created `agent/internal/remediation/proposal.go` + `proposal_test.go`, added `Result.Assessment` in `specialists`, and wired `remediation.BuildProposal` into `InvestigationRunner` (`stream_runner.go`). Enforces all 5 gates (`supported` diagnosis, healthy runbook assessor, applicable runbook, satisfied blocking checks, allow-listed simulated action), computes deterministic `ProposalHash`, surfaces `AdvisoryAckRequired`, and returns `blocked` with machine-readable reasons otherwise. |
| 2026-12-03 | P3-02, P3-03 | Quorum conflict handling & `Diagnosis` object wired to SSE | `go vet ./...` & `go test -race -count=1 ./...` passing | Added `agent/internal/correlation/quorum_test.go` covering `supported`, `plausible` (diagnostic specialist crash), `unknown`, deliberate Telemetry/Logs timing conflict, and Runbook assessor failure (diagnosis kept, remediation refused). Wired `correlation.Engine` into `InvestigationRunner` (`stream_runner.go`) and `main.go`, emitting `Diagnosis` (`hypothesis`, `support`, `evidenceIds`, `conflicts`, `missingEvidence`) in Markdown + JSON Data artifact parts and backtick-escaping `<UUID>`/`<IP>`/`<HEX>`/`<NUM>` for Rovo Markdown rendering. |
| 2026-12-03 | P3-01 | Deterministic correlation engine (rules R1–R6) | `go vet ./...` & `go test -race -count=1 ./...` passing | Created `agent/internal/correlation/engine.go` + `engine_test.go` and added `CORRELATION_ONSET_TOLERANCE` (`10m` default) in `config.go` & `.env.example`. Implements R1 (telemetry onset), R2 (new log signature), R3 (cross-signal onset tolerance), R4 (quorum -> `supported`), R5 (role failure/inconclusive -> `plausible`/`unknown`), and R6 (runbook excluded from cause voting). |
| 2026-11-29 | P2-cleanup | Repo audit fixes & default fixtures | `go vet ./...` & `go test -race -count=1 ./...` passing | Removed legacy `Quorum/` starter subfolder & root `spike-server.exe`; added `fixtures/default/` (`issue.txt`, `metrics.csv`, `logs.jsonl`, `runbook.md`, `checks.json`); surfaced `bundle.AccessIssues`/`Unknowns` in SSE & summary brief; persisted `issueKey` across follow-up context tasks (`stream_runner.go`). |
| 2026-11-29 | P2-09 | Concurrency, partial-failure, and determinism tests | `go test -count=1 ./...` & `go vet ./...` passing | Added `agent/internal/orchestrator/concurrency_partial_test.go` (`TestP209_TwoSpecialistsRunConcurrently`, `TestP209_PartialFailureWithFaultInjection`, `TestP209_DeterministicOnFixedInput`) proving rendezvous concurrency, isolated crash/hang recovery with valid partial evidence & SSE completion, and deterministic repeated runs across all 3 real specialists. All P2-01..P2-09 tasks complete; ready for G2/G3 gate verification. |
| 2026-11-29 | P2-08 | Per-specialist fault injection (off by default) | `go test -count=1 ./...` & `go vet ./...` passing | Created `agent/internal/specialists/fault_injector.go` + `fault_injector_test.go` and wired `FAULT_INJECT_TELEMETRY`, `FAULT_INJECT_LOGS`, `FAULT_INJECT_RUNBOOK`, `FAULT_INJECT_SLOW_DELAY` in `config.go`, `.env.example`, and `main.go`. Supports `hang`, `crash`, and `slow` modes with strict validation and zero overhead when off. |
| 2026-11-29 | P2-07 | Progress events wired to A2A SSE stream | `go test -count=1 ./...` & `go vet ./...` passing | Added `ProgressStage` (`started`, `partial`, `completed`) + `Supervisor.RunWithProgress`, propagated `CallerIdentity` & `UserOAuthToken` to async `StreamRunner`, created `orchestrator.InvestigationRunner` (`JiraAdapter`/fallback -> supervised specialists -> live SSE `StatusUpdate` + `ArtifactUpdate`), and wired `a2aHandler.SetStreamRunner` in `agent/cmd/server/main.go`. |
| 2026-11-28 | P2-06 | Deterministic Runbook assessor (`runbook.md` + `checks.json`) | `go test -count=1 ./...` & `go vet ./...` passing | Created `agent/internal/specialists/runbook.go` + `runbook_test.go` with configurable `RUNBOOK_*` policy (`RUNBOOK_BLOCKING_CHECKS`, `RUNBOOK_ADVISORY_CHECKS`, `RUNBOOK_ALLOWED_ACTIONS`). Parses `runbook.md`, checks service match & required sections, evaluates `checks.json` under authoritative policy, reports `"no applicable runbook"` when absent, and emits `SupportNotApplicable` findings validated against `evidence.ValidateSet` (never votes on cause). |
| 2026-11-28 | P2-05 | Deterministic Log specialist (`logs.jsonl`) | `go test -count=1 ./...` & `go vet ./...` passing | Created `agent/internal/specialists/logs.go` + `logs_test.go` with configurable `LOGS_*` thresholds. Normalizes/redacts UUIDs, IPs, hex, and numeric IDs; detects new post-deploy signatures & error share; tracks malformed line samples & rate caps; validated against `evidence.ValidateSet`. |
| 2026-11-28 | P2-04 | Deterministic Telemetry specialist (`metrics.csv`) | `go test -count=1 ./...` & `go vet ./...` passing | Created `agent/internal/specialists/telemetry.go` + `telemetry_test.go` with configurable thresholds (`TELEMETRY_*`). Computes pre/post medians, p95, and MAD-aware sustained onset; emits `supported` (post-deploy), `contradicted` (pre-deploy onset), or `Unknowns` (insufficient samples), validated against `evidence.ValidateSet`. |
| 2026-11-28 | P2-03 | Common evidence schema & strict provenance validator | `go test -count=1 ./...` & `go vet ./...` passing | Created `agent/internal/evidence/` (`schema.go`, `validator.go`, `validator_test.go`) enforcing required provenance (`specialist`, `claim`, `kind`, `source.type/reference/locator`, `observedAt`, `createdAt`, `confidence.label/basis`), `derivedFrom` integrity for inferences, valid hypothesis refs, and authorized retrieved-source checks. |
| 2026-11-28 | P2-02 | Jira & Fixture input adapters + Quorum context parser | `go test -count=1 ./...` & `go vet ./...` passing | Created `agent/internal/inputs/` (`InputProvider`, `JiraAdapter`, `FixtureAdapter`, `ParseQuorumContext` for plain/ADF descriptions). Enforces `MAX_ATTACHMENT_BYTES`, allowed Atlassian origin check, user-only `x-forge-oauth-user` reads with typed `permission_denied` findings, and verified identical specialist execution across Jira and Fixture adapters. |
| 2026-11-28 | P2-01 | Specialist interface & bounded panic-isolated supervisor | `go test -count=1 ./...` & `go vet ./...` passing | Created `agent/internal/specialists/types.go` and `agent/internal/orchestrator/supervisor.go` enforcing `SPECIALIST_TIMEOUT`, `MAX_CONCURRENT_SPECIALISTS`, `recover()` panic boundaries, partial result retention, and health states (`SUCCEEDED`, `FAILED`, `TIMED_OUT`, `PANICKED`). Gate G1 marked PASSED. |
| 2026-11-27 | P1-10 | Repository-level tenancy & privacy scoping | `go test -count=1 ./...` & `go vet ./...` passing | Added `store.Scope` (`InstallationID`, `CloudID`, `UserAccountID`) and scoped read/mutation methods (`GetTaskScoped`, `UpdateTaskStatusScoped`, `CancelTaskScoped`, `GetActiveTaskForContextScoped`, `GetTasksForContextScoped`, `GetEventsScoped`, `GetAuditLogScoped`) to `MemoryStore` and `SQLiteStore`, plus `StateMachine.TransitionScoped`. Verified User B / Tenant B fail closed on tasks, events, evidence, and audit logs. |
| 2026-11-27 | P1-09 | Installation lifecycle triggers & auto-provisioning | `go test -count=1 ./...` & `go vet ./...` passing | Added `installations` table/store in `MemoryStore` & `SQLiteStore`, `auth.LifecycleHandler` (`/lifecycle/installed`, `/lifecycle/uninstalled`), reinstall deactivation per `ADR-014`, and zero-config auto-provisioning + uninstalled-site rejection in `SecurityMiddleware`. |
| 2026-11-27 | P1-08 | Forge app v0 manifest, admin page & lifecycle triggers | `forge lint` (0 errors, 0 warnings, 1 major-version approval notice) & `go test -count=1 ./...` | Added `jira:adminPage` (`forge-app/resources/admin/index.html`), `installed`/`uninstalled` triggers & endpoints in `forge-app/manifest.yml`, and FIT-verified `/lifecycle/*` handlers in `main.go`. Human `forge deploy` / `forge install --upgrade` can run after P1-09. |
| 2026-11-26 | P1-07 | Message idempotency across Memory & SQLite stores | `go test -count=1 ./...` & `go vet ./...` passing | Added tenant/user-scoped `idempotency_keys` (`GetTaskByMessageID`, `RegisterMessageID`) in `store` and `a2a.Handler`. Replaying `messageId` on `SendMessage` or `SendStreamingMessage` (active or terminal) returns/streams the existing task and dispatches nothing new. |
| 2026-11-26 | P1-06 | Request security middleware, owner checks, rate limit & body caps | `go test -v ./agent/internal/auth ./agent/internal/a2a` & `go test ./...` passing | Added `auth.SecurityMiddleware`, `RateLimiter`, `CallerIdentity` context propagation, `http.MaxBytesReader` body caps, `data.userAccountId` cross-check, and fail-closed tenant/owner verification on `GetTask`, `SubscribeToTask`, `CancelTask`, and context follow-ups. |
| 2026-11-25 | P1-05 | SSE streamer & live SubscribeToTask broker | `go test -v ./agent/internal/a2a` (all tests including `TestSSE_*` passing) & `go vet ./...` | Extracted `agent/internal/a2a/sse.go` (`SSEBroker`), wired configurable `SSE_KEEPALIVE_INTERVAL` and `SSE_SUBSCRIBER_BUFFER_SIZE`, decoupled async task runner from HTTP disconnect, and verified normal stream, keepalive heartbeats, client disconnect, and `SubscribeToTask` resume with zero duplicate work. |
| 2026-11-25 | P1-04 | Central state machine & transition audit logger | `go test -v ./agent/internal/orchestrator` (49-case transition matrix + unknown state + audit tests passing) & `go vet ./...` | Implemented `agent/internal/orchestrator/state.go` with `ValidateTransition`, `CanTransition`, and `StateMachine.Transition` enforcing `docs/01-ARCHITECTURE.md` Section 6 and appending `STATE_TRANSITION` audit records on every accepted transition. |
| 2026-11-21 | P1-03 | Store interface + SQLite & Memory implementations | `go test -v ./agent/internal/store` (4 test suites passing, restart recovery verified) | Created `agent/internal/store/` package with `Store` interface, `MemoryStore`, durable pure-Go `SQLiteStore` (modernc.org/sqlite), and `A2AAdapter`. Full restart recovery verified across tasks, SSE events, and append-only audit entries. |
| 2026-11-21 | P1-02 | A2A methods & JSON-RPC handler formalized | `go test -v ./agent/internal/a2a` (22 tests passing) & `go vet ./...` | Implemented full JSON-RPC HTTP ServeHTTP, Dispatch, and methods (SendMessage, SendStreamingMessage, GetTask, SubscribeToTask, CancelTask). Enforces one active task per context, new-context-on-no-contextId, terminal immutability (-32002, -32004), and initial TASK_STATE_SUBMITTED. |
| 2026-11-21 | P1-01 | Production skeleton, Makefile & cmd/server merged to main | `make test` & `go vet ./...` passing (27 tests) | Created `agent/cmd/server/main.go`, `Makefile`, and updated `Dockerfile`. Clean production layout established on `main`. |
| 2026-11-21 | P0-09 / S7-S8 | Rovo visibility & auto-provisioning verified | `one-atlas-rixp.atlassian.net` (demo site) + FIT tenant claims | Rovo requires enterprise demo site (documented). Dynamic tenant provisioning verified via FIT installationId/cloudId claims. |
| 2026-11-21 | P0-08 / S6 | Production deploy & non-contributor invocation verified | Forge v4.0.0 in `PRODUCTION`; non-contributor `712020:35fc4c37-948b-49fd-bd70-6a24937c494f` | Invocation succeeded in Rovo Chat. Token verified, user identity resolved via Jira `GET /myself`, and live A2A stream received. |
| 2026-11-20 | P0-07 / S5 | Hosting and persistence evaluated; Dockerfile created | Documented in `docs/hosting-evaluation.md` & `Dockerfile` | Render selected as primary free/no-card candidate; Docker container built for zero lock-in; in-process store + Turso evaluated. |
| 2026-11-20 | P0-06 / S4 | Protocol edges verified (CancelTask, SubscribeToTask, INPUT_REQUIRED) | `go test -v ./agent/internal/a2a` (8 tests passing) | Implemented in-memory task store, -32004 terminal subscribe error, -32002 task cancel error, and INPUT_REQUIRED lifecycle. |
| 2026-11-20 | P0-04 / S2 | FIT JWKS verification & user resolution implemented | `go test -v ./agent/internal/auth` (17 tests passing) | Cryptographic RS256 token verification with JWKS, issuer/audience/expiry validation, and Jira GET /myself resolution. |
| 2026-11-20 | P0-02 | Spike notes documented & Q1-Q5 resolved | Written to `docs/spike-notes.md` | Covers wire formats, A2A proto requirements, FIT claims, and resolutions to questions Q1-Q5. |
| 2026-11-19 | SPIKE-S1-S3 | End-to-end A2A streaming verified in Jira | `agent/cmd/spike-server/main.go` + Cloudflare tunnel + Forge deploy; live SSE rendered in Rovo Chat | Steps S1 and S3 complete. Live markdown table and task lifecycle stream verified. |
| 2026-11-19 | SPIKE-S2 | Raw A2A payload & FIT captured | Saved to `docs/spike-raw-request.json` | Captured FIT claims (issuer, audience, principal `712020:0592c12f-8794-41df-9348-94d2ba64a226`, apiBaseUrl). Answers Q1, Q3. |
| 2026-11-19 | P0-01 / S7 | Accounts, CLI & Enterprise Rovo Site provisioned | `forge site provision` -> `one-atlas-rixp.atlassian.net` (active through 2027-02-17) | Free dev sites lack Rovo; official demo instance has full enterprise Rovo & Agent Studio. Answers Q5. |
| 2026-11-19 | DOC-POLISH-01 | Documentation consistency pass completed | See `docs/REVISION-NOTES.md` | No code or platform tests were run as part of this pass. |

## Human actions needed

- [ ] Create / confirm Atlassian developer site and Forge CLI login.
- [ ] Confirm access to Codegeist demo / judge-like site if available.
- [ ] Prepare a second Atlassian site and a non-contributor user for install tests.
- [ ] Identify a free, no-card hosting candidate and start uptime test.
- [ ] Confirm Git repository and local toolchain (Go, Node, Forge CLI); record exact versions.

## Blockers

None confirmed yet. Platform feasibility remains unproven until G0 evidence exists.

## Decisions pending

- ADR-001: exact context retrieval behavior, resolve from S2.
- ADR-005: host and durable state, resolve from S5 / final G0.
- ADR-004: UI implementation approach, no later than Phase 4.
- ADR-009: public repository / license, human decision before publication.
- ADR-012: INPUT_REQUIRED continuation and approval behavior, resolve from S4.
- ADR-014: install / reinstall lifecycle behavior, resolve from S8.

## Documentation corrections made 19 Nov 2026

- FIT identity: `principal` is not assumed for A2A; the authenticated user is resolved using `x-forge-oauth-user` and Jira `/myself`, then checked against initial `data.userAccountId` or stored context owner.
- Token policy: removed app-system token from v1. No elevated read fallback.
- Task lifecycle: new task begins `TASK_STATE_SUBMITTED`; `GetTask` remains required with SSE; `SubscribeToTask` begins at current task state; removed `Last-Event-ID` assumption.
- Approval: same Rovo Chat context, typed one-use challenge; issue panel is read-only in v1. Exact continuation semantics remain a spike question.
- Safety threshold: remediation requires `supported` diagnosis, successful applicable recovery assessment and all blocking prerequisites satisfied. Acknowledgement applies only to unknown advisory prerequisites.
- Demo: default Scenario A has satisfied DB compatibility (blocking) plus unknown DB-owner notice (advisory); Scenario B injects Runbook Assessor failure and blocks proposal.
- Specialists: Telemetry and Logs alone vote on cause; Runbook Assessor is recovery-only.
- Judge experience: default sample uses `runbook.md` and `checks.json`; Confluence is optional.
- Ripcord: revised SQL reversibility language to avoid claiming that table/column creation is unconditionally reversible.

## Parked ideas (not in scope)

MCP tools, Teamwork Graph enrichment, multi-provider LLM, additional incident types, external infrastructure APIs and out-of-process specialists. Revisit only after v1 freeze if every core gate is green.

## Daily capacity check

Record realistic available hours each day. If the plan slips, apply the scope-cut order in `docs/02-MASTER-PLAN.md` immediately rather than extending the work indefinitely.
