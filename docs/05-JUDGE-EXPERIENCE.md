# 05. Judge experience

Treat this as product acceptance criteria. Judges are expected to install the app in their own Atlassian environment and follow the written steps without the developer present.

## 1. Product principles

- Fresh install, no pre-existing project, issue, attachment or Confluence page required.
- No dependency on the developer being an app contributor or on a laptop remaining online.
- A judge can reach the first sample investigation in under 10 minutes.
- Sample data and simulated actions are labelled.
- A judge can try a second dataset without editing source code.
- A permission error is explained; the app never uses a system token to bypass it.

## 2. First-run sequence

1. Install Quorum from the submitted Forge distribution / installation link.
2. Open **Quorum setup**. The verified install event provisions the installation record; do not ask the judge to paste a secret or cloud ID.
3. Click **Test connection**. Show remote reachability, last successful check and a clear failure remedy.
4. Click **Load sample incident**. The app creates a real Jira issue and attaches `metrics.csv`, `logs.jsonl`, `runbook.md` and `checks.json`; the Go service initializes matching sample environment state.
5. Open the issue and assign it to the Quorum agent.
6. Watch progress and review the diagnostic evidence, conflicts, recovery assessment and proposal eligibility.
7. If eligible, Quorum requests input in the Rovo agent conversation. The judge uses the displayed typed acknowledgement / approval grammar. The issue panel is read-only for evidence and status.
8. The simulated executor updates sample state; Quorum displays before/after state and the audit timeline.
9. Click **Reset sample** to return the sample issue/environment to its original state.

Confluence is not required for the default sample.

## 3. Typed approval experience

The proposal UI must show:

- Diagnosis support level and two diagnostic sources.
- Recovery procedure name and source.
- Every prerequisite, labelled blocking or advisory, with its evidence and status.
- Why the proposal is permitted or blocked.
- Exact command syntax and challenge code.
- Expiry time and the identity to which approval is bound.

Only the Rovo Chat context accepts the typed command in v1. The issue panel has no Approve / Reject buttons. Natural language such as "yes" or "looks good" is not an approval.

## 4. Bring-your-own-incident path

A judge may create a Jira issue, add the `Quorum context` block and attach `metrics.csv`, `logs.jsonl`, `runbook.md` and `checks.json` in the documented formats. A missing required file produces a typed, field-specific message. Do not claim arbitrary repository/observability integration in v1.

## 5. Required issue-panel states

| State | Required content |
|---|---|
| Not configured | One clear setup action |
| Agent offline | Reachability failure, last successful check and remedy |
| Ready | Assign / load sample affordance |
| Running | Role status, latest event and elapsed time |
| Partial | Which role failed, what evidence remains and impact on confidence |
| Conflict | Conflicting findings side by side with sources |
| Proposal blocked | Exact failed gate (unsupported diagnosis, failed assessor, missing procedure or blocking prerequisite) |
| Awaiting user input | Proposal, prerequisites, challenge and typed command; no panel approve button |
| Done | Final diagnosis, simulated outcome, verification and audit timeline |
| Failed / canceled | Reason, evidence retained and how to create a new task |

## 6. Production installation and privacy checklist

- [ ] App deployed to Forge production environment.
- [ ] Installation / distribution link tested on a second Jira site.
- [ ] A user who is not an app contributor can assign and complete the agent flow.
- [ ] Rovo visibility and the agent connector behavior are checked on the exact judge-like site.
- [ ] Scopes match real API calls; no system token scope in v1.
- [ ] Every task and stored artifact is owner-scoped.
- [ ] App-user token reads respect user permissions.
- [ ] No credentials or internal secrets appear in the repository, screenshots or video.
- [ ] Service hosting is available and monitored for the published judging window.

## 7. Hosting and operations

If an external Go service is used, keep it available through the Codegeist judging window. Validate cold start, SSE through any reverse proxy, durable storage and restart recovery. Use an uptime monitor with a human alert. Do not deploy new features after submission; outage fixes require a documented rollback path. Keep a private operator runbook outside the public repository.

## 8. Draft setup instructions for Devpost

1. Install Quorum using the installation link.
2. Open Quorum setup and confirm the connection test succeeds.
3. Load the sample incident.
4. Open the issue and assign it to Quorum.
5. Review the source-linked findings and proposal eligibility.
6. In the same Rovo Chat conversation, send the displayed acknowledgement and approval command if all gates permit it.
7. Review the simulated result and audit record; reset the sample to repeat.

Troubleshooting must cover agent unavailable, Rovo not visible, missing attachments, insufficient issue permissions, expired approval challenge and reset failure.

## 9. Privacy copy

Suggested plain-language copy:

> Quorum retrieves Jira data using the permissions of the person who invoked it. Investigation conversations and task state are scoped to that user and installation. Quorum does not use an app-wide system identity to read issues. The sample remediation changes simulated data only; it does not execute actions against your infrastructure.

## 10. Clean-install rehearsal

A person unfamiliar with the project must complete the flow on a fresh site using only the setup instructions. Run twice with a non-contributor account. Every point of confusion becomes a code, copy or documentation fix. Do not mark the rehearsal passed until evidence is recorded in `STATUS.md`.
