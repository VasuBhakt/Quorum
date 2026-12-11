# Documentation index

## Reading order

**Before implementation:** `AGENTS.md` → `STATUS.md` → `00-PROJECT-BRIEF.md` → `02-MASTER-PLAN.md` → `03-SPIKE-RUNBOOK.md`.

**While implementing:** use `01-ARCHITECTURE.md` for service boundaries and protocol behavior; `04-SPECIALISTS-AND-EVIDENCE.md` for data contracts and policy; `06-TESTING-AND-VERIFICATION.md` for acceptance tests.

**Before a judge rehearsal:** `SETUP-GUIDE.md` → `05-JUDGE-EXPERIENCE.md` → `07-DEMO-AND-SUBMISSION.md`.

**When a design choice is unclear:** check `09-RISKS-AND-OPEN-QUESTIONS.md`, then record the answer in `DECISIONS.md`. Do not silently resolve open questions in code.

## Source-of-truth hierarchy

1. Current official Atlassian / A2A documentation linked in `REFERENCES.md` for platform contracts.
2. Accepted ADRs in `DECISIONS.md` for Quorum-specific design choices.
3. `01-ARCHITECTURE.md` and `04-SPECIALISTS-AND-EVIDENCE.md` for current design detail.
4. `02-MASTER-PLAN.md` for scope, task order and dates.
5. `STATUS.md` for what has actually been completed.

If official docs change or contradict this pack, stop, capture the new source and update the affected ADR and docs. Do not quietly code around the discrepancy.

## Tags

- `[DOCS]`: stated in an official source linked from `REFERENCES.md`; re-check before relying on it.
- `[DECISION]`: an accepted Quorum decision recorded in the ADR log.
- `[PROPOSAL]`: intended design, still subject to implementation and testing.
- `[OPEN]`: must be resolved by a spike or a human decision.
- `[HUMAN]`: requires the account owner / entrant.

## Document status

All documents are planning artifacts. A task is not complete because a document describes it. Completion requires observable implementation evidence recorded in `STATUS.md`.
