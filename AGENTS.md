# Repository Guidelines

All rules in this document are requirements — not suggestions. ALWAYS follow them.

Nelm is a Go-based Kubernetes deployment tool, which deploys Helm charts, is compatible with Helm releases, and is an alternative to Helm. Nelm is built on top of a Helm fork and is also used as the deployment engine of [werf](https://github.com/werf/werf).

## Highest-priority rule (MANDATORY)

- NEVER add comments unless they document a non-obvious public API or explain genuinely non-obvious logic. NEVER add comments that restate what the code does, repeat the field/function name, describe obvious error handling, or act as section separators. When in doubt, don't comment.
- ALWAYS use `task` commands for build/test/lint/format — NEVER raw `go build`, `go test`, `go vet`, `go fmt`, or `golangci-lint` directly.
- ALWAYS log through `log.FromContext(ctx)` from `pkg/log`, NEVER through `log.Default`. NEVER use `fmt.Println`, `slog`, or `logrus` directly.
- ALWAYS verify, don't assume — check the actual state before making changes.
- ALWAYS start with the simplest possible solution. If it works, stop. Add complexity only when justified by a concrete, current requirement — NEVER for hypothetical future needs.
- NEVER leave TODOs, stubs, or partial implementations.
- ALWAYS stay within the scope of what was asked. When asked to update a plan — only update the plan, don't change code. When asked to brainstorm/discuss — only discuss, don't write code. When asked to do X — do X and nothing else. NEVER make unsolicited changes.

## Cookbook

Before writing or reviewing a cookbook guide, read [the style guide](docs-src/cookbook/STYLE.md) and [the editing and test instructions](scripts/docgen/README.md). Edit the Markdoc source, regenerate the reader page and check the affected scenario.

## Code style

### Design (MANDATORY)

> The code style rules below are adapted from [CODESTYLE.md](CODESTYLE.md). If you are asked to update code style rules, update CODESTYLE.md first, then regenerate this section to match, using ALWAYS/NEVER/MUST phrasing.

- ALWAYS prefer stupid and simple over abstract and extendable.
- ALWAYS prefer a bit of duplication over complex abstractions.
- ALWAYS prefer clarity over brevity in names.
- ALWAYS minimize interfaces, generics, embedding.
- ALWAYS prefer fewer types. Prefer no types over few. Prefer data types over types with behavior.
- ALWAYS prefer functions over methods. ALWAYS prefer public fields over getters/setters.
- ALWAYS keep everything private/internal as much as possible.
- ALWAYS validate early, validate a lot. ALWAYS keep APIs stupid and minimal.
- NEVER prefer global state. ALWAYS prefer simplicity over micro-optimizations.
- ALWAYS use libraries for complex things instead of reinventing the wheel.
- NEVER add comments unless they document a non-obvious public API or explain genuinely non-obvious logic. NEVER add obvious/redundant comments, NEVER add comments restating what code does. When in doubt, don't comment.

### Conventions (MANDATORY)

> The code style rules below are adapted from [CODESTYLE.md](CODESTYLE.md). If you are asked to update code style rules, update CODESTYLE.md first, then regenerate this section to match, using ALWAYS/NEVER/MUST phrasing.

- All public functions/methods MUST accept `context.Context` as the first parameter.
- All arguments of a public function are required — passing nil not allowed.
- Optional arguments via `<FunctionName>Options` as the last argument. NEVER use functional options.
- Use guard clauses and early returns to keep the happy path unindented.
- Use `samber/lo` helpers: `lo.Filter`, `lo.Find`, `lo.Map`, `lo.Contains`, `lo.Ternary`, `lo.ToPtr`, `lo.Must`, etc.
- Constructors: `New<TypeName>[...]()`. No network/filesystem calls in constructors.
- Interfaces: ALWAYS add `var _ Animal = (*Dog)(nil)` compile-time check.
- Constants: avoid `iota`. Prefix enum constants with type name: `LogLevelDebug LogLevel = "debug"`.
- Errors: ALWAYS wrap with context: `fmt.Errorf("read config: %w", err)`. When returning a non-nil local error (`return err` or `return ..., err`), always wrap it with operation context, even if the callee already wrapped it. Leave predefined errors, direct call returns, and stored errors as-is. Describe what is being done, not what failed. Use `MultiError{}` for aggregation. Panic on programmer errors. Prefer one-line `if err := ...; err != nil`.
- Concurrency: use `Concurrent{}` helper instead of raw mutexes.

### Nelm-specific (MANDATORY)

> The code style rules below are adapted from [CODESTYLE.md](CODESTYLE.md). If you are asked to update code style rules, update CODESTYLE.md first, then regenerate this section to match, using ALWAYS/NEVER/MUST phrasing.

- CLI commands MUST only map flags to `<Action>Options` (`cli.AddFlag`) and call the action. ALWAYS put all logic in the action. Model new commands on `release install`.
- NEVER keep a no-op option as deprecated: remove it.
- NEVER mention CLI flag names (`--set`) in errors, logs or comments under `pkg/`. Say "set values".
- NEVER mention werf concepts in Nelm code, messages or docs (werf, its commands, "env", "service values"). ALWAYS use Nelm terms: extra values, runtime annotations. Data names like `.werf-data` or `werf.io/*` are fine.
- `pkg/helm` is an upstream fork: ALWAYS keep diffs to upstream files minimal, NEVER touch upstream comments, ALWAYS put Nelm code into `*_nelm.go` / `*_nelm_test.go`.
- ALWAYS check `go.mod` for a library before hand-writing a parser, regex or algorithm.
- ALWAYS fix bugs where they live, not with workarounds in consumers. Prefer rejecting odd input to re-plumbing.
- ALWAYS keep comments and key order when rewriting user YAML (`goccy/go-yaml`).
- ALWAYS reason about compatibility per major version only.
- ALWAYS delete what a change leaves unused, in werf and common-go too.
- NEVER add README or doc sections nobody asked for.

### Go standard guidelines (MANDATORY)

Follow [Effective Go](https://go.dev/doc/effective_go) and [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments). Commonly violated rules:

- NEVER use `this`/`self` as receiver names. Use 1-2 letter names, consistent across methods.
- NEVER discard errors with `_`. Indent error flow, not happy path.
- NEVER use dot imports.
- NEVER use named returns or naked returns.

## Commands (MANDATORY)

ALWAYS use these `task` commands. NEVER use raw `go build`, `go test`, `go fmt`, `go vet`, or `golangci-lint` directly. Pass extra args after `--` to forward them to the underlying command (e.g., `task test:unit -- -run TestMyFunc`).

- NEVER `go build` → ALWAYS `task build`. Builds binary to `./bin/`. Accepts `pkg=...`.
- NEVER `go test` → ALWAYS `task test:unit`. Accepts `paths="./pkg/..."`.
- NEVER `go vet` → ALWAYS `task lint:golangci-lint`. golangci-lint includes vet checks. Accepts `paths="./pkg/..."`.
- NEVER `go fmt`/`gofmt` → ALWAYS `task format`. Accepts `paths="./pkg/..."`.
- NEVER `golangci-lint` → ALWAYS `task lint:golangci-lint`. Accepts `paths="./pkg/..."`.
- `task clean` — clean build artifacts.
- `task generate` — run generators (e.g., Markdown TOCs).

## Testing (MANDATORY)

- ALWAYS use `testify` (`assert`, `require`) when writing new tests.
- ALWAYS place tests alongside source files, not in a separate directory.
- Test helpers go in `helpers_test.go`.
- Test fixtures go in `testdata/` subdirectory next to the tests.
- Shared test helpers are in `pkg/test/`.

## Commit/branch/PR naming (MANDATORY)

- ALWAYS read [Commit/branch/PR naming](CONTRIBUTING.md#commitbranchpr-naming) before creating or changing a commit, branch, or PR. ALWAYS follow the formats and use only the commit types listed there.

## PR review guidelines (MANDATORY)

- NEVER add new external dependencies without flagging to the user first.
- NEVER introduce breaking user-facing changes (not API changes) unless they are hidden behind a feature flag. Flag to the user first.
- NEVER introduce changes that may compromise security. Flag to the user first.

## Related repositories

- [werf/kubedog](https://github.com/werf/kubedog) — Kubernetes resource tracking library. Used by `pkg/track/`.
- [werf/common-go](https://github.com/werf/common-go) — Shared Go libraries (secrets, CLI utilities, locking).
- [werf/werf](https://github.com/werf/werf) — CI/CD tool that uses nelm as its deployment engine.
