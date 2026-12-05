# 02. Master Plan

Revised 19 Nov 2026. Internal submission target: Sun 20 Dec. Official deadline: Tue 22 Dec 2026, 12:00 PM Pacific (Wed 23 Dec, 1:30 AM IST). Final G0 go/no-go: Sun 22 Nov after hosting / judge-site checks.

How to use: work top to bottom. A task is done only when its "Done when" is met and evidence is logged in `docs/STATUS.md`. Tick the box in this file. Gates are hard stops.

Estimates assume most days are available. If the schedule slips, cut scope in the order in section "Scope-cut order" at the bottom. Never cut the "Never cut" list.

## Gates

| Gate | Date | Required proof | If it fails |
|---|---|---|---|
| **G0 technical** | Fri 20 Nov | Official sample, FIT + user-token identity, minimal Go A2A + GetTask / streaming, protocol edge spike and production non-contributor test are viable (`docs/03`) | Stop product build; fix within the gate window or prepare NO-GO. |
| **G0 final** | Sun 22 Nov | Host + durable state has passed 24-hour test, judge-like Rovo path and install webhook are verified, zero spend confirmed | If no viable path remains, switch to `docs/08`. Human makes the final decision. |
| **G1** | Tue 24 Nov | Full A2A task lifecycle, SSE, durable state, reconnect without rework | Use polling for status (still protocol-compliant) and keep task state durable |
| **G2** | Fri 27 Nov | At least two specialists run concurrently with isolated failure | Simplify the worker abstraction; keep evidence separation |
| **G3** | Mon 30 Nov | Three specialists return structured, attributable findings from real inputs | Two-specialist MVP acceptable if genuinely independent |
| **G4** | Mon 7 Dec | Investigation to evidence to human approval to Jira update works end to end | Drop real Jira write-back beyond a comment; keep recommendation plus simulated action |
| **G5** | Thu 10 Dec | Full demo passes 10 consecutive runs; clean-install rehearsal passes | Stop adding anything; fix reliability only |
| **Freeze** | Mon 14 Dec | Feature freeze. Bug fixes, copy, polish only | n/a |
| **Submit** | Sun 20 Dec | Submission complete and confirmed | Contingency 21-22 Dec |

---

## Phase 0: Platform spike (Wed 18 to Fri 20 Nov, tail items to Sun 22 Nov) on branch `spike/agent-connector`
Goal: prove the risky platform pieces before building anything else. Do not build UI, specialists or anything LLM-related.

- [x] **P0-01 Tooling and accounts** `[HUMAN]`
  Do: Atlassian developer site, Forge CLI installed and logged in, access to the Codegeist demo site (check the Codegeist resources/rules page), a second Atlassian site and a second user for non-contributor tests, free hosting account(s), GitHub repo, Go and Node installed.
  Done when: `forge` CLI works, Go builds a hello world, repo exists, versions recorded in STATUS.
- [x] **P0-02 Read the docs and write spike notes**
  Do: fetch every URL in `docs/REFERENCES.md`; fill the `[OPEN]` rows; write `docs/spike-notes.md` covering manifest keys, request and response shapes, A2A method names, task states, SSE format, timeouts, auth and verification, what context Jira sends, and the contributor limitation.
  Done when: unknowns Q1 to Q5 in `docs/09` each have a documented answer or a precise test to answer them.
- [x] **P0-03 Run the official sample unchanged** (spike runbook S1)
  Done when: Jira shows the sample agent's reply on an assigned work item.
- [x] **P0-04 FIT verification and user-token identity** (S2)
  Done when: FIT verified with JWKS, expected issuer/audience and trusted app ID; initial `data.userAccountId` matches Jira `/myself.accountId`; text-only chat follow-up resolves to the same context owner; issue and attachment are fetched with `x-forge-oauth-user`; limited-permission user is denied and handled. Save redacted shapes in `docs/spike-report.md`.
- [x] **P0-05 Minimal Go A2A endpoint with streaming** (S3)
  Done when: your own Go service replaces the sample and Jira shows a streamed working to artifact to completed sequence.
- [x] **P0-06 Protocol edges** (S4)
  Done when: long task (90 s), SubscribeToTask after a forced disconnect, CancelTask, terminal-state subscribe (-32004), INPUT_REQUIRED stream behavior and chat reply, and retry-as-new-task are each observed and recorded.
