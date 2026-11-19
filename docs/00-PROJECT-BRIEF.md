# 00. Project brief

**Product:** Quorum  
**Tagline:** Evidence before action.  
**Competition:** Atlassian Codegeist 2026  
**Target category:** Apps for Software Teams  
**Primary bonus target:** Best Agents (`rovo:agentConnector`)  
**Specification revision:** 19 November 2026

## 1. Product statement

**Quorum is a Jira-native incident investigation agent.** When assigned an incident, it retrieves the evidence the invoking user is allowed to access, runs independent diagnostic specialists in parallel, reconciles their findings, and checks whether a documented recovery procedure is applicable. It can propose a simulated remediation only when the diagnosis and recovery gates pass. A named human must explicitly authorize the one-use action.

The product's name describes its diagnostic rule: a hypothesis is **supported** only when both independent diagnostic specialists corroborate it and neither reports a contradiction. The runbook assessor is a separate recovery role and never votes on the cause.

## 2. Target user and pain

- **Primary user:** on-call engineer or incident commander using Jira to coordinate an incident.
- **Pain:** service-health signals, error logs, issue context and recovery instructions are separated. Responders manually correlate them while under time pressure, and a single plausible signal can be mistaken for sufficient evidence.
- **Desired outcome:** a concise, source-linked diagnosis; visible conflicts and unknowns; an explicit recovery-readiness result; and a human-controlled simulated action.

Quorum does not replace an incident-management platform or claim to observe production by itself. It evaluates Jira context and attached / linked evidence through permission-aware adapters.

## 3. Default sample incident

`CHECKOUT-142`: checkout API error rate rises shortly after deployment `release-2.8.1`.

| Role | Input | Expected finding |
|---|---|---|
| Telemetry specialist | `metrics.csv` | Error rate and p95 latency rise after the deployment time; reports baseline, post-window, sample sizes and onset |
| Log specialist | `logs.jsonl` | A database-connection-timeout signature appears after deployment and becomes a significant share of errors |
| Runbook assessor | `runbook.md` and `checks.json` | Finds an applicable rollback procedure, validates its blocking prerequisites and lists post-action verification; does not vote on cause |

### Scenario A — full investigation and controlled simulation

Telemetry and Logs independently support the hypothesis **"deployment-associated regression"** and neither contradicts it. The diagnosis is `supported` (not confirmed). The runbook assessor finds an applicable procedure. The blocking database-compatibility prerequisite is evidenced as satisfied in the fixture. One advisory prerequisite — notifying the database owner — is unknown. Quorum displays it, requires an explicit acknowledgement in the Rovo agent conversation, then accepts a typed approval bound to the exact proposal. The executor changes only the sample environment and records simulated verification.

### Scenario B — recovery assessment failure

Telemetry and Logs still support the diagnosis. The runbook assessor is fault-injected to fail. Quorum retains and displays the diagnostic evidence but refuses to construct a remediation proposal because no applicable recovery procedure has been verified.

### Additional test scenarios

- A diagnostic specialist fails: diagnosis is capped at `plausible`; remediation is not permitted.
- The diagnostic specialists disagree: diagnosis is `plausible` with an explicit conflict; remediation is not permitted.
- A blocking precondition is unknown or unsatisfied: remediation is refused; an acknowledgement cannot override it.

## 4. Core product loop

1. A user assigns a Jira incident to Quorum.
2. Forge routes the request to the externally hosted A2A service.
3. Quorum verifies the FIT and resolves the authenticated user.
4. The service retrieves the incident and attachments using that user's app token.
5. Telemetry and Logs run concurrently; the Runbook Assessor evaluates recovery separately.
6. The deterministic evidence engine validates provenance and computes diagnostic support.
7. A proposal is created only if diagnosis is `supported`, the procedure is applicable, and all blocking prerequisites are satisfied.
8. The user acknowledges any unknown advisory prerequisites and approves / rejects using a typed response in the same Rovo Chat context.
9. The simulated executor updates sample state and emits a final task result and audit record.

## 5. What judges should be able to see

- Real Jira assignment to a Forge-registered remote agent.
- A2A 1.0 / JSON-RPC task lifecycle and SSE progress (polling is the documented fallback).
- Two diagnostic specialists producing distinct, source-linked findings.
- A separate recovery assessment with blocking and advisory preconditions.
- A deterministic rule that refuses unsafe proposals.
- An explicit human approval bound to user, task, proposal and expiry.
- A fresh-install flow that creates actual Jira issues and attachments, plus a non-fixture path for user-provided data.

## 6. Codegeist positioning

**"A Jira-native incident investigator that shows what the evidence supports, what remains unknown, and whether the documented recovery path is actually applicable — before a human authorizes a simulated action."**

The target bonus is Best Agents because the app uses `rovo:agentConnector`. Confirm the current official rules and bonus definitions before submission. Do not treat bonus eligibility as a guaranteed award.

## 7. Competition reality and honest differentiation

AI-assisted incident response is an established and competitive area. Quorum must not claim that AI incident response is new. Its specific wedge is the combination of:

- Jira's remote-agent entry point and A2A task lifecycle;
- two deterministic, independently attributable diagnostic analyses;
- a separate recovery-assessment role;
- explicit `supported` / `plausible` / `unknown` handling;
- provenance and conflicts visible to the user;
- a strict, permission-aware, human approval boundary.

The innovation claim is the integrated workflow and its safety properties, not the existence of agents, incident automation or log analysis individually.

## 8. Non-goals for v1

- No real production telemetry connection by default.
- No unrestricted infrastructure access or real rollback / deployment.
- No LLM that creates or changes evidence.
- No public agent marketplace or visual workflow builder.
- No more than one incident class.
- No separately deployed specialist services.
- No MCP or Teamwork Graph dependency in the critical path.
- No Confluence dependency for the default sample; an attached `runbook.md` is sufficient.

## 9. Claims to avoid

- "Root cause confirmed" — use "evidence supports".
- "Rollback is safe" — report evidence levels and known limitations.
- "Rollback tested" — only when a linked test record proves it.
- "Three autonomous agents on separate machines" — they are three analytical roles in one Go service.
- "Quorum monitors production" — the default demo uses labelled sample data and simulated state.
- Any measured accuracy, time saving or win probability without measured evidence.
- "No human intervention" — human approval is a defining control.

## 10. Dates and submission

| Milestone | Date |
|---|---|
| G0 final decision | Sunday 22 November 2026 |
| Internal complete-submission target | Sunday 20 December 2026 |
| Official deadline | Tuesday 22 December 2026, 12:00 PM Pacific = Wednesday 23 December 2026, 1:30 AM IST |
| Judging window | 5 January–3 February 2027 (verify official schedule before submission) |

A public Go service must remain available through the judging window if the final architecture requires one. The final hosting decision is ADR-005 and must be proven, not assumed.
