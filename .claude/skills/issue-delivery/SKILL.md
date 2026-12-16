---
name: issue-delivery
description: Assess an issue or deliver it through the requested milestone, including implementation, Draft PR, or review follow-up.
---

# Issue delivery

Use the issue, current behavior and repository contract to determine the desired outcome, deliverables and observable acceptance criteria. Follow AGENTS.md. Choose the evidence and tools that fit the issue. Specialist skills are optional.

## What counts as done

- **Assessment** — Establish the affected path, compatibility constraints, examples of success and failure, and any unresolved decision that changes the outcome. For assessment alone, deliver a readiness judgment with supporting evidence.
- **Implementation** — Deliver a focused change with tests and any affected documentation. Show that the tests distinguish the new behavior from the old. For concurrent behavior, synchronize on observable state and clean up resources on failure. Verify the integrated diff using the checks in AGENTS.md.
- **Draft PR** — Link the issue, describe the change and include verification evidence and limitations. Check CI for the published revision. If a local check is unavailable, identify an equivalent CI result or explain the gap.
- **Review follow-up** — Check inline threads and review summaries against the current diff. Fix applicable findings, verify again and follow AGENTS.md for replies and resolution. Explain disagreements with evidence.

Continue through the requested milestone without intermediate sign-offs. Diagnose failures, correct in-scope errors and repeat affected checks. If blocked, finish independent work and identify the smallest remaining decision or dependency. Respect the authorization given for issue edits, publication, messages, PR state changes and merge. A Draft PR request ends before promotion or merge.
