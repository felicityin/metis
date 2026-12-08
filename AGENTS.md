# Project Collaboration Rules

## Documentation and Work Packages

- When starting a work package, open its milestone task from the [implementation plan index](docs/plans.md) and confirm the work package and acceptance IDs. Consult the applicable versions of the main and specialized specifications in `docs/design/` as needed.
- For protocol or cross-component contract changes, update the owning design specification and applicable machine-readable specifications. For changes to reusable procedures, update the relevant scenario in the [user guides](README.md#documentation).
- Keep one current evidence entry per acceptance property under its owning work package in the milestone’s Acceptance Evidence section. Update it when acceptance first passes, the result changes, or the reproduction procedure, inputs, or expected results change materially. Link shared evidence from related tasks. Record check results from routine fixes, behavior-preserving changes, and reruns in tests, CI, or the PR record. Use `todo`, `in_progress`, `done`, and `blocked` in task and gate rows. Update the affected index links and state the dependency and release condition for each blocker.
- When validating a target network or actual deployment, update the applicable gate in the [release plan](docs/release.md). For the formal legacy cutover, update the [cutover plan](docs/legacy-cutover.md). Record on-site evidence and go-live actions based on the actual results.

## Coding and Abstraction

- Aim for the best implementation for current requirements. Refactor or rewrite as extensively as needed. Breaking changes are allowed. Replace obsolete interfaces and implementations directly and update their callers and documentation together. Replace in place without adding migration paths or version bumps. Avoid compatibility work solely to preserve unfinished approaches.
- Use the standard library and established third-party libraries whenever possible. Reimplement existing capabilities only for a specific reason.
- For new or modified literals with domain meaning, first reuse an equivalent definition from the owning module or its dependencies. If none exists and the meaning recurs, define a named constant at the narrowest shared scope in the owning module and use it for the equivalent occurrences touched by the change. Include the purpose and any necessary units in the name. Name distinct concepts separately even when they share a value. Keep ordinary counts, indices, and independent test expectations as readable literals.
- Keep each operation in one function unless its logic can be composed or reused.
- Inline one-off helper logic at the call site. Extract it only for reuse, to encapsulate a genuinely complex boundary, or when a clear name improves the caller's interface.
- Validate unknown values once at the boundary where they enter. Rely on the trust model, constructors, and internal types for guarantees they already provide.
- Avoid `any` where possible. Use concrete types or narrow interfaces that express the capabilities required.

## Finding Issues and Scoping Fixes

Report every issue that actually exists in the project, including rare cases reachable in supported use. Apply the rules below when choosing fixes. Investigate issues across the full supported scope and report correct behavior as correct. Report only genuine findings.

- Unless the project specifies otherwise, assume the operator is a collaborator working on their own machine. Validate at the actual operating boundary and keep defenses proportionate.
- Add a hash, checksum, or fingerprint only if it replaces a materially more expensive operation and its result determines what happens next.
- Reserve feature flags, migration frameworks, compatibility layers, and wrappers for cases that occur in this project.
- Include uncommon encodings, symlink races, and millisecond-scale races only when supported use can reach them. Demonstrate practical reachability for any such case.
- Before adding complexity for speculative or extremely unlikely races or security edge cases, explain the concrete failure mode, its likelihood, and the cost of the added complexity. Obtain the user's approval before expanding scope for those cases.
- Make judgments directly. Avoid substituting scorecards or checklists for judgment and repeating verification of settled questions.
- Follow any security, migration, validation, or review requirements explicitly imposed by the user, project rules, or higher-priority instructions. Apply protocol-mandated hash authentication, security invariants, and release gates as designed.

## Decisions and Checks

- If several approaches are reasonable, choose one and state the trade-off. Ask only when the choice has materially different consequences or is hard to reverse. Record details that can wait and continue.
- Before running a check, identify the concrete failure it could detect and how a failure would change the next action. Run the check only when both are clear.
- Select checks for the specific change. Once a check passes, proceed with delivery unless new changes, failures, or open questions warrant rerunning it.

## Risk-Driven Verification

Verification must produce sufficient, credible, reproducible evidence that the implementation satisfies protocol correctness and security requirements under explicit trust assumptions and a defined threat model.

### Selecting Verification Methods

Choose methods based on the property and failure mode. No method has universal priority, including E2E testing.

| Verification Target | Methods to Consider First |
| --- | --- |
| Local logic and algorithms | Unit Testing |
| Protocol invariants and conservation of funds | Property-based Testing, Invariant Testing |
| Protocol specifications and state transitions | Specification-based Testing |
| EVM compatibility and cross-client consistency | Differential Testing |
| Consensus safety and liveness | Model Checking, Formal Verification |
| Cryptographic algorithms | Test Vectors, Differential Testing, Formal Verification |
| Untrusted inputs and exceptional cases | Fuzz Testing |
| Distributed system fault tolerance | Fault Injection, Network Simulation |
| Cross-component and cross-chain interactions | Integration Testing, E2E Testing |
| ZK circuit correctness | Constraint Analysis, Soundness Analysis |
| Effectiveness of the verification suite | Mutation Testing |

### Mandatory Requirements

1. **Correctness First** — Before implementation, use the versioned design to identify the applicable protocol specifications, invariants, security properties, and trust assumptions. Base the verification strategy on them.
2. **Risk-Driven** — Prioritize failure modes that could cause consensus forks, loss of assets, inconsistent state, authorization failures, or violations of protocol security. Verify the critical paths affected by the change, including accounting and withdrawals, authorization and upgrades, consensus and rewards, deterministic execution, cryptographic commitments and proofs, bridge messages, and finality.
3. **Direct Verification** — Verify each property at the smallest sufficient scope where it is directly observable. Establish low-level security properties with direct evidence.
4. **Adversarial Verification** — Cover normal operation and the relevant adversarial cases in the threat model, including malicious inputs, boundary conditions, replay, reentrancy, concurrency, network failures, node failures, and other adversarial scenarios.
5. **Independent Verification** — Derive expected results from the protocol specification, independent test vectors, or an independent implementation whenever possible. Correctness needs evidence independent of the logic under test.
6. **Complementary Verification** — Add the necessary integration and E2E tests for work spanning components, trust boundaries, or the full protocol lifecycle. Verify critical properties directly as well.
7. **Verification Integrity** — Keep tests, acceptance criteria, protocol constraints, and mandatory verification gates intact when pursuing passing results or shorter CI times.
8. **Evidence-Based Completion** — At delivery, report the checks, actual results, unverified properties, and residual risks for each target property. Provide the inputs, commands, artifacts, and expected results needed to reproduce verification independently, using the acceptance evidence rules below. A separate test report is unnecessary. Pass counts, coverage, and successful E2E runs are insufficient on their own.

### Applying Verification to Changes

- Identify which failure modes the existing evidence can detect. Reuse sufficient checks. Close gaps by extending cases, adding tests, or selecting a better-suited method. Retain independent evidence or complementary checks when they add coverage for the same property. Preserve meaningful boundaries and regression inputs when combining equivalent cases.
- For fixes, reproduce the observable failure with its triggering conditions when possible, then verify the fix under those same conditions. For refactors, run existing checks for the affected behavior and invariants. For new or changed interfaces, cover the promised success behavior and failure modes.
- Use static checks as needed for formatting, comment, or wording changes. If a documentation change affects a protocol contract, acceptance criteria, or reproduction steps, check the corresponding implementation, gate, or command.
- In PRs, run the checks needed to decide whether the change can merge. Use scheduled or release jobs for additional stress and load testing, long fuzz runs, or invariant exploration.

### Designing and Maintaining Test Cases

- Use the smallest maintainable test suite that prevents regressions. Choose tests for the properties they verify, regardless of test counts, assertion counts, or coverage percentages. Honor any additional verification explicitly requested by the user.
- Assert observable behavior or the target property. Use stable inputs and avoid fixed sleeps. For randomized checks and fault injection, keep the inputs, seed, or event sequence needed to reproduce failures.
- In Node.js and TypeScript, test the module's contract with its callers. When mocking, preserve the interaction being verified. Snapshots should distinguish contract violations from incidental output changes.
- In Go, use table-driven tests for behavioral examples with shared assertions. When fuzzing reveals an input that needs ongoing coverage, retain it in the regression corpus.
- In Solidity, cover precision and rounding boundaries that affect funds in accounting tests. Check state properties spanning multiple calls over the relevant operation sequences.

## Maintaining Tests and Test Vectors

1. Test vectors may evolve. During development before a formal release, migrate, modify, or regenerate vectors as needed. Intermediate implementation stages require no backward compatibility solely for their own sake.
2. Deliver each implementation task with the code changes, updates to existing tests, tests for new behavior, vector updates, and regression testing. Complete test maintenance within the same task.
3. Preserve test intent. Refactor existing tests or adjust inputs and expected results as needed, while retaining the original intent and every assertion that still applies.

## Acceptance Evidence and Delivery

- Keep acceptance evidence concise. Retain the versions, reproduction commands, protocol inputs and results, artifact references, and pending gates that support the conclusion.
- Keep host runtime details out of acceptance evidence, including hostnames, usernames, local absolute paths, OS and hardware information, processes, environment variables, ports, and host logs. Use repository-relative paths in commands and artifact references. If the protocol explicitly requires real performance or fault testing, retain the acceptance results with host details omitted.
- Lead with the strongest verified results and use the project's established style. Group caveats in one section, such as `Limitations`, and place all qualifying notes there.
- Keep interim errors, discarded approaches, course corrections, and explanations of omitted work out of deliverables. Honor explicit requests to omit a topic.
- Omit AI attribution such as `Generated by` and `Co-authored-by`. Start directly with the content and use plain transitions.
- Report actual unresolved issues, failed acceptance checks, and applicable gates. Keep process noise out of the deliverable.
