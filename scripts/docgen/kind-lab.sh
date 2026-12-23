#!/usr/bin/env bash
set -euo pipefail

REPO=$(git rev-parse --show-toplevel)
readonly PAGE=$REPO/cookbook/$1/README.md EXAMPLES=$REPO/docs-src/cookbook/$1/examples
TMP=$(mktemp -d)
CLUSTER=nelm-cookbook-$(basename "$TMP" | tr -dc '[:alnum:]' | tr '[:upper:]' '[:lower:]')
readonly CLUSTER CONTEXT=kind-$CLUSTER TMP KUBECONFIG=$TMP/kubeconfig
NS=
created=

cleanup() {
  [ -z "$created" ] || kind delete cluster --name "$CLUSTER" --kubeconfig "$KUBECONFIG"
  rm -rf "$TMP"
}
trap cleanup EXIT

fail() { echo "FAIL: $*" >&2; exit 1; }
step() { echo; echo "=== $* ==="; }
in_lab() {
  env -i PATH="$PATH" HOME="$TMP/home" KUBECONFIG="$KUBECONFIG" CONTEXT="$CONTEXT" NS="$NS" "$@"
}
k() { in_lab kubectl --context "$CONTEXT" -n "$NS" "$@"; }
helm_lab() { in_lab env HELM_DRIVER=secret helm --kube-context "$CONTEXT" -n "$NS" "$@"; }
example() { in_lab sh -e "$EXAMPLES/$1.sh"; }

for tool in kind docker kubectl helm nelm node; do
  command -v "$tool" >/dev/null || fail "$tool is not on PATH"
done
mkdir -p "$TMP/home" "$TMP/work"
cd "$TMP/work"
step 'Versions'
kind version
helm_version=$(in_lab helm version --short)
[[ "$helm_version" = v4.* ]] || fail 'the cookbook test requires Helm 4'
echo "$helm_version"
in_lab nelm version
docker version --format 'docker {{.Server.Version}}'

step 'Published setup block'
awk '/^```sh$/ && !started { started = 1; next } started && /^```$/ { exit } started' "$PAGE" >"$TMP/setup.sh"
[ -s "$TMP/setup.sh" ] || fail "$PAGE has no sh code block"
in_lab sh -e "$TMP/setup.sh"
diff -ru "$EXAMPLES/$2" "$2"

step "Disposable cluster $CLUSTER"
image=()
[ -n "${KIND_NODE_IMAGE:-}" ] && image=(--image "$KIND_NODE_IMAGE")
kind create cluster --name "$CLUSTER" --kubeconfig "$KUBECONFIG" --wait 120s "${image[@]}"
created=1
[ "$(in_lab kubectl config current-context)" = "$CONTEXT" ] || fail 'unexpected kind context'
