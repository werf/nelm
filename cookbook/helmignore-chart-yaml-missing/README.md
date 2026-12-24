<!-- Generated from docs-src/cookbook/helmignore-chart-yaml-missing by task cookbook:generate -->

# Helm says “Chart.yaml file is missing” for a chart that has one

`helm lint` reports `[ERROR] templates/: Chart.yaml file is missing`. You can see `Chart.yaml` in the chart root and `helm template` and `helm package` fail too. Before moving or recreating the file, check `.helmignore` in that directory.

## Check for a Git-style exception

These rules look like a way to exclude Markdown files except `README.md`:

```text
*.md
!README.md
```

In Helm 4.3.3, the first rule excludes `README.md` along with other Markdown files. The second excludes paths that **don't** match `README.md`, including `Chart.yaml`. Even `!README.md` by itself excludes `Chart.yaml`. Helm doesn't load the file just because it's on disk. See [the matching rules](https://github.com/helm/helm/blob/v4.3.3/pkg/ignore/rules.go#L102-L129) and [Helm issue #31939](https://github.com/helm/helm/issues/31939).

**Replace both rules with explicit exclusions.** For example, to keep the root README and exclude notes directly under `docs`, use `docs/*.md`. Check the rest of the rules for patterns that match required files or their parent directories. If you have an archive, inspect its contents: editing `.helmignore` in the source directory won't repair a package you already built.

Make a local copy before experimenting. Don't publish the result until you've checked the archive for files that must stay private. A successful lint alone doesn't tell you what else went into the package.

Nelm can report the same problem as `chart.metadata.apiVersion is required`. In this case, changing the ignore rules fixes it without editing the `apiVersion` field.

<details>
<summary>Try it locally: reproduce the error and inspect the fixed archive</summary>


Use a new empty directory, a POSIX shell, Helm 4 and `tar` with gzip support. The Nelm lint checks are optional. No cluster is needed. The commands below overwrite the example's `.helmignore`.

```sh
mkdir -p demo demo/docs demo/templates

cat >demo/Chart.yaml <<'YAML'
apiVersion: v2
name: demo
version: 0.1.0
description: A chart whose documentation lives next to the templates
YAML

cat >demo/README.md <<'YAML'
# Demo
YAML

cat >demo/docs/notes.md <<'YAML'
# Notes

Draft notes that should not ship in the chart archive.
YAML

cat >demo/templates/configmap.yaml <<'YAML'
apiVersion: v1
kind: ConfigMap
metadata:
  name: {{ .Release.Name }}-greeting
data:
  greeting: {{ .Values.greeting | quote }}
YAML

cat >demo/values.yaml <<'YAML'
greeting: hello
YAML
```

Check that the chart loads and renders a ConfigMap with `greeting: "hello"`:

```sh
helm lint ./demo
```

```sh
helm template demo ./demo
```

Add the two rules. Run the following checks separately because each is expected to fail:

```sh
cat >demo/.helmignore <<'EOF'
*.md
!README.md
EOF
```

```sh
helm lint ./demo
```

```sh
helm template demo ./demo
```

Helm reports that `Chart.yaml` is missing. Nelm reports the missing API version:

```sh
nelm chart lint ./demo
```

Replace both patterns with one explicit exclusion and repeat the checks. The ConfigMap should render exactly as before.

```sh
printf '%s\n' 'docs/*.md' >demo/.helmignore
```

```sh
helm lint ./demo
```

```sh
helm template demo ./demo
```

```sh
nelm chart lint ./demo
```

Build and inspect the archive:

```sh
helm package ./demo
```

```sh
tar -tzf demo-0.1.0.tgz
```

Expect `demo/Chart.yaml`, `demo/values.yaml`, `demo/templates/configmap.yaml`, `demo/.helmignore` and `demo/README.md`. `demo/docs/notes.md` should be absent.

</details>
