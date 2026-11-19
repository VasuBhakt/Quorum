# STATUS — current project state

**Last updated:** 2026-11-19  
**Current phase:** Phase 0 — platform spike  
**Next milestone:** G0 technical checkpoint on 20 Nov; final go/no-go after hosting / site checks by 22 Nov  
**Fallback active:** No  
**Implementation status:** No app implementation, deploy or test pass is asserted by this documentation revision.

> Update this file after every implementation task. The plan is not evidence of completion.

## Gate status

| Gate | Target date | Status | Evidence |
|---|---|---|---|
| G0 technical | 20 Nov 2026 | Pending | |
| G0 final / hosting | 22 Nov 2026 | Pending | |
| G1 | 24 Nov 2026 | Pending | |
| G2 | 27 Nov 2026 | Pending | |
| G3 | 30 Nov 2026 | Pending | |
| G4 | 7 Dec 2026 | Pending | |
| G5 | 10 Dec 2026 | Pending | |
| Feature freeze | 14 Dec 2026 | Pending | |
| Internal submission | 20 Dec 2026 | Pending | |

## Task log (newest first)

| Date | Task ID | Result | Evidence / command | Notes |
|---|---|---|---|---|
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
