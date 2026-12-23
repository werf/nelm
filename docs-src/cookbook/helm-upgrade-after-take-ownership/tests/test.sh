#!/usr/bin/env bash
set -euo pipefail

REPO=$(git rev-parse --show-toplevel)
readonly PAGE=$REPO/cookbook/helm-upgrade-after-take-ownership/README.md
readonly EXAMPLES=$REPO/docs-src/cookbook/helm-upgrade-after-take-ownership/examples
TMP=$(mktemp -d)
CLUSTER=nelm-transfer-$(basename "$TMP" | tr -dc '[:alnum:]' | tr '[:upper:]' '[:lower:]')
readonly CLUSTER CONTEXT=kind-$CLUSTER TMP KUBECONFIG=$TMP/kubeconfig
NS=
created=

cleanup() {
  [ -z "$created" ] || kind delete cluster --name "$CLUSTER" --kubeconfig "$KUBECONFIG"
  rm -rf "$TMP"
}
trap cleanup EXIT

fail() { echo "FAIL: $*" >&2; exit 1; }
in_lab() {
  env -i PATH="$PATH" HOME="$TMP/home" KUBECONFIG="$KUBECONFIG" CONTEXT="$CONTEXT" NS="$NS" "$@"
}
example() { in_lab sh -e "$EXAMPLES/$1.sh"; }
k() { in_lab kubectl --context "$CONTEXT" -n "$NS" "$@"; }

start() {
  NS=$1
  echo "=== $NS ==="
  example namespace
  example "$2-install"
  uid=$(k get configmap shared -o jsonpath='{.metadata.uid}')
  [ -n "$uid" ] || fail 'missing original UID'
  check_shared first
}

check_shared() {
  local actual
  actual=$(example inspect)
  echo "$NS: $actual"
  [ "$actual" = "$uid:$1:$NS:$1:${2:-}" ] || fail 'unexpected UID, release, namespace, payload or keep policy'
}

check_absent() {
  local found
  if found=$(example inspect 2>&1); then fail "$NS: shared should be absent"; fi
  [[ "$found" == *'(NotFound)'*'"shared"'* ]] || fail "$NS: $found"
  k get namespace "$NS" >/dev/null
}

drop_from_first() {
  local revision
  example "$1-drop"
  revision=$(k get configmap marker-first -o jsonpath='{.data.revision}')
  [ "$revision" = 2 ] || fail "$NS: first did not reach revision 2"
}

for tool in kind docker kubectl helm nelm; do
  command -v "$tool" >/dev/null || fail "$tool is not on PATH"
done

mkdir -p "$TMP/home" "$TMP/work"
cd "$TMP/work"
version=$(helm version --short)
[[ "$version" = v4.* ]] || fail 'the cookbook test requires Helm 4'
echo "$version"
nelm version
awk '/^```sh$/ && !started { started = 1; next } started && /^```$/ { exit } started' "$PAGE" >"$TMP/setup.sh"
[ -s "$TMP/setup.sh" ] || fail 'missing chart setup'
in_lab sh -e "$TMP/setup.sh"
diff -ru "$EXAMPLES/transfer" transfer

image=()
[ -n "${KIND_NODE_IMAGE:-}" ] && image=(--image "$KIND_NODE_IMAGE")
kind create cluster --name "$CLUSTER" --kubeconfig "$KUBECONFIG" --wait 120s "${image[@]}"
created=1

for client in helm nelm; do
  start "$client-control" "$client"
  drop_from_first "$client"
  check_absent
done

start transfer-unprotected helm
example helm-adopt
check_shared second
drop_from_first helm
check_absent
releases=$(example list)
[ "$releases" = $'first\nsecond' ] || fail 'expected both releases to remain deployed'

start transfer-protected helm
example helm-protect
check_shared second keep
drop_from_first helm
check_shared second keep
example helm-unprotect
check_shared second
example helm-remove
check_absent

start helm-already-adopted helm
example helm-adopt
check_shared second
example helm-add-keep
check_shared second keep
drop_from_first helm
check_shared second keep
example helm-unprotect
check_shared second
example helm-remove
check_absent

start transfer-nelm nelm
example nelm-adopt
check_shared second
drop_from_first nelm
check_shared second
example nelm-remove
check_absent

echo 'PASS: both controls, Helm failure, temporary keep and Nelm transfer'