- [x] **P0-07 Hosting and persistence options** (S5)
  Done when: free hosts, Forge storage over REST, Forge container services (Preview) and a free managed DB are evaluated against the S5 criteria; an external uptime check has run 24 hours; zero spend confirmed.
- [x] **P0-08 Production deploy, install link, non-contributor test** (S6)
  Done when: app deployed to the production environment, installed via link on a second site, and a user who is not an app contributor can assign the agent and get a reply. This is the most likely surprise.
- [x] **P0-09 Rovo visibility and install trigger** (S7, S8)
  Done when: you know the assign and chat behavior on a free dev site, a Forge demo dev site and the Codegeist demo site, and the installed webhook is received, verified and stored with auto-provisioning working.
- [x] **P0-10 Gate G0 decision** `[HUMAN]` (S9)
  Done when: `docs/spike-report.md` has all evidence and the human records GO / NO-GO. On GO: update ADR-001, ADR-005, ADR-010, ADR-011, ADR-012 and ADR-014 as appropriate; merge spike to `main`. On NO-GO: follow `docs/03` and start `docs/08`.

---

## Phase 1: Protocol core (Sat 21 to Tue 24 Nov), gate G1
- [x] **P1-01 Repo skeleton merged to main**
  Do: create the layout from `docs/01` section 13, Makefile (`make test`, `make lint`, `make run`), `go vet`, `.env.example`.
  Done when: `make test` runs green on an empty suite.
- [x] **P1-02 A2A methods and JSON-RPC handler** (`agent/internal/a2a`)
  Do: implement exactly SendMessage, SendStreamingMessage, GetTask, SubscribeToTask, CancelTask with shapes copied from the remote-agents docs; TASK_STATE_* values; structured error details (TaskNotFound -32001, TaskNotCancelable -32002, UnsupportedOperation -32004); enforce one active task per context and new-context-on-no-contextId.
  Done when: protocol tests pass for valid requests, malformed JSON, unknown method, invalid params, terminal-state subscribe, and context rules.
- [x] **P1-03 Store interface plus SQLite and memory implementations**
  Done when: tasks, events and audit entries persist and reload; tests cover restart recovery.
- [x] **P1-04 State machine**
  Do: central transition validator per `docs/01` section 4; each transition appends an audit event.
  Done when: table-driven tests cover every allowed and every forbidden transition.
- [x] **P1-05 SSE streamer and SubscribeToTask**
  Do: per-task event log; first event is the task; statusUpdate and artifactUpdate events; keepalive; close on terminal state; SubscribeToTask returns the current task then later updates (UnsupportedOperation if terminal).
  Done when: tests cover normal stream, client disconnect, SubscribeToTask resume with no duplicate work.
- [x] **P1-06 FIT verification and request security**
  Do: verify FIT on every request using JWKS, expected issuer/audience and trusted app ID; derive installation / cloud context from verified claims; resolve caller using `x-forge-oauth-user` + Jira `/myself`; enforce owner checks; rate limit and cap bodies / attachments.
  Done when: missing, tampered, expired, wrong-issuer, wrong-audience and wrong-app tokens are rejected; identity mismatch and cross-user access tests fail closed.
- [x] **P1-07 Idempotency**
  Done when: replaying the same message id returns the existing task and dispatches nothing new.
- [x] **P1-08 Forge app v0**
  Do: manifest following the docs example (rovo:agentConnector with agent2Agent 1.0 and streaming, endpoints, remote with appUserToken, installed trigger, scopes, admin page); connection test.
  Done when: assigning an incident issue starts a real task and shows streamed status from the Go service, installed from the link on a second site by a non-contributor.
- [x] **P1-09 Installation trigger and auto-provisioning**
  Do: JWKS-verify the installed webhook; store cloudId and installationId; auto-provision so judges need no mapping step; handle uninstall and reinstall.
  Done when: installing on a fresh site and invoking the agent immediately works.
- [x] **P1-10 Tenancy and privacy scoping**
  Do: scope every stored record and read by installationId, cloudId, authenticated user, context and task. Verify ownership for GetTask, SubscribeToTask, CancelTask and approval.
  Done when: tests prove user B / tenant B cannot read or mutate user A's task, evidence, approval or audit record.
