# 06. Testing and verification

**Goal:** protect protocol correctness, tenant/user privacy, evidence integrity and the human approval boundary. No test result may be claimed until it has actually been run.

## 1. Test layers

| Layer | Coverage | Suggested location |
|---|---|---|
| Unit | State machine, parsers, evidence schema, correlation, quorum and prerequisite rules | `agent/internal/*` |
| Protocol | JSON-RPC validation, A2A method schemas, errors, SSE framing and `SubscribeToTask` | `agent/internal/a2a` |
| Concurrency | Parallel roles, deadlines, panics, cancellation, partial results | `agent/internal/orchestrator` |
| Persistence | Reload, restart recovery, event ordering, idempotency | `agent/internal/store` |
| Security | FIT verification, caller identity, owner checks, approval replay, oversized bodies | `agent/internal/auth`, `approval` |
| End-to-end | Full sample incident against a test Jira site | `scripts/` |
| Manual | Fresh install, non-contributor test, UI and accessibility | checklists below |

## 2. Required protocol tests

- New task response starts at `TASK_STATE_SUBMITTED`, then transitions to `TASK_STATE_WORKING`.
- A `SendMessage` without `contextId` creates a new context.
- A follow-up with a known `contextId` is bound to the authenticated owner.
- Exactly one task is returned for each message.
- At most one active task exists per context.
- Duplicate message ID is idempotent and does not dispatch specialists twice.
- `GetTask` returns the current persisted task.
- `SubscribeToTask` starts with current task state and then subsequent events; terminal-task behavior matches the documented error.
- `CancelTask` cancels only a non-terminal task and does not permit task reuse.
- Retry after `FAILED`, `CANCELED` or `REJECTED` creates a new task ID in the same context.
- SSE framing uses valid JSON-RPC responses and `text/event-stream`.
- The stream begins with a `task` (or a one-shot `message` only when the operation is not task-tracked).
- Reconnection does not repeat specialist work or duplicate audit events.
- `INPUT_REQUIRED` and follow-up behavior match the observed S4 contract. Do not hard-code an unverified stream-resume assumption.

## 3. Required FIT and identity tests

- Missing, malformed, tampered, expired, not-yet-valid and wrong-audience FITs are rejected.
- Wrong `iss` and untrusted / mismatched `app.id` are rejected.
- Installation / cloud context is taken only from verified FIT claims.
- The app-user token is never logged, stored or parsed as a public identity token.
- `GET /rest/api/3/myself` resolves the authenticated account ID.
- On initial assignment, `/myself.accountId` must match `data.userAccountId`.
- On chat follow-up, `/myself.accountId` must match the stored context owner even though the request has only a text part.
- GetTask, SubscribeToTask and CancelTask require the same installation / context / user ownership.
- A caller from another tenant or user cannot read or mutate task, evidence, approval or audit records.
- A permission-denied attachment read becomes a typed finding; no system-token fallback exists.

## 4. Evidence and decision tests

- Findings without specialist, claim, source, locator, observed time, created time or confidence basis are rejected.
- Inference evidence must reference existing observations.
- Telemetry onset before deployment contradicts the deployment-associated hypothesis.
- New post-deployment log signature above threshold supports it.
- Telemetry/log timing disagreement creates an explicit conflict.
- Both diagnostic specialists support and neither contradicts: `supported`.
- One diagnostic specialist fails or is inconclusive: at most `plausible`.
- Any unresolved diagnostic conflict: at most `plausible`.
- Neither supports: `unknown`.
- Runbook assessor failure does not erase diagnosis but blocks remediation.
- Missing or inapplicable procedure blocks remediation.
- Unknown / unsatisfied blocking prerequisite blocks proposal; no acknowledgement bypass is accepted.
- Unknown advisory prerequisite requires acknowledgement before typed approval.
- Unknown advisory acknowledgement does not change its evidence status.
- A runbook is never labelled tested without a separate linked test record.
- Identical fixture inputs and configuration produce identical outputs over 20 runs.

## 5. Approval and simulation tests

- Only exact typed commands are accepted; natural-language approval is rejected.
- Approver must resolve to the authenticated context owner.
- Command must match the outstanding challenge, task ID, context and proposal hash.
- Challenge expires; expired approvals are rejected.
- Challenge is single-use; replay is rejected and audited.
- A proposal hash change invalidates the existing challenge.
- A command from another context / tenant / user is rejected.
- Blocking prerequisites cannot be waived by command syntax.
- A rejection records the decision and does not run the executor.
- The executor only changes sample state and has no route to real infrastructure.

## 6. Resilience and fault injection

Fault injection modes: delay, hang and panic per analytical role. They are disabled by default and unavailable to unauthenticated callers. Do not expose an unauthenticated fault-injection HTTP endpoint.

Required cases:

- Telemetry fails; Logs completes: diagnosis at most plausible; no proposal.
- Logs fails; Telemetry completes: diagnosis at most plausible; no proposal.
- Runbook assessor fails: supported diagnosis may remain, proposal blocked.
- Both diagnostic roles fail: diagnosis unknown or task failed with partial evidence retained according to the task error policy.
- Service restarts mid-task: recover from durable state or mark the task failed with a clear restart reason; never silently rerun completed work.
- User cancels mid-investigation: cancel contexts and prevent later proposal / approval.
- Client disconnects: task continues once; SubscribeToTask resumes the event view.

## 7. Ten-run judge rehearsal

Before G5, run the complete judge path ten times on the production install:

- 5 x Scenario A full success.
- 3 x Scenario B runbook assessor failure.
- 1 x diagnostic specialist failure.
- 1 x diagnostic disagreement / conflict.

Record every run, duration, failure and issue in `STATUS.md`. The ten-run gate passes only if every expected result appears and there is no cross-user data leak, duplicate simulation or invalid approval.

## 8. Manual QA checklist

**Install:** production link works on a fresh site; non-contributor can invoke; scope consent is correct.  
**Setup:** connection test works and gives useful errors.  
**Sample:** creates real Jira issue and attachments; reset is idempotent; no Confluence dependency.  
**Panel:** every state in `docs/05` is visible; evidence locators work; no placeholder text.  
**Accessibility:** keyboard navigation, readable contrast, labels and loading states.  
**Honesty:** sample / simulation labels are present; UI and video make no unsupported claims.

## 9. Red-team questions before freeze

1. Are the roles truly different in input and algorithm, rather than three paraphrases?
2. Can every claim be traced to a source and locator?
3. Can a conflict prevent a proposal?
4. Can a failed recovery assessor preserve the diagnosis while blocking the action?
5. Can any user approve another user's task?
6. Can advisory acknowledgement accidentally bypass a blocking prerequisite?
7. Can a replayed or modified challenge trigger a second simulated action?
8. Does a fresh non-contributor site work without developer assistance?
9. Does the service remain up through the published judging window?
10. Is every line in the Devpost page supported by the implementation?
