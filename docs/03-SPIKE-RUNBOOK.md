# 03. Spike Runbook (G0, revised 19 Nov 2026)

Purpose: find out cheaply and early whether the A2A remote-agent path works end to end for a judge. Branch: `spike/agent-connector`. Throwaway code is fine. No UI, specialists or LLM work during the spike.

Record each result in `docs/spike-report.md` (template at the bottom). A step passes only with evidence.

**Priority order (do in this order, since time is short):** S1, S2, S3, S6, S4, S8, then S5 and S7. Start the S5 uptime clock as early as possible because it needs 24 hours.

## S1. Run the official sample unchanged
Find the sample repo linked from the Rovo Agent Connector docs. Deploy exactly as documented. Assign a work item.
**Pass:** the sample's reply appears in Jira. **Record:** repo URL, commands, versions, doc errors.

## S2. FIT verification, payload and user-token identity
Facts from the docs `[DOCS]` to verify against reality:
- Every request carries a FIT in `Authorization`; verify it with Atlassian JWKS, expected issuer and expected audience. Compare the signed app ID with a trusted configured app ID.
- `x-forge-oauth-user` is available on message/task requests when enabled; use it for user-permission-aware Jira calls. Treat the OAuth token as opaque.
- Initial work-item messages include `data.userAccountId`; Rovo Chat messages are text-only. The FIT `principal` claim is documented for UI modules only.
Steps:
1. Capture assignment, @mention, chat, GetTask, SubscribeToTask and CancelTask headers/body with secrets and incident content redacted.
2. Implement FIT verification with JWKS in Go. Check issuer, audience, expiration, not-before and trusted app ID.
3. Using `x-forge-oauth-user`, call Jira `GET /rest/api/3/myself`; record returned `accountId`. On initial assignment, compare it with `data.userAccountId`.
4. In Rovo Chat, verify the text-only follow-up resolves to the stored context owner using `/myself`. Repeat with a second user.
5. Fetch the issue and a fixture attachment as the invoking user. Repeat with a user who cannot see the issue.
**Pass:** FIT verified; `/myself` identity matches the initial payload and context owner; user-scoped Jira reads respect permission. Record exact claim paths, `apiBaseUrl`, scopes, headers and token presence. Do not log tokens.

## S3. Minimal Go endpoint with streaming and GetTask
- Replace the sample with your Go service. Implement `SendStreamingMessage` (first event `task`, then `statusUpdate` events, then COMPLETED, then close) and `GetTask`.
- Copy manifest keys and payload shapes from the docs and sample.
**Pass:** assigning an issue shows the streamed sequence; GetTask returns correct state.

## S4. Protocol edges
1. **Long task:** run for 90 seconds with a status event every 5 seconds; record actual timeout.
2. **SubscribeToTask:** force the SSE connection to drop. Observe the request, then return the current task as the first event followed by later events. Verify specialist work is not rerun and events are not duplicated. Do not rely on Last-Event-ID.
3. **CancelTask:** cancel from Jira; record request shape and resulting state.
4. **Terminal state:** subscribe to a terminal task; confirm documented UnsupportedOperation behavior.
5. **INPUT_REQUIRED:** transition to `TASK_STATE_INPUT_REQUIRED`. Record whether the SSE connection remains open / closes, whether Jira stops polling, and how a chat follow-up arrives. Confirm the follow-up contains a `contextId` and text part, then resolve the user through `x-forge-oauth-user` + `/myself`. Determine whether the same interrupted task resumes or a new task is required in that context.
6. **Retry after terminal:** after FAILED, request retry in chat; confirm same contextId, new taskId, and no reuse of terminal task.
7. **Duplicate delivery:** replay the same message ID; confirm idempotency.
**Pass:** all behaviors and discrepancies recorded; no unauthorized context access; timeouts compared with current connector docs.

## S5. Hosting and persistence options (zero spend, no card)
Evaluate for each option: free tier terms, card required, sleeps when idle, cold start, streaming support (some proxies buffer SSE), persistent disk, request duration limits, expiry, can it reach Atlassian APIs.
Options: (a) free hosts with HTTPS, (b) Forge hosted storage called from the remote over REST (check limits and pricing), (c) Forge container services (Preview): check whether available to you, whether enrollment is required, and cost, (d) a free managed database for state.
Start an external uptime check on `/healthz` and let it run at least 24 hours.
**Pass:** one option shows no card, working streaming, acceptable idle behavior, and a believable path to stay up through 3 Feb 2027. **Hard rule:** zero spend; stop and ask if everything requires payment.

## S6. Production deploy, install link, non-contributor
Deploy to the **production** environment; create the distribution link; install on a **second** site; invoke as a user who is **not** an app contributor.
Why: non-production apps can fail on invocation for non-contributors `[DOCS]`; judges are not contributors.
**Pass:** correct reply for that user.

## S7. Rovo visibility and judge-like sites
Test assign-to-work-item and chat on (a) a free developer site, (b) a Forge-provisioned demo development site (see Forge docs, "Provision a demo development site"), (c) the Codegeist demo site if available. Record whether Rovo must be enabled, how the agent panel appears, and how INPUT_REQUIRED replies work without Rovo.

## S8. Installation trigger and tenant provisioning
Install on a second site; confirm the `avi:forge:installed:app` webhook arrives with a verifiable FIT; store `cloudId` and `installationId`; confirm that invoking the agent immediately after install works with auto-provisioning (no admin step). Confirm what happens on uninstall and reinstall (new installationId).

## S9. Gate G0 decision
| Step | Result | Evidence | Notes |
|---|---|---|---|
| S1 sample runs | | | |
| S2 FIT and user token | | | |
| S3 own endpoint, streaming, GetTask | | | |
| S4 protocol edges | | | |
| S5 hosting and persistence | | | |
| S6 production, non-contributor | | | |
| S7 Rovo visibility | | | |
| S8 install trigger, auto-provision | | | |

**Decision rule**
- **Technical checkpoint (Fri 20 Nov):** S1, S2, S3, S4 and S6 must be demonstrated or have a bounded, documented workaround accepted by the human. If identity verification or a non-contributor path cannot be made safe, stop.
- **Final GO / NO-GO (Sun 22 Nov):** S5, S7 and S8 must also be complete; the no-card host/storage option must have at least 24 hours of external uptime evidence.
- S6 fails with no documented workaround: **NO-GO**.
- S2 fails (FIT cannot be verified or caller cannot be bound to a user / context): **NO-GO**. Do not weaken identity controls to save the project.
- S3/S4 streaming is unreliable but A2A task polling with durable `GetTask` works: **GO only if** the human accepts polling as the UI progress path and the rest of the judge experience still works.
- S5 fails (no viable zero-cost hosting and persistence through judging): **NO-GO** unless another tested option exists.
On GO, update ADR-001, ADR-005, ADR-010, ADR-011, ADR-012 and ADR-014 as applicable. On NO-GO, follow `docs/08`. Never spend the rest of November rescuing a fragile integration.
