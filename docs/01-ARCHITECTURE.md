# 01. Architecture

**Revision:** 19 November 2026  
**Status:** Proposed architecture; protocol details are documented, but the end-to-end spike is not yet passed.

Tags: `[DOCS]` = documented platform behavior; `[DECISION]` = accepted Quorum decision; `[PROPOSAL]` = intended design; `[OPEN]` = verify in the spike.

## 1. System boundary

```text
Jira work item / Rovo Chat
        |
        | Forge rovo:agentConnector
        | A2A 1.0 / JSON-RPC 2.0 / optional SSE
        v
Forge app (registration, install/config modules, issue panel)
        |
        | remote endpoint; FIT in Authorization header
        v
External Go service — Quorum A2A server
  +-- auth/          FIT verification; app-user-token identity resolution
  +-- a2a/           JSON-RPC methods; task/context lifecycle; SSE
  +-- orchestrator/  deterministic supervisor and state machine
  +-- specialists/   telemetry, logs, runbook assessor (in-process)
  +-- evidence/      schema, provenance validation, correlation, quorum
  +-- approval/      typed challenge, owner binding, expiry, replay guard
  +-- simulation/    sample-only executor
  +-- store/         installations, contexts, tasks, events, evidence, audit
        |
        | Jira REST calls with x-forge-oauth-user
        v
Jira issue + attachments (Confluence optional)
```

Forge registers the agent and routes requests. The Go service implements the remote A2A server. The service responds directly to Jira's SSE request; do not add a Forge-hosted SSE relay. `[DOCS]`

## 2. Current platform contract to implement

### 2.1 A2A operations

Implement only the operations the Jira Remote Agent integration requires:

| Method | Required behavior |
|---|---|
| `SendMessage` | Accept non-streaming messages and chat follow-ups |
| `SendStreamingMessage` | Same request semantics as SendMessage; return SSE events when manifest declares streaming |
| `GetTask` | Return current task state; required even when streaming is enabled |
| `SubscribeToTask` | Re-establish an interrupted SSE connection; first event is current task, then subsequent updates |
| `CancelTask` | Cancel a non-terminal task when requested by Jira |

Use the exact current schemas and structured errors from the official documentation / sample. Known documented error cases include TaskNotFound (-32001), TaskNotCancelable (-32002) and UnsupportedOperation (-32004) in their documented contexts. Do not generalize an error code beyond the method / case specified by Atlassian.

### 2.2 Task and context rules

- New tasks start in `TASK_STATE_SUBMITTED`; transition to `TASK_STATE_WORKING` when execution begins.
- Supported states: `SUBMITTED`, `WORKING`, `INPUT_REQUIRED`, `AUTH_REQUIRED`, `REJECTED`, `COMPLETED`, `CANCELED`, `FAILED`, and `UNKNOWN`. Avoid `UNKNOWN` in normal operation.
- `INPUT_REQUIRED` means the task is paused waiting for user input. Jira does not poll while a task is in this state.
- `AUTH_REQUIRED` means the user must authenticate with a service. Quorum v1 has no external OAuth connection flow; do not use this state as a generic "not configured" or internal error state.
- Terminal states (`REJECTED`, `COMPLETED`, `CANCELED`, `FAILED`) cannot be restarted. A retry creates a new task.
- A first assignment / @mention arrives without a `contextId`; Quorum creates one and returns it. A follow-up in that conversation carries the same `contextId`.
- Conversations are private to one user and agent. Two users assigning the same issue produce separate contexts.
- Return exactly one task per message. Keep at most one active task per context. A context may hold prior terminal/interrupted tasks and one current active task.
- A user retry after a terminal task uses the same context ID but a new task ID.

**Open protocol edge:** When a task transitions to `INPUT_REQUIRED`, observe the exact SSE and follow-up behavior in S4. Do not hold an HTTP stream open indefinitely or assume Jira's behavior. The implementation decision must be recorded in ADR-012 after the spike.

### 2.3 Streaming

When `streaming: true` is declared in the `rovo:agentConnector` manifest, Jira sends `SendStreamingMessage`. Respond `200 OK` with `Content-Type: text/event-stream`. Each `data:` event contains a JSON-RPC 2.0 response with one `StreamResponse` member: `task`, `statusUpdate`, `artifactUpdate`, or `message`.

