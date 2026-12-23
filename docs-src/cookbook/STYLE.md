# Writing a cookbook guide

Write for someone in the middle of a deployment. They should be able to identify their case, decide what to do and check the result without running the example lab.

## Start with the problem the reader sees

Use the error or the unexpected outcome in the title. Keep searchable details such as an object name, flag or error code. Show the observation that changes the advice early.

For example, `1048576 bytes` can mean that one application Secret is too large or that Helm can't store the release revision. The **name of the rejected object** tells the reader which fix to try. The size of a synthetic chart doesn't.

## Help the reader choose a fix

- Start with the smallest change that addresses the cause. Give a concrete example and explain how to verify it. If two approaches differ in what the reader will have to operate, say so.
- Explain a common dead end when the reason helps the reader decide. “Deleting revision 1 won't shrink revision 2” is more useful than “Don't delete old Secrets.”
- Name the prerequisite that matters, such as support for multipart storage. Use a major version at most. Don't imply that every build in a major supports a feature. Link to the feature or release information when the reader needs to check.
- Put safety conditions **before** the action. Explain what still works, what needs a different workflow and why. Keep consequences concrete. If a reader can lose data or leave resources running, say so even when the lab is collapsed.

Address the reader directly. Write “Check the Secret name” rather than “We ran into this problem.” Leave out affiliation statements, the development story and sales pitches. Include implementation details only when they explain a decision. A guide can be useful without recommending Nelm.

## Keep the reproduction optional

Put fixtures, synthetic inputs and the full command sequence under a descriptive expandable heading. Say what the example proves, where to run it and what to discard. For cluster operations, require a disposable cluster, explicit context and fresh namespace. Show when to stop, what state to expect and how to clean up each path.

Use the same files for the reader and the test. Verify the specific failure, the working case and the resulting objects or release history. Keep credentials, values and Secret contents out of example output. See [Editing the cookbook](../../scripts/docgen/README.md) for the source format, generation and checks.
