# 07. Demo and submission

## 1. Story

**Problem:** during an incident, responders must correlate service metrics, logs and recovery instructions across disconnected tools.  
**Product:** Quorum performs two independent diagnostic analyses, checks a recovery procedure separately, exposes uncertainty and requires authenticated human approval before a simulated action.  
**Audience:** on-call engineers and incident commanders who coordinate incidents in Jira.

## 2. Video outline — target 4:40 (must remain below 5:00)

| Time | Screen / action | Narration |
|---|---|---|
| 0:00–0:25 | Open `CHECKOUT-142`; show elevated checkout errors | "An incident arrives. Metrics, logs and recovery instructions need to be correlated before anyone acts." |
| 0:25–0:50 | Assign Quorum; show Jira's remote-agent task start | "Quorum is a Jira remote agent. It starts a tracked investigation and streams progress." |
| 0:50–1:55 | Show Telemetry and Logs working in parallel; Runbook Assessor checks recovery | "Two specialists diagnose from different evidence. A separate assessor checks whether a recovery procedure applies; it does not vote on cause." |
| 1:55–2:40 | Show source-linked evidence, diagnosis `supported`, and prerequisite table | "The evidence supports a deployment-associated regression. The database compatibility gate is evidenced. Not every detail is known." |
| 2:40–3:25 | Show advisory unknown, acknowledgement command, then exact approval command in Rovo Chat | "The database-owner notification is advisory and unknown. I acknowledge that uncertainty and approve this exact proposal. The approval is tied to this user, task and proposal." |
| 3:25–3:55 | Show simulated executor and before/after sample state | "The action is simulated. Quorum records the outcome and verification; it does not touch production infrastructure." |
| 3:55–4:25 | Reset; inject Runbook Assessor failure; run Scenario B | "Now the recovery check fails. The diagnosis remains visible, but Quorum refuses to construct a remediation proposal." |
| 4:25–4:40 | Show architecture / installation path | "Forge registers the remote A2A agent; a Go service orchestrates the evidence and safety gates. Install it and try your own incident files." |

Do not stage fake results as live. The screen must show the actual implementation. If the demo exceeds 4:50, shorten the live specialist animation before cutting the safety explanation.

## 3. Recording checklist `[HUMAN]`

- Fresh / reset sample state.
- Production installation and known-good service health.
- Rovo chat visible and authenticated as the intended approver.
- Readable screen zoom; notifications hidden.
- No tokens, secrets, private URLs or unrelated customer data visible.
- Rehearse at least three times; retain a backup take.
- Public YouTube video; test the link in a private window; verify final duration under 5:00.

## 4. Devpost write-up structure

1. **Inspiration:** name the on-call user and the cost of acting on incomplete evidence.
2. **What it does:** two diagnostic specialists, a separate recovery assessor, source-linked evidence, blocking/advisory prerequisites and a human-gated simulated action.
3. **How it was built:** Forge `rovo:agentConnector`, A2A 1.0 JSON-RPC, Go orchestration, SSE / `GetTask`, durable task state, evidence validator and approval challenge.
4. **Challenges:** permission-aware context retrieval, protocol reconnection, honest uncertainty and fresh-install reliability.
5. **Accomplishments:** only list features proven by the submitted build and tests.
6. **What we learned / next:** better recovery evidence, more input adapters, optional graph integrations after v1.
7. **Built with:** Forge, Jira, Go, TypeScript, SQLite / selected store; include Confluence only if it is genuinely used.
8. **Links:** video, repository, installation, setup instructions and screenshots.

## 5. Claims and wording

Use "evidence supports a deployment-associated regression", not "root cause confirmed". Say "simulated rollback", not "rollback executed". Do not call a recovery procedure tested unless a linked test record demonstrates it. Do not claim three separate agents or production telemetry integration unless the code really has those capabilities.

## 6. Final checklist

- [ ] Category: Apps for Software Teams.
- [ ] Current official rules / bonus requirements re-checked.
- [ ] Production install link works for a non-contributor on a fresh site.
- [ ] Setup instructions are complete and independently tested.
- [ ] Video public, valid and under 5:00.
- [ ] Screenshots show actual app states.
- [ ] Write-up only claims implemented and tested behavior.
- [ ] Public repository / license decision accepted by human; no secrets.
- [ ] Service uptime monitoring and restart plan active.
- [ ] Best Agents bonus eligibility re-checked against current rules.
- [ ] Submitted by the internal target of 20 Dec 2026; confirmation saved.
- [ ] `submission` tag points at the exact submitted commit.
