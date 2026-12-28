# Writing a cookbook guide

Write for someone in the middle of a deployment. They should be able to identify their case and apply a fix without expanding the example.

## Give each detail one home

Use **Problem → Solutions → Example** as a starting point.

- **Problem:** show the error or unexpected outcome, explain its cause and point out the observation that changes the advice. For `1048576 bytes`, the rejected object's name tells the reader whether to fix the release record or an application Secret.
- **Solutions:** give each viable option its own heading. Start with a simple Helm-only fix if one applies. When Nelm offers a distinct solution, show it on an existing deployment. Put the failed Helm command next to its Nelm equivalent, not inside the lab.
- **Example:** put the self-contained reproduction under a descriptive expandable heading. Demonstrate the result rather than repeating the explanation.

Address the reader directly. Write “Check the Secret name” rather than “We ran into this problem.” Leave out affiliation statements, development stories and sales pitches. Let headings and commands carry the progression. Cut transitions like “Now choose one of the following options.”

## Make each solution actionable

Show how to carry out the advice. Instead of “Check the chart for unnecessary files,” give the command to list the package contents and a concrete `.helmignore` rule. Explain a common dead end where the reader might try it: deleting a previous revision won't shrink the new one.

Explain what the solution does, what happens automatically and what the reader must change. Then state the trade-off. Put compatibility constraints **before** the affected commands, outside the collapsed example. Say why they matter and what to do instead. Reserve warnings for risks that change the reader's next action.

Base Helm examples and comparisons on the latest stable Helm 4. Test older releases separately only when the distinction matters. State a necessary capability once. Use a major version only when it matters. Don't name minor or patch releases or release channels, or imply that every build in a major supports a feature.

## Show the command, then its result

- Use Bash, the current Kubernetes context and a short literal namespace. Keep the chart path, release name and namespace consistent across the solution and the example unless the scenario requires a change.
- Introduce each block with a short description. Separate distinct steps in long blocks with blank lines, especially when creating files. Omit default settings, context flags, setup variables and shell guards.
- Show actual results immediately after the command. Put `Output:` on its own line before a `text` block, or `Output (abbreviated):` for an excerpt. Never include credentials, private values or Secret contents.
- Explain what a measurement represents when it affects the diagnosis. Rendered YAML size is not stored release size. Omit the measurement unless it helps explain the difference or choose a fix.

## Keep test coverage in the test

Follow one path from failure to resolution. Keep a step only if it teaches something: deploying a smaller revision can demonstrate that storage is selected per revision. Checking every live payload after a failed upgrade belongs in the automated test. Prefer a direct lookup by name over selectors and custom columns when a reader needs to inspect one object.

Use the same files for the reader and the test. Run cluster tests on a disposable cluster with an isolated kubeconfig. Check the specific failure, the working case and the resulting state. See [Editing the cookbook](../../scripts/docgen/README.md) for generation and checks.

## Before review

- Can the reader solve the problem without expanding the example?
- Does each paragraph add something the reader needs?
- Does each recommendation show how to act on it?
- Are limitations accurate, proportionate and visible before they matter?
- Can you remove a command, flag or explanation without losing useful information?
- Does every step of the reproduction teach something?
- Have you verified the commands and outputs on the generated page?
