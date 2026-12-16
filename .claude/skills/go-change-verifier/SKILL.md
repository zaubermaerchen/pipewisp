---
name: go-change-verifier
description: Verify a working tree, staged changes, commit range or PR against pipewisp acceptance criteria and report the evidence.
---

# Go change verification

Establish which revision or diff is under review, including relevant staged, unstaged and new files. Compare the actual deliverables with the requested behavior, docs/SPEC.md and the applicable checks in AGENTS.md.

- Match each acceptance criterion to observable evidence. Check formatting without rewriting files. Include staged changes in whitespace checks when applicable.
- Include race testing for signals, process lifecycle, shared state and merge readiness. For affected build tags, prefer native tests or cross-compile packages and test binaries in a temporary directory. Distinguish compilation from execution.
- For PRs, check the latest head and link failing jobs. For merge readiness, wait for required checks and confirm the head still matches the verified revision.

Continue independent checks after failures. Correct invocation or environment problems and retry. During implementation, repair in-scope defects and recheck the final diff. For verification alone, preserve the reviewed files and report reproducible findings.

State what passed, failed or remains unverified and why. Claim merge readiness only when required local and CI checks pass and review requirements are satisfied.
