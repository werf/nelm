# Writing a cookbook guide

Write for someone in the middle of a deployment. They should be able to identify their case and choose a fix without running the example lab.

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

- Define variables once and use ordinary quoted expansions like `"$CONTEXT"` and `"$NS"`. Omit default flags, environment overrides and defensive shell expressions. Keep isolation and assertions in the test harness.
- Show a command in one block and its relevant output in a separate `text` block immediately below it. Then show the next command. Use real output, including the expected error. Label excerpts and omit routine logs. Explain what changes the diagnosis, not which substrings the test matches.
- Describe only the state the reader has reached. If paths diverge, make the choice clear before the first command on either path. Show how to remove example resources without narrating routine setup, verification or housekeeping.

Use the same files for the reader and the test. Run cluster tests on a disposable cluster with an isolated kubeconfig. Verify the specific failure, the working case and the resulting objects or release history. Keep credentials, values and Secret contents out of example output. See [Editing the cookbook](../../scripts/docgen/README.md) for generation and checks.
