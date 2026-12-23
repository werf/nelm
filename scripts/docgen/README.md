# Editing the cookbook

Use Node.js 26, npm and Task. From the repository root, edit `docs-src/cookbook/<id>/index.en.mdoc`, not the generated `cookbook/<id>/README.md`. The directory name is the stable ID. `problem.json` supplies the symptom and topics for the index.

Use a single `# Title` at the start, ordinary Markdown and HTTPS links. Write each Markdoc directive on its own line. Fenced code stays literal. The [first recipe](../../docs-src/cookbook/helm-release-size-limit/index.en.mdoc) shows warnings, collapsible details and executable examples.

- `{% example src="./examples/inspect.sh" /%}` embeds a shell script. Run that same file in the scenario test.
- `{% chart src="./examples/demo" /%}` generates quoted shell heredocs from the chart files.
- `{% partial file="steps.mdoc" /%}` includes local Markdoc relative to the file containing the directive. Keep includes inside the recipe. No symlinks, parent traversal or dynamic expressions.

Run `task cookbook:generate`, then `task cookbook:check`. Both install the locked generator dependencies locally. Commit the sources and both generated Markdown files together. The check runs the generator tests and rejects stale output without updating it.

Review the example scripts before running the [release size lab](../../cookbook/helm-release-size-limit/README.md) or the [ownership transfer lab](../../cookbook/helm-upgrade-after-take-ownership/README.md). From a trusted checkout with Go, Bash, Docker, kind, kubectl and Helm 4 installed, run:

```sh
task cookbook:test problem=helm-release-size-limit
task cookbook:test problem=helm-upgrade-after-take-ownership
```

Each command builds Nelm, creates a disposable kind cluster with its own kubeconfig, runs the lab and deletes the cluster on exit. Set `KIND_NODE_IMAGE` to select a kind node image. Only the static check runs in the pull request workflow.
