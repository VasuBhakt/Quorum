# AGENTS.md — Quorum repository instructions

Read this entire file before editing. The human owner is a solo builder. The schedule is fixed; reliable product behavior outranks architectural novelty.

## 1. Product and current truth

Quorum is a Jira remote agent registered through Forge `rovo:agentConnector`. A Go service handles the A2A 1.0 JSON-RPC interface. Two deterministic diagnostic specialists (telemetry and logs) investigate permitted incident inputs; a third deterministic role (runbook assessor) evaluates recovery procedure applicability and prerequisites but **never votes on cause**. Quorum permits a remediation proposal only when the diagnostic result is `supported` and the recovery gate passes. The only executor in v1 simulates the action.

This repository is currently a specification and planning pack. Unless `docs/STATUS.md` records implementation evidence, assume code, tests, hosting and app installation do not exist yet.

## 2. Read order

1. `README.md`
2. `docs/INDEX.md`
3. `docs/STATUS.md`
4. `docs/00-PROJECT-BRIEF.md`
5. `docs/02-MASTER-PLAN.md`
6. Relevant sections of `docs/01-ARCHITECTURE.md` and `docs/04-SPECIALISTS-AND-EVIDENCE.md`
7. `docs/09-RISKS-AND-OPEN-QUESTIONS.md`

## 3. Operating loop for every task

1. Open the task in `docs/02-MASTER-PLAN.md`. Confirm dependencies and gate status.
2. Re-read the relevant official source from `docs/REFERENCES.md`. Do not invent Forge manifest keys, A2A method names, states, JSON shapes or REST scopes from memory.
3. Make the smallest change satisfying the task's acceptance criteria.
4. Run the stated verification. If it cannot be run, mark it **not run** and explain why. Never imply a pass.
5. Update `docs/STATUS.md` with task ID, result, exact command / manual steps, evidence and outstanding issues.
6. Commit one task at a time using `type(scope): summary [TASK-ID]`.
7. Stop at a gate and apply its pass/fail rule before proceeding.

## 4. Non-negotiables

1. **Zero spend:** no paid plan, card, paid API, credit or hosting upgrade. Stop and ask the human if one is required.
2. **No secrets in git:** never commit tokens, `.env`, Forge credentials, private URLs or signing secrets. Commit `.env.example` only.
3. **A2A correctness:** implement only the methods and schemas verified in current Atlassian docs: `SendMessage` or `SendStreamingMessage`, `GetTask`, `SubscribeToTask`, and `CancelTask`. Copy exact structures from the docs / official sample.
4. **Initial task state:** a newly returned task begins at `TASK_STATE_SUBMITTED`; it may then transition to `TASK_STATE_WORKING`.
5. **Task cardinality:** return exactly one task per message. Maintain at most one active task per context. A retry after a terminal task creates a new task; never reuse a terminal task.
6. **Streaming:** even with SSE, implement `GetTask`. `SubscribeToTask` begins with the current task state and then subsequent updates. Do not implement `Last-Event-ID` as a substitute for `SubscribeToTask`.
7. **FIT security:** verify every inbound Forge Invocation Token using Atlassian JWKS, expected issuer `forge/invocation-token`, expected audience from trusted app configuration, and an app ID from a trusted source. Validate expiry / not-before and the signed installation context. Never log the token.
8. **Identity resolution:** FIT `principal` is documented for UI modules only; do not rely on it for A2A agent calls. For user-scoped message/task requests, use `x-forge-oauth-user` to call Jira `GET /rest/api/3/myself`, resolve the authenticated `accountId`, and compare it with the initial A2A `data.userAccountId` when that field exists. For chat follow-ups, bind the authenticated account to the stored context owner. Never trust identity in message text, query parameters or browser-supplied fields.
9. **User-scoped data only:** use the invoking user's token (`x-forge-oauth-user`) for Jira reads. Never enable or use `x-forge-oauth-system` / `appSystemToken` in v1. A permission failure becomes a typed finding; never fall back to a more privileged identity.
10. **Tenant and user isolation:** scope installations, contexts, tasks, evidence, approvals and audit records by `installationId` / `cloudId` and `userAccountId`. Verify ownership for every read, update, cancel, subscribe and approval.
11. **No LLM in the evidence path:** all measurements, parsing, correlation, confidence and remediation gates are deterministic. Do not add an LLM to generate or modify evidence.
12. **Simulated remediation only:** no real infrastructure API, shell command, deployment or rollback. Clearly label the environment and action as simulated.
13. **Evidence provenance:** every finding has source type, source reference, locator, observation time, specialist ID and evidence basis. Reject malformed or unsupported findings.
14. **Approval gate:** only an authenticated invocation by the context owner can approve. Approval is one-use, proposal-hash-bound, task-bound, expiring and audited. Plain-language chat must not bypass the typed command parser.
15. **Claims:** never say "root cause confirmed", "rollback is safe" or "tested" unless a test record proves it. Prefer "evidence supports"; state what remains unknown.
16. **Scope lock:** no MCP, Teamwork Graph, external integrations, multi-model routing or additional incident classes in v1. Record stretch ideas in `STATUS.md` only.
17. **Stdlib first:** add Go dependencies only after recording why in `DECISIONS.md`.

## 5. Security review required for changes

Before accepting code that handles identity, files, task IDs, approvals, storage or webhooks, review the corresponding threat cases in `docs/06-TESTING-AND-VERIFICATION.md`. Do not merge if the same task ID can be accessed by another tenant or user, if an approval can be replayed, or if an unverified request can trigger work.

## 6. Human-only actions

Account creation, Forge login, installation consent, public deployment, hosting signup, repository publication, license choice, video recording, Devpost submission and final go/no-go decisions are `[HUMAN]`. When needed, write the exact action and commands into `docs/STATUS.md` under "Human actions needed" and stop that task.

## 7. Stop and ask the human when

- Payment, card, new account or login is required.
- Official platform docs contradict the pack.
- A gate or kill criterion fails.
- You need to change scope, category, the A2A architecture or safety boundary.
- The user identity or tenant cannot be verified.
- A destructive action is proposed.

## 8. Code conventions

- Go 1.22+ unless the installed toolchain / official dependencies require another version; record the actual version.
- Table-driven tests for state transitions, input parsing, correlation and authorization.
- Structured JSON logs; never log secrets, tokens or full incident payloads.
- `context.Context` and deadlines for worker / I/O calls.
- Thin Forge resolvers; business rules in Go.
- **Strict configurability:** Never hardcode operational parameters, thresholds (e.g. error rate deltas, sample counts, window sizes), timeouts, limits, or URLs. Always extract them via a centralized typed configuration struct loaded from environment variables with sensible defaults. Every variable must be documented in `agent/.env.example`.
- **Thorough commentary and workflow documentation:** Write comprehensive, descriptive comments for every package, struct, interface, exported function, and complex logic block. Explain *what* each function does, *why* it does it, inputs/outputs, edge cases, and exactly where it fits into the broader Quorum workflow so any engineer can follow along effortlessly.

## 9. Definition of done

A task is done only when its code exists, tests are written, verification has been run and recorded, `STATUS.md` is updated, no secrets are added, and the implementation matches the accepted ADRs. A documentation-only change must be labelled as such.