- The first event for tracked work is the `Task` object.
- Subsequent events may be task status or artifact updates.
- Close the stream when a terminal task state is reached.
- `GetTask` remains required.
- `SubscribeToTask` starts with current task state, then pending/new status and artifact updates. If the task is terminal, follow the documented `UnsupportedOperationError` behavior.
- Do not treat `Last-Event-ID` as a protocol-level resume mechanism. Jira's recovery contract is `SubscribeToTask`.
- Jira's documented connector limits include a 55-second synchronous timeout and 900-second SSE timeout; chat / work-item trigger timeouts differ. Re-check the current connector reference and record observed values during the spike.

`INPUT_REQUIRED` is an interrupted task state. Jira stops polling for that task while waiting for the user's chat reply. The exact stream-close / resume behavior must be measured in S4; the protocol decision is not to be guessed in code.

## 3. FIT authentication and user identity

### 3.1 Verify every request

For every remote request — message, task, stream, cancellation, installation webhook and any Forge endpoint — verify the bearer FIT before processing it:

1. Read the bearer token from `Authorization`.
2. Verify its signature with Atlassian's documented Forge JWKS.
3. Validate `iss` as `forge/invocation-token` and `aud` against the trusted app ID.
4. Validate `exp` and `nbf`.
5. Compare the signed `app.id` claim against the app ID from a trusted configuration source (for example, the Forge developer console); do not trust the token's app ID by itself.
6. Derive `installationId`, Jira `cloudId`, environment and Jira `apiBaseUrl` only from the verified claims. Prefer the Jira installation context's `apiBaseUrl` when multiple product contexts exist.
7. Reject missing, expired, malformed, wrong-audience, wrong-app or wrong-installation tokens before reading request data or dispatching work.

Never log the FIT, OAuth tokens or full request bodies containing incident data.

### 3.2 Resolve the actual invoking user

The FIT `principal` claim is documented for UI modules only. **Do not rely on it for A2A remote-agent requests.**

For user-scoped message and task requests:

1. Require the `x-forge-oauth-user` header when the operation is user-scoped.
2. Call Jira `GET /rest/api/3/myself` against the verified Jira `apiBaseUrl`, using that token as a bearer token.
3. Use the returned `accountId` as the authenticated user identity.
4. On an initial message, compare it with `data.userAccountId` when the payload includes that field. Treat a mismatch as an authorization failure.
5. On a chat follow-up (text-only payload), resolve the account from the current token and require it to equal the stored context owner.
6. On GetTask, SubscribeToTask and CancelTask, resolve the caller and require the context/task owner to match.

The app-user token is opaque. Do not parse it or treat its internal claims as a public API. The Jira `/myself` call is the identity check. A short-lived in-memory cache keyed by a one-way token fingerprint may be considered only if the spike shows repeated `/myself` calls are a material issue; never persist or log the raw token.

### 3.3 Jira API access and scopes

- `x-forge-oauth-user` is supplied for message and task requests when enabled in the remote manifest; use it for Jira reads so Atlassian enforces the invoking user's permissions.
- Use `app.apiBaseUrl` / the verified Jira context base URL from the FIT. Do not construct a tenant URL from a user-provided domain.
- v1 does **not** enable `appSystemToken` or request `read:app-system-token`.
- Expected Forge scopes to validate against actual endpoint usage:
  - `read:app-user-token` — to receive the app-user token.
  - `read:jira-work` — issue, attachment and work-item data.
  - `read:jira-user` — `GET /myself` identity resolution.
  - `write:jira-work` — only if the in-app sample loader creates Jira issues / uploads attachments, or the app itself posts comments. Keep this out if sample creation is removed or delegated to the user.

Run `forge lint`, check the current REST operation scopes, deploy and verify consent on a fresh install. Do not copy this list blindly if the actual endpoints differ.

## 4. Initial payload and context retrieval

The initial work-item message includes text plus structured data: invoking user account ID, agent account ID, invocation type, and work-item ID/key/summary/description. Chat messages, including follow-up replies, contain only a text part and have no `data` or `invocationType`.

The initial payload is not a full issue export. Attachments, other fields, comments and linked work items require separate REST calls using the invoking user's token. Resource references in the message provide titles/URLs, not document content or authorization.

Default demo attachments:

- `metrics.csv`
- `logs.jsonl`
- `runbook.md`
- `checks.json`

Confluence is optional in v1. If a Confluence page is fetched later, it must use a credential/authorization flow that respects the same user's permissions; it cannot be fetched with a privileged system token.