- [x] **G1 check** `[HUMAN]`: all P1 tasks done, STATUS updated.

## Phase 2: Specialists and evidence (Wed 25 to Mon 30 Nov), gates G2 (27 Nov), G3 (30 Nov)
Spec: `docs/04-SPECIALISTS-AND-EVIDENCE.md`.
- [x] **P2-01 Specialist interface and supervisor**
  Done when: supervisor enforces per-specialist timeout, panic recovery, bounded concurrency, partial results, health state; tests simulate each failure.
- [x] **P2-02 Input adapters**
  Do: Jira adapter (payload fields, then REST with the invoking user's token for attachments, comments and links); optional Confluence adapter; fixture adapters implementing the same interfaces for tests and the default demo. A permission failure becomes a typed "permission denied" finding, never a fallback to the system token.
  Done when: the same specialist code runs against real and fixture adapters.
- [x] **P2-03 Evidence schema and validator**
  Done when: findings without source, locator, timestamp or specialist identity are rejected in tests.
- [x] **P2-04 Telemetry specialist** (metrics CSV)
  Done when: detects onset and magnitude of change around the deployment time on the fixture and on a second, different CSV supplied by the human.
- [x] **P2-05 Log specialist** (logs JSONL)
  Done when: clusters errors into signatures, identifies new post-deploy signatures and their share, handles malformed lines with a typed input error.
- [x] **P2-06 Runbook assessor** (attached `runbook.md` by default; Confluence page optional)
  Done when: extracts procedure steps, preconditions, verification and limitations; reports "no applicable runbook" when absent; never contributes to the cause hypothesis.
- [x] **P2-07 Progress events to SSE**
  Done when: each specialist's start, partial result and completion appear in the stream.
- [x] **P2-08 Fault injection**
  Done when: per-specialist hang, crash and slow modes can be toggled by config and are covered by tests; off by default.
- [x] **P2-09 Concurrency and partial-failure tests**
  Done when: tests prove two specialists run concurrently, a failed specialist yields a partial result, and runs are deterministic on fixed input.
- [x] **G2 check (27 Nov)** two specialists concurrent with isolated failure. **G3 check (30 Nov)** three specialists on real inputs.

## Phase 3: Reasoning, approval, simulation (Tue 1 to Mon 7 Dec), gate G4
- [x] **P3-01 Correlation engine rules R1 to R6** (`docs/04`)
  Done when: every rule has positive, negative and edge-case tests.
- [x] **P3-02 Quorum rule and conflict handling**
  Done when: tests cover supported, plausible, unknown, a diagnostic-specialist failure (support drops to plausible), a deliberate telemetry/logs conflict, and runbook-assessor failure (diagnosis kept, remediation refused).
- [x] **P3-03 Diagnosis object**
  Done when: output contains hypothesis, support level, evidence ids, conflicts, missing evidence.
- [x] **P3-04 Remediation proposal builder**
  Done when: a proposal is built only for `supported` diagnosis + successful applicable assessor + all blocking preconditions satisfied + simulated allow-listed action. Unknown advisory prerequisites require acknowledgement; unknown / unsatisfied blocking prerequisites and `plausible` / `unknown` diagnosis block proposal creation.
- [x] **P3-05 Approval flow** (ADR-012)
  Do: primary path is INPUT_REQUIRED in the same agent conversation. Resolve the caller from the app-user token and `/myself`, then require context-owner match. Parse exact typed ACK / APPROVE / REJECT commands. Bind single-use challenge to installation, cloud, user, context, task, proposal hash and expiry. The issue panel remains read-only for approval in v1. Resolve task continuation semantics from S4.
  Done when: tests cover correct and incorrect command, advisory acknowledgement, blocking prerequisite bypass, expiry, replay, wrong user, wrong task and changed proposal hash.
- [x] **P3-06 Simulated executor and outcome**
  Done when: approval changes sample environment state; the task completes with the outcome and verification result in its final message (the user can draft a work item comment from it, per Jira's flow); everything is labeled simulated. App-posted comments are optional and need a write scope.
- [x] **P3-07 Audit timeline**
  Done when: append-only audit includes assignment, dispatch, each finding, diagnosis, proposal, approver identity, action, outcome. Optional hash chain is a stretch.
- [x] **P3-08 Headless end-to-end script**
  Done when: one command runs the full demo incident against a test Jira site and checks the final state.
- [x] **G4 check (7 Dec)** `[HUMAN]`

## Phase 4: Product surface and judge path (Tue 8 to Mon 14 Dec), gates G5 (10 Dec), Freeze (14 Dec)
Spec: `docs/05-JUDGE-EXPERIENCE.md`.
- [x] **P4-01 Issue panel states**
  Done when: panel renders empty, ready, running, partial, conflict, awaiting-approval, done, failed and agent-offline states with no placeholder text.
- [x] **P4-02 Evidence, diagnosis, remediation and audit views**
  Done when: each finding links to its source; unknowns and conflicts are visible, not hidden.
- [x] **P4-02b Migrate Forge UI to UI Kit (`render: native`, ADR-004)**
  Done when: `jira:issuePanel` and `jira:adminPage` render natively via `@forge/react` (`render: native`) and `invokeRemote` with zero `.atlassian-dev.net` Custom UI CDN iframe dependency, preserving all states, evidence links, unknowns, conflicts, and audit timeline.
- [x] **P4-03 Sample incident generator and reset**
  Done when: one click creates a real Jira issue with `metrics.csv`, `logs.jsonl`, `runbook.md` and `checks.json` plus matching sample state; Confluence is not required; reset is idempotent.
- [ ] **P4-04 Setup wizard and admin guide**
  Done when: a person unfamiliar with the project completes setup using only the written guide (see P4-08).
- [ ] **P4-05 Bring-your-own-incident path**
  Done when: a judge can attach their own metrics CSV and logs file (documented formats) and get a result; bad input produces a clear error.
- [ ] **P4-06 Hosting hardening**
  Done when: health endpoints, external uptime check, offline UI state, secret rotation procedure, and a plan to stay up through 3 Feb are in place.
- [ ] **P4-07 Visual and accessibility polish**
  Done when: consistent spacing and type, keyboard navigation, loading and error states, contrast checked.
- [ ] **P4-08 Clean-install rehearsal** `[HUMAN]`
  Done when: someone else (or you on a fresh site and non-contributor account) installs from the link and completes the demo using only the written instructions; every stumble becomes a doc fix.
- [ ] **P4-09 Ten-run reliability test** (G5)
  Done when: the full demo, including the failed-specialist scenario, succeeds 10 times in a row; failures investigated and fixed.
- [ ] **Freeze (14 Dec)**

## Phase 5: Submission (Tue 15 to Sun 20 Dec)
Spec: `docs/07-DEMO-AND-SUBMISSION.md`.
- [ ] **P5-01 Tag `v1.0-rc`**, bug fixes only.
- [ ] **P5-02 Record the video** `[HUMAN]` per script, plus a backup take; upload public to YouTube; verify under 5:00.
- [ ] **P5-03 Write-up, screenshots, install link, setup instructions, repo link.**
- [ ] **P5-04 Final clean-install test** from the submission text only, on a fresh site, non-contributor account; confirm hosting health.
- [ ] **P5-05 Submit by Sun 20 Dec** `[HUMAN]`; save the confirmation. 21-22 Dec are contingency only.
- [ ] **P5-06 Post-submit operations**: keep the service up and monitored through 3 Feb; do not redeploy the production environment except to fix an outage; tag `submission`.

---

## Scope-cut order (if behind, cut in this order)
1. Out-of-process specialists (keep in-process isolated ones).
2. Custom visual extras (graphs) become simple lists.
3. Hash-chained audit becomes plain append-only.
4. Bring-your-own-incident supports one format only.
5. Remove the third specialist's worker abstraction if necessary, but keep the lightweight deterministic Runbook Assessor as a recovery gate.
6. SSE becomes polling if the host cannot sustain SSE; keep A2A `GetTask` and durable task state. Do not remove the remote-agent integration.

## Never cut
Real A2A integration, evidence provenance, the human approval gate, clean install on a fresh site, hosting reliability through judging, the failed-specialist demo moment, written setup instructions.

## Parked ideas (stretch only, after Freeze minus 3 days if everything is green)
Read-only `rovo:mcp` tools exposing task status; Marketplace submission for the bonus; hash-chained audit; Teamwork Graph enrichment. None of these may jeopardize the core.
