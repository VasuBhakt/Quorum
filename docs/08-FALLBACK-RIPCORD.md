# 08. Fallback: Ripcord (Rollback Readiness Auditor)

**Trigger:** G0 fails (Fri 20 Nov) per the decision rule in `docs/03`. If the spike passes, do not start this. After G0 passes, no switching.

If triggered: stop Quorum work, record the reason in `docs/STATUS.md`, and follow this document. Everything below is `[PROPOSAL]`.

## 1. Product statement
Before a deployment, know whether you can safely undo it. Ripcord checks a Jira change or deployment issue for a *real* rollback path and says exactly what is missing. It never claims a rollback is tested unless there is a test record.

Category: Apps for Software Teams. Forge-native, no external hosting, no LLM. Positioning is recoverability, not "is this release ready" (a different, crowded job).

## 2. Evidence levels (the core vocabulary)
For every rollback aspect Ripcord reports the highest level it can prove:
1. **Found**: a rollback document or step exists.
2. **Complete**: it has owner, ordered steps, preconditions and post-rollback verification.
3. **Applicable**: it matches this change (service, version, migration).
4. **Tested**: a linked test record shows it was exercised (for example a staging rollback issue or run record).
Verdicts: READY, READY WITH GAPS, NOT READY, UNKNOWN. Never "safe".

## 3. Technical core: reversibility analyzer
Input: a SQL migration script attached to the change issue (judges can attach their own). Optional: a Confluence rollback page linked in the issue.

Static, deterministic classification per statement. Starting rules (extend with tests):
| Statement pattern | Classification |
|---|---|
| `DROP TABLE`, `DROP COLUMN`, `TRUNCATE` | **irreversible** unless backup evidence is linked |
| `DELETE` without `WHERE`; bulk `UPDATE` overwriting data | **lossy** unless backup evidence is linked |
| `ALTER COLUMN ... TYPE` narrowing or lossy conversion | **lossy** |
| `ADD COLUMN ... NOT NULL` without default | **may fail on existing rows**, flag |
| `RENAME` table or column | **reversible** if a matching reverse exists |
| `CREATE INDEX` | Usually structurally removable; assess operational impact and lock / performance risk |
| `CREATE TABLE`, `ADD COLUMN` nullable | Structurally removable only if no dependent data / writes make the reverse destructive; require data-impact assessment |
| `ADD COLUMN` with default / backfill | May be lossy or expensive to reverse; require a specific reversal and evidence review |
| `CREATE TABLE`, `ADD COLUMN` nullable | Structurally removable only if no dependent data / writes make the reverse destructive; require data-impact assessment |
| `ADD COLUMN` with default / backfill | May be lossy or expensive to reverse; require a specific reversal and evidence review |
| No down/revert section present | flag "no declared reversal" |

Outputs: a per-statement table with line numbers, the **first potentially destructive boundary**, required evidence (backup, restore test, owner), and whether a declared down-migration reverses each non-trivial change. Do not claim static SQL text alone proves operational reversibility or data safety.

Dialect: support one SQL dialect first (choose PostgreSQL or MySQL; record in DECISIONS). Parse with careful line/statement splitting and keyword rules; do not claim full SQL parsing.

## 4. Product loop
1. Select a change issue (Jira issue panel).
2. Read attached migration script(s) and the linked rollback page.
3. Run the reversibility analyzer and the rollback-document checks (owner, steps, preconditions, verification, applicability, test record).
4. Show the verdict with per-finding evidence and source links.
5. Offer to create Jira follow-up tasks for each gap (owner, add backup step, run staging rollback).
6. Optional workflow-validator style warning when a change transitions to "Ready to deploy" with gaps (stretch).

## 5. Judge path
Same principles as `docs/05`: sample change issue loader (real Jira issue, attached SQL, real Confluence rollback page), reset, bring-your-own SQL, clear empty and error states, production install, non-contributor test.

## 6. Tasks (about 3.5 weeks from Sat 21 Nov; submit by Sun 20 Dec)
- [ ] **R-01 Forge app skeleton**: issue panel, config, production deploy, install link, non-contributor test. Done when judge path installs on a fresh site.
- [ ] **R-02 Document model and checks**: rollback page parser (owner, steps, preconditions, verification, applicability); evidence levels. Done when tests cover found/complete/applicable/tested.
- [ ] **R-03 Reversibility analyzer**: statement splitter and classification rules with table-driven tests per rule; point-of-no-return. Done when each rule has positive, negative and edge tests.
- [ ] **R-04 Verdict engine**: combine analyzer and document checks into evidence levels and verdicts; never "safe". Done when verdicts are deterministic and explained.
- [ ] **R-05 Issue panel UI**: verdict, per-finding evidence, sources, empty/error/loading states.
- [ ] **R-06 Follow-up task creation**: create Jira tasks for gaps with links back.
- [ ] **R-07 Sample generator and reset**: real Jira issue, attached SQL, real Confluence page; idempotent reset.
- [ ] **R-08 Bring-your-own SQL path** with typed errors.
- [ ] **R-09 Optional Rovo agent action**: "is this change recoverable?" calling the same engine (Best Agents bonus fit; skip if behind).
- [ ] **R-10 Clean-install rehearsal, ten-run test, video, write-up, submit**, following `docs/05`, `docs/06`, `docs/07` adapted.
Freeze around 14 Dec; submit by 20 Dec.

## 7. Demo script (about 4:30)
Open a deployment change issue; show the attached migration; run Ripcord; reveal the point of no return and the missing "tested" evidence; create follow-up tasks; add a backup record and test link; re-run and show READY WITH GAPS improving; close on honesty: "found is not tested".

## 8. Claims to avoid
No "safe to deploy". No universal reversibility claims. No claim that a runbook proves a rollback works. State supported SQL dialect and limits plainly.
