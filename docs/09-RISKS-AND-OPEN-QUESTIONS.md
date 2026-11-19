# 09. Risks and open questions

Open questions are not answered by optimism. Resolve them through the named spike, write evidence in `docs/spike-report.md`, then update the associated ADR.

## 1. Open questions

| ID | Question | Why it matters | How to resolve |
|---|---|---|---|
| Q1 | Does the deployed `rovo:agentConnector` receive all expected FIT and app-user-token headers on assignment, chat, GetTask, SubscribeToTask and CancelTask? | Auth and data-access contract | S2 / S4 capture redacted requests |
| Q2 | On text-only Rovo Chat follow-ups, does `x-forge-oauth-user` reliably identify the caller through `GET /myself`, and does it match context ownership? | Approval / privacy | S2 test initial and follow-up messages as two users |
| Q3 | What is the observed A2A state / stream behavior at `INPUT_REQUIRED`, after chat reply and on retry? | Approval lifecycle | S4; decide ADR-012 |
| Q4 | Does `SubscribeToTask` reconnect behavior work through the chosen hosting proxy without duplicate work? | Reliable progress | S4 forced-disconnect test |
| Q5 | Can a production-installed app be invoked by a non-contributor on a separate site? | Judge path | S6 using second site and account |
| Q6 | Is a free, no-card host + durable store available and reliable through judging? | Service viability | S5 and 24-hour uptime test |
| Q7 | Does the installation webhook arrive, verify, and auto-provision the tenant as expected? What is the reinstall behavior? | Fresh install / tenancy | S8 |
| Q8 | Is Rovo/agent connector invocation visible on the judge-like site and under its entitlement? | User access | S7; do not infer from a developer site |
| Q9 | Can sample generation create issues and upload all four files with the chosen minimal scopes? | Fresh install | P4 sample-generator test |
| Q10 | Does the exact app-user token authorize Jira `/myself`, issue, attachment and upload endpoints as scoped? | Consent / permissions | S2 and `forge lint`; test a limited-permission user |
| Q11 | How should a context continue after INPUT_REQUIRED: resume same task or create a new task within the same context? | A2A lifecycle | S4; record observed protocol-compatible behavior in ADR-012 |

## 2. Risk register

| Risk | Likelihood | Impact | Mitigation | Owner |
|---|---|---|---|---|
| Non-contributor invocation fails | Medium | Critical | Production install and second-site test before building the full product | Human + agent |
| App-user token / user identity not available as expected | Medium | Critical | S2 test; `/myself` identity resolution; stop if identity cannot be bound safely | Agent |
| FIT verification wrong or too permissive | Medium | Critical | JWKS signature, trusted app ID, issuer/audience/time validation; negative tests | Agent |
| Host sleeps, expires or needs payment | Medium | Critical | Start uptime clock early; zero-spend gate; switch or kill before deep build | Human |
| Proxy buffers SSE or terminates streams | Medium | High | Test real host; `SubscribeToTask`; polling fallback | Agent |
| A2A protocol consumes the schedule | Medium | High | Official sample first; explicit gates; avoid implementing full A2A beyond needed methods | Agent |
| Specialists look like three paraphrases | Medium | High | Separate inputs/algorithms and role responsibilities; only two diagnostic votes | Agent |
| False positive causes proposal | Medium | Critical | Supported-only rule; blocking prerequisites; human gate; deterministic tests | Agent |
| Advisory acknowledgement bypasses blocking check | Low | Critical | Policy-defined classes; test parser and proposal builder separately | Agent |
| Approval replay or cross-user approval | Low | Critical | One-time challenge bound to user/context/task/proposal/expiry | Agent |
| Fresh site lacks Rovo or required entitlement | Medium | High | Test exact judge-like site; document visible prerequisites and fallback | Human |
| Sample-only demo looks hardcoded | Medium | High | Same adapters for fixture and real inputs; second dataset; bring-your-own path | Agent |
| Scope creep | High | High | Scope lock and cut order; freeze on 14 Dec | Human |
| Competitor overlap | High | Medium | Position on evidence/recovery gate, not generic AI incident response | Human |
| Secrets leak | Low | Critical | `.gitignore`, secret scan, no raw token logs, review before public push | Human + agent |

## 3. Assumptions treated as unproven

- The selected Rovo experience is enabled for the judge's account.
- The app connector can be invoked by a non-contributor after production installation.
- The user token is available for all required message/task requests.
- The user token can call `/myself`, issue reads and attachment retrieval using the selected scopes.
- The chosen host supports long-lived SSE without buffering or unexpected idle termination.
- A no-card host and durable storage can stay viable until the end of the judging window.
- The sample generator's `write:jira-work` consent is acceptable for the judge.
- The observed A2A `INPUT_REQUIRED` continuation behavior is compatible with the one-active-task-per-context constraint.

Until each is verified, do not claim it in the Devpost write-up.