## 5. Request and task flow

1. User assigns `CHECKOUT-142` to Quorum.
2. Go service verifies FIT; resolves installation, cloud and invoking user; checks whether message ID is an idempotent replay.
3. Service creates a context if none was provided and creates one task in `TASK_STATE_SUBMITTED`.
4. Service immediately returns / streams the initial task object; execution moves it to `TASK_STATE_WORKING`.
5. Service retrieves allowed issue fields and attachments with the user's token. Each fetch is bounded by size and time limits.
6. Telemetry and Logs run concurrently. The Runbook Assessor runs as a separate recovery check. All three roles have independent deadlines and panic boundaries.
7. Evidence validator rejects findings without provenance. Correlation engine computes `supported`, `plausible` or `unknown` and records conflicts.
8. If and only if diagnosis is `supported`, the procedure is applicable, and every blocking prerequisite is satisfied, build a proposal. Unknown advisory prerequisites are displayed and require acknowledgement.
9. Task enters `TASK_STATE_INPUT_REQUIRED` with an exact approval challenge and allowed response grammar. S4 verifies how the stream and chat follow-up interact. The follow-up's caller is resolved again from `x-forge-oauth-user` and checked against context owner.
10. Typed response is accepted once only if it matches the outstanding challenge, task, proposal hash, owner and expiry. Reject/deny does not execute anything.
11. Simulated executor changes only the sample environment, records before/after state, and emits a final result. No real infrastructure is touched.

## 6. Product state machine

Local states are mapped to A2A states centrally. The table is a design proposal; exact allowed A2A transitions must be checked against the current A2A / Atlassian docs and exercised in S4.

| Local state | A2A state | Meaning / allowed next |
|---|---|---|
| `SUBMITTED` | `TASK_STATE_SUBMITTED` | Created; next `WORKING`, `FAILED`, `CANCELED` or `REJECTED` |
| `WORKING` | `TASK_STATE_WORKING` | Running; next `INPUT_REQUIRED`, `COMPLETED`, `FAILED` or `CANCELED` |
| `AWAITING_USER` | `TASK_STATE_INPUT_REQUIRED` | Paused for typed user response; after a valid follow-up return to `WORKING`, or finish according to the behavior validated in S4 |
| `AUTH_REQUIRED` | `TASK_STATE_AUTH_REQUIRED` | Reserved only for a real user authentication requirement; not used for setup errors in v1 |
| `COMPLETED` | `TASK_STATE_COMPLETED` | Terminal |
| `FAILED` | `TASK_STATE_FAILED` | Terminal; retry gets a new task ID |
| `CANCELED` | `TASK_STATE_CANCELED` | Terminal |
| `REJECTED` | `TASK_STATE_REJECTED` | Terminal |

Every accepted state transition is validated in one place and appends an audit event. Invalid transitions are rejected and logged without leaking sensitive data. Never use `TASK_STATE_UNKNOWN` as a normal application state.

## 7. Specialist roles and failure semantics

| Role | Input | Question | Affects cause quorum? |
|---|---|---|---|
| Telemetry | Metrics CSV | Did health change, when and by how much? | Yes |
| Logs | Logs JSONL | Did a new error signature appear and become material? | Yes |
| Runbook assessor | Runbook + prerequisite evidence | Does a recovery procedure apply and are its gates evidenced? | **No** |

These are three analytical roles inside one Go process, not separately deployed agents. The supervisor supplies per-role timeouts, bounded concurrency, panic recovery, partial result retention and deterministic fault injection for tests. A diagnostic role failure caps cause support at `plausible`; recovery-assessor failure blocks proposals but does not erase the diagnosis.

## 8. Quorum and remediation safety gates

Cause support is computed only over Telemetry and Logs:

- `supported`: both diagnostic specialists support the same hypothesis and neither contradicts it; no unresolved diagnostic conflict.
- `plausible`: one specialist supports while the other is failed / inconclusive, or evidence conflicts / falls short of support.
- `unknown`: neither specialist supports the hypothesis.

A remediation proposal is permitted only when all conditions are true:

1. Cause support is `supported`.
2. Runbook assessor completed successfully.
3. The procedure applies to the identified service and incident symptoms.
4. Every **blocking** prerequisite is `satisfied` with cited evidence.
5. The action is part of the declared simulation allow-list.

