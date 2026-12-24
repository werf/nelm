# Writing a cookbook guide

Write for someone in the middle of a deployment. They should be able to identify their case and choose a fix without running the example lab.

## Structure the guide around the fix

Use **Problem → Solutions → Example** as a starting point. Keep the diagnosis short. Give each viable solution its own heading and explain when to choose it. If a small Helm-only change solves the problem, put it first. When Nelm offers a distinct solution, show how to use it on an existing deployment and explain the trade-off. Don't force a product comparison where it adds nothing.

Keep the commands a reader needs for their own deployment visible in the solution. For example, show the failed Helm command next to its Nelm equivalent. Reserve the expandable example for readers who want to reproduce the failure from scratch.

## Start with the problem the reader sees

Use the error or the unexpected outcome in the title. Keep searchable details such as an object name, flag or error code. Show the observation that changes the advice early.

For example, `1048576 bytes` can mean that one application Secret is too large or that Helm can't store the release revision. The **name of the rejected object** tells the reader which fix to try. SQL can help with the release record, but not with the application Secret.

## Help the reader choose a fix

- Start with the smallest change that addresses the cause. If alternatives differ in what the reader will have to operate, say so.
- Explain a common dead end when the reason helps the reader decide. “Deleting revision 1 won't shrink revision 2” is more useful than “Don't delete old Secrets.”
- Name the capability the reader needs. Mention a product major only when it matters. Don't name minor or patch releases or release channels, or imply that every build in a major supports a feature.
- Keep warnings for consequences that change the reader's next action. Give the reason and the safe alternative **before** the action. Keep that advice visible outside the lab and don't repeat it as a checklist.

Address the reader directly. Write “Check the Secret name” rather than “We ran into this problem.” Leave out affiliation statements, the development story and sales pitches. Include implementation details only when they explain a decision. A guide can be useful without recommending Nelm.

## Show the command, then its result

Keep the full reproduction under a descriptive expandable heading. Use Bash and the shortest commands that demonstrate the problem.

- Introduce each command block with a short description of what it does. Separate distinct steps in a long block with blank lines, especially when creating several files.
- Use the current Kubernetes context and a short, descriptive namespace such as `release-size` directly in commands. Omit context flags, setup variables, default settings and shell guards.
- Ask for the object by name when you know it. Prefer `kubectl get configmap piece-0 -n release-size` over label selectors and custom output columns. Leave exhaustive checks to the test.
- For command results, put `Output:` on its own line before the `text` block, or `Output (abbreviated):` for an excerpt. Show the real result, including expected errors, immediately after the command. Don't describe test assertions in prose.
- Follow one path from the failure to the fix. Keep alternative exits and extra lifecycle tests out of the walkthrough unless they teach the reader something essential. Show cleanup without narrating routine housekeeping.

Use the same files for the reader and the test. Run cluster tests on a disposable cluster with an isolated kubeconfig. Verify the specific failure, the working case and the resulting objects or release history. Keep credentials, values and Secret contents out of example output. See [Editing the cookbook](../../scripts/docgen/README.md) for generation and checks.
