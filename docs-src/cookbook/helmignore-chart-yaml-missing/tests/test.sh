#!/usr/bin/env bash
set -euo pipefail

REPO=$(git rev-parse --show-toplevel)
readonly PAGE=$REPO/cookbook/helmignore-chart-yaml-missing/README.md
readonly EXAMPLES=$REPO/docs-src/cookbook/helmignore-chart-yaml-missing/examples
TMP=$(mktemp -d)
readonly TMP HOME=$TMP/home KUBECONFIG=$TMP/kubeconfig

cleanup() { rm -rf "$TMP"; }
trap cleanup EXIT

fail() { echo "FAIL: $*" >&2; exit 1; }
lab() { env -i PATH="$PATH" HOME="$HOME" KUBECONFIG="$KUBECONFIG" "$@"; }
example() { lab sh -e "$EXAMPLES/$1.sh"; }

expect_missing() {
  local out
  if out=$(lab sh -e "$1" 2>&1); then fail "$1: expected a missing Chart.yaml error"; fi
  [[ "$out" == *'Chart.yaml file is missing'* ]] || fail "$1: $out"
}

for tool in helm tar nelm; do
  command -v "$tool" >/dev/null || fail "$tool is not on PATH"
done

mkdir -p "$TMP/home" "$TMP/work"
cd "$TMP/work"
version=$(lab helm version --short)
[[ "$version" = v4.* ]] || fail 'the cookbook test requires Helm 4'
echo "$version"
lab nelm version
lab nelm chart lint --help >/dev/null || fail 'the cookbook test requires Nelm with chart lint'
awk '/^```sh$/ && !started { started = 1; next } started && /^```$/ { exit } started' "$PAGE" >"$TMP/setup.sh"
[ -s "$TMP/setup.sh" ] || fail 'missing chart setup'
lab sh -e "$TMP/setup.sh"
diff -ru "$EXAMPLES/demo" demo

echo '=== control ==='
lab helm lint ./demo >/dev/null || fail 'control lint'
rendered=$(lab helm template demo ./demo)
[[ "$rendered" == *'kind: ConfigMap'* && "$rendered" == *'greeting: "hello"'* ]] || fail 'control render'

echo '=== negation only ==='
printf '%s\n' '!README.md' >demo/.helmignore
expect_missing "$EXAMPLES/helm-lint.sh"

echo '=== negation ==='
example broken-ignore
[ -f demo/Chart.yaml ] || fail 'Chart.yaml must still exist'
expect_missing "$EXAMPLES/helm-lint.sh"
expect_missing "$EXAMPLES/helm-template.sh"
if out=$(example helm-package 2>&1); then fail 'expected packaging to fail'; fi
[[ "$out" == *'Chart.yaml file is missing'* ]] || fail "$out"
out=$(example nelm-lint 2>&1) && fail 'expected Nelm lint to fail'
[[ "$out" == *'chart.metadata.apiVersion is required'* ]] || fail "$out"

echo '=== explicit rules ==='
example explicit-ignore
example helm-lint
example helm-template
[[ $(lab helm template demo ./demo) == "$rendered" ]] || fail 'fixed chart renders differently'
example nelm-lint
example helm-package
archive=$(example archive-contents | LC_ALL=C sort)
[ "$archive" = $'demo/.helmignore\ndemo/Chart.yaml\ndemo/README.md\ndemo/templates/configmap.yaml\ndemo/values.yaml' ] || fail "$archive"
[ "$(lab helm template demo ./demo-0.1.0.tgz)" = "$rendered" ] || fail 'archive renders differently'

echo 'PASS: control, both negation failures, explicit rules and archive contents'
