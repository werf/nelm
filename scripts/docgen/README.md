# Editing the cookbook

Read the [cookbook style guide](../../docs-src/cookbook/STYLE.md) before drafting or reviewing a recipe.

Use Node.js 26, npm and Task. From the repository root, edit `docs-src/cookbook/<id>/index.en.mdoc`, not the generated `cookbook/<id>/README.md`. The directory name is the stable ID. `problem.json` supplies the symptom and topics for the index.

Use a single `# Title` at the start, ordinary Markdown and HTTPS links. Write each Markdoc directive on its own line. Fenced code stays literal. The [first recipe](../../docs-src/cookbook/helm-release-size-limit/index.en.mdoc) shows a GitHub alert, collapsible details and executable examples.

- `{% example src="./examples/inspect.sh" /%}` embeds a shell script. Run that same file in the scenario test.
- `{% chart src="./examples/chart" /%}` generates quoted shell heredocs from the chart files.
- `{% partial file="steps.mdoc" /%}` includes local Markdoc relative to the file containing the directive. Keep includes inside the recipe. No symlinks, parent traversal or dynamic expressions.

Run `task cookbook:generate`, then `task cookbook:check`. Both install the locked generator dependencies locally. Commit the sources and both generated Markdown files together. The check runs the generator tests and rejects stale output without updating it.

Review the example scripts before running a scenario from a trusted checkout. All scenarios require Go, Bash and the latest stable Helm 4. Compare `helm version --short` with the [upstream releases](https://github.com/helm/helm/releases) before testing. The runner checks the major version only; record the exact version from the log with the test results. Each command checks the generated pages, builds Nelm and runs the corresponding `tests/test.sh` with that binary on PATH.

The [chart exclusion lab](../../cookbook/helmignore-chart-yaml-missing/README.md) needs `tar` with gzip support and runs without a cluster:

```sh
task cookbook:test problem=helmignore-chart-yaml-missing
```

The [release size](../../cookbook/helm-release-size-limit/README.md), [ownership transfer](../../cookbook/helm-upgrade-after-take-ownership/README.md) and [uninstall](../../cookbook/helm-uninstall-cascade-orphan/README.md) labs also need Docker, kind and kubectl:

```sh
task cookbook:test problem=helm-release-size-limit
task cookbook:test problem=helm-upgrade-after-take-ownership
task cookbook:test problem=helm-uninstall-cascade-orphan
```

The shared [kind runner](kind-lab.sh) creates an isolated cluster and kubeconfig for each run and deletes the cluster on exit. Set `KIND_NODE_IMAGE` to select the node image. The runner finds the generated setup block by its opening `mkdir -p <chart>` command, executes it in a temporary directory and compares the resulting chart with its source. Other examples may precede it. Register new scenario IDs in the `cookbook:test` allowlist in `Taskfile.dist.yaml`. Only the static check runs in the pull request workflow.