Unknown **advisory** prerequisites may be acknowledged by the context owner using a typed command. Acknowledgement does not change the prerequisite's status; it records that the user accepts the advisory uncertainty. An unknown, failed or unsatisfied **blocking** prerequisite cannot be waived in v1.

If any gate fails, Quorum keeps the diagnosis and evidence but does not construct an executable remediation proposal. It may show a non-executable recommendation for information only, clearly labelled as blocked.

## 9. Approval contract (ADR-012)

Approval occurs in the same Rovo Chat context in v1. The issue panel is read-only for evidence/status; it does not contain Approve/Reject buttons.

When a proposal is eligible, generate a random, short, human-readable challenge and persist only a hash of it. Bind the approval record to:

- installation ID and cloud ID;
- authenticated Jira account ID (context owner);
- context ID and task ID;
- canonical proposal hash;
- challenge hash;
- creation and expiry timestamps;
- consumed timestamp / decision.

Example command grammar (exact case and fields are parsed, not inferred):

```text
ACK advisory-db-owner-notice APPROVE Q7K4M2
APPROVE Q7K4M2
REJECT Q7K4M2
```

The acknowledgement command is required only when the proposal lists an unknown advisory prerequisite. It does not satisfy a blocking prerequisite. The approval command must refer to the currently outstanding proposal and its challenge. The same challenge cannot be used twice, by another user, on another task or after expiry. Natural-language text such as "looks good" is not approval.

If S4 shows that Jira cannot continue the same task after `INPUT_REQUIRED`, record the observed behavior in ADR-012 and implement the documented A2A-compatible continuation without creating two active tasks in one context. Do not guess.

## 10. Storage and tenancy

The storage interface has in-memory test and durable production implementations. Storage choice is ADR-005 and must be selected only after zero-cost / card-free / uptime testing.

Every record is scoped by at least:

`installationId`, `cloudId`, `userAccountId`, `contextId`, `taskId` (fields that do not apply to a record may be null but must not weaken its access control).

Store task snapshots, task events, evidence, approval challenges, audit records and fixture simulation state. Require owner checks on every access. Never share memory or task state between users. Store the install record from a verified lifecycle webhook. Reinstall may produce a different installation ID; define migration/cleanup behavior in ADR-014.

## 11. Security controls

- FIT verification before handling all remote requests.
- Trusted app ID configured outside the request; issuer/audience/expiry/not-before validation.
- App-user token only; no system-token fallback.
- Resolve caller through `GET /myself`; cross-check initial payload ID and context owner.
- Tenant, installation, user and context isolation at repository / query boundary.
- Attachment size, decompression and parse-time limits.
- Timeouts on all network and worker operations; bounded concurrency.
- Random one-time challenge; server-side expiry; replay protection.
- No logging tokens, raw attachment contents or full issue text.
- Fault injection disabled by default, and available only to local/test harness or authenticated owner-controlled demo configuration.

## 12. Observability

Structured JSON logs with request ID, task ID, context ID, specialist ID, transition and duration. Expose `/healthz` and `/readyz` without sensitive details. An authenticated operational view may show counts and durations, never task content from other users. Distinguish service health from tenant-specific authorization failures.

## 13. Repo layout proposal

```text
forge-app/                  manifest, endpoint config, issue panel, sample loader
agent/cmd/server/           Go entrypoint
agent/internal/config/      centralized typed config loaded from env with defaults
agent/internal/auth/        FIT, JWKS, app-user-token identity resolution
agent/internal/a2a/         JSON-RPC, message/task methods, SSE
agent/internal/orchestrator/ state machine, supervisor, dispatch
agent/internal/specialists/ telemetry, logs, runbook assessor
agent/internal/evidence/    schema, validator, correlation, quorum
agent/internal/approval/    challenge, parsing, owner binding, replay guard
agent/internal/simulation/  allow-listed sample-only executor
agent/internal/store/       interfaces + durable and memory implementations
fixtures/default/           incident and evidence attachments
fixtures/conflict/          diagnostic disagreement case
fixtures/no-runbook/        recovery assessor failure case
docs/                       planning, specification and verification
```

## 14. Platform facts to re-check

Use `docs/REFERENCES.md` as the source list. In particular, re-check: remote-agent payload shapes, the `principal` claim's documented scope, app-user-token availability, task state semantics, `INPUT_REQUIRED` stream behavior, production / non-contributor installation, API scopes and timeout values. The spike is the authority on observed behavior in the chosen dev / judge environment.
