# Revision notes — final polish pass

**Date:** 19 November 2026  
**Input:** `quorum-docs (1).zip`  
**Purpose:** remove cross-document contradictions and turn the pack into a coherent implementation specification for the Quorum platform spike and v1 build.

## Changes made

1. **Identity and authentication:** FIT is validated against JWKS, issuer, audience and trusted app ID. The design no longer assumes FIT `principal` is available for A2A. It resolves the invoking user using `x-forge-oauth-user` and Jira `/rest/api/3/myself`, cross-checks initial `data.userAccountId`, and binds text-only chat follow-ups to the stored context owner.
2. **Least privilege:** removed app-system-token use from v1. Added explicit scope rationale and made `write:jira-work` conditional on sample creation / app-posted comments.
3. **A2A lifecycle:** new task begins `TASK_STATE_SUBMITTED`; `GetTask` remains mandatory with streaming; `SubscribeToTask` begins with current task state; retries create new tasks; no `Last-Event-ID` assumption.
4. **Approval:** same Rovo Chat context; typed, one-use, expiring challenge bound to installation, user, context, task and proposal hash. Issue panel is read-only for evidence/status. Exact INPUT_REQUIRED continuation remains a spike test and ADR decision.
5. **Safety threshold:** remediation requires a `supported` diagnosis, a successful applicable recovery assessment, all blocking prerequisites satisfied and a simulated allow-listed action. `plausible` or `unknown` never allow a proposal.
6. **Prerequisite semantics:** blocking and advisory prerequisites are distinct. Unknown blocking prerequisites cannot be acknowledged away; unknown advisory items require explicit acknowledgement without changing their evidence status.
7. **Demo consistency:** Scenario A satisfies the DB compatibility blocking prerequisite and includes one unknown advisory notification. Scenario B fails the Runbook Assessor and retains diagnosis while blocking the proposal.
8. **Specialist responsibilities:** Telemetry and Logs alone vote on cause. Runbook Assessor is recovery-only. All three are in-process analytical roles, not separately deployed agents.
9. **Judge flow:** sample requires `metrics.csv`, `logs.jsonl`, `runbook.md`, `checks.json`; Confluence is optional. Approval is chat-only in v1.
10. **Scope and tests:** updated scope-cut order, security tests, context ownership tests, prerequisite tests and ten-run rehearsal profile.
11. **Ripcord:** softened SQL reversibility claims; structural rollback is not necessarily data-safe.
12. **Repository usability:** added README, documentation index, spike report template and this revision note.

## Verification boundary

This was a documentation-only pass. No Forge manifest was deployed, no Go service was built, no test suite was run, no app was installed and no hosting option was tested. `docs/STATUS.md` keeps those items pending.
