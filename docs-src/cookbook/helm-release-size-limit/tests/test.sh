#!/usr/bin/env bash
set -euo pipefail

REPO=$(git rev-parse --show-toplevel)
readonly PAGE=$REPO/cookbook/helm-release-size-limit/README.md
readonly EXAMPLES=$REPO/docs-src/cookbook/helm-release-size-limit/examples
TMP=$(mktemp -d)
CLUSTER=nelm-size-$(basename "$TMP" | tr -dc '[:alnum:]' | tr '[:upper:]' '[:lower:]')
readonly CLUSTER CONTEXT=kind-$CLUSTER TMP WORK=$TMP/work KUBECONFIG=$TMP/kubeconfig
NS=
created=

mkdir -p "$TMP/home" "$WORK"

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

must_fail() {
  local what=$1
  shift
  if in_lab "$@" >"$TMP/err" 2>&1; then fail "$what succeeded, but it must fail"; fi
  echo "$what failed: $(tail -c 600 "$TMP/err")"
}

output_has() { grep -qF -- "$1" "$TMP/err" || fail "'$1' is missing in the command output"; }

expect_helm_size_error() {
  output_has "sh.helm.release.v1.example.v$1"
  output_has "Too long"
  output_has "1048576"
}

# Writes the rendered payload of each piece to $TMP/piece-N.
expected_payloads() {
  awk -v dir="$TMP" '
    /^  name: piece-/ { piece = $2 }
    /^  payload: \x27/ {
      payload = $0
      sub(/^  payload: \x27/, "", payload)
      sub(/\x27$/, "", payload)
      print payload > dir "/" piece
    }' rendered.yaml
  local piece
  for piece in "$@"; do
    [ -s "$TMP/piece-$piece" ] || fail "rendered.yaml has no payload for piece-$piece"
  done
}

live_payloads_match_render() {
  local piece live
  for piece in "$@"; do
    live=$(k get configmap "piece-$piece" -o jsonpath='{.data.payload}') || fail "piece-$piece is missing in namespace $NS"
    [ "$live" = "$(cat "$TMP/piece-$piece")" ] || fail "piece-$piece in namespace $NS differs from the render"
  done
  echo "namespace $NS: live payloads of pieces $* match the render"
}

assert_payloads_absent() {
  local piece found
  for piece in "$@"; do
    found=$(k get configmap "piece-$piece" --ignore-not-found -o name)
    [ -z "$found" ] || fail "piece-$piece unexpectedly exists in namespace $NS"
  done
}

assert_head() {
  local name=sh.helm.release.v1.example.v$1 status=${2:-deployed} role=${3:-} actual
  actual=$(k get secret "$name" -o 'jsonpath={.metadata.labels.name}:{.metadata.labels.version}:{.metadata.labels.status}:{.metadata.labels.werf\.io/release-role}')
  [ "$actual" = "example:$1:$status:$role" ] || fail "unexpected $name in $NS: $actual"
  echo "$NS: $actual"
}

# Lists Nelm parts of a revision; fails unless both groups are stored in parts of at most 1 MiB.
assert_parts() {
  k get secrets -l name=example,version="$1",werf.io/release-role=part -o json | node -e '
    const parts = JSON.parse(require("fs").readFileSync(0)).items
    const groups = new Set()
    for (const s of parts) {
      const labels = s.metadata.labels
      const size = Buffer.from(s.data.chunk, "base64").length
      groups.add(labels["werf.io/release-group"])
      console.log(process.argv[1], s.metadata.name, size, "bytes")
      if (!size || size > 1048576 || labels.owner !== "nelm") process.exit(1)
    }
    if (parts.length === 0 || !groups.has("resources") || !groups.has("archive")) process.exit(1)' "$NS" || fail "revision $1 parts in namespace $NS are malformed or lack a group"
}

assert_release_gone() {
  local secrets
  secrets=$(k get secrets -l name=example -o name)
  [ -z "$secrets" ] || fail "$1 left release Secrets in namespace $NS: $secrets"
  assert_payloads_absent 0 1 2
  k get namespace "$NS" >/dev/null || fail "$1 deleted namespace $NS"
  echo "namespace $NS: $1 removed the release and workloads, kept the namespace"
}

new_namespace() { NS=$1; example namespace; }

for tool in kind docker kubectl helm nelm node; do
  command -v "$tool" >/dev/null || fail "$tool is not on PATH"
done

step "Versions"
kind version
helm_version=$(helm version --short)
[[ "$helm_version" = v4.* ]] || fail "the cookbook test requires Helm 4"
echo "$helm_version"
nelm version
docker version --format 'docker {{.Server.Version}}'

step "Disposable cluster $CLUSTER"
image=()
[ -n "${KIND_NODE_IMAGE:-}" ] && image=(--image "$KIND_NODE_IMAGE")
kind create cluster --name "$CLUSTER" --kubeconfig "$KUBECONFIG" --wait 120s "${image[@]}"
created=1
echo "node image: ${KIND_NODE_IMAGE:-kind default}"

step "Published setup block"
# Prints the body of the first sh code block of the published page.
awk '/^```sh$/ && !started { started = 1; next } started && /^```$/ { exit } started' "$PAGE" >"$TMP/setup.sh"
[ -s "$TMP/setup.sh" ] || fail "$PAGE has no sh code block"
(cd "$WORK" && in_lab sh "$TMP/setup.sh")
for file in Chart.yaml templates/pieces.yaml; do
  cmp "$WORK/demo/$file" "$EXAMPLES/demo/$file" || fail "the setup block creates demo/$file that differs from examples/demo"
done
echo "setup block created a chart byte-identical to examples/demo"
cd "$WORK"

step "Tutorial: render, small Helm release, failed large upgrade, Nelm, rollback, cleanup"
new_namespace release-size
example render
expected_payloads 0 1 2
example install
assert_head 1
live_payloads_match_render 0
must_fail "upgrade.sh" sh "$EXAMPLES/upgrade.sh"
expect_helm_size_error 2
assert_head 1
assert_payloads_absent 1 2
revision=$(k get secrets -l name=example,version=2 -o name)
[ -z "$revision" ] || fail "the failed Helm upgrade left a revision 2"
live_payloads_match_render 0
example inspect >"$TMP/inspect.out"
awk 'length > 400 { exit 1 }' "$TMP/inspect.out" || fail "inspect.sh printed more than metadata"
echo "inspect.sh printed metadata only"
example multipart
assert_head 2 deployed multipart-head
assert_parts 2
live_payloads_match_render 0 1 2
example inspect
in_lab nelm release history -r example -n "$NS" --kube-context "$CONTEXT" --release-storage secret
helm_lab history example | grep -F 'Manage it with Nelm.'
helm_lab list --short | grep -Fx example
example rollback
assert_head 3
live_payloads_match_render 0
assert_payloads_absent 1 2
assert_parts 2
example inspect
helm_lab history example
example cleanup
assert_release_gone "cleanup.sh"

step "Helm exit before any Nelm write"
new_namespace release-size-helm-exit
example install
must_fail "upgrade.sh" sh "$EXAMPLES/upgrade.sh"
expect_helm_size_error 2
example helm-cleanup
assert_release_gone "helm-cleanup.sh"

step "Accidental chart file and .helmignore"
new_namespace release-size-helmignore
cp -r demo bloated
head -c 655360 /dev/urandom >bloated/accidental.bin
must_fail "Helm install of the chart with accidental.bin" env HELM_DRIVER=secret helm install example ./bloated --set pieces=1 --kube-context "$CONTEXT" -n "$NS"
expect_helm_size_error 1
echo "accidental.bin" >bloated/.helmignore
helm_lab install example ./bloated --set pieces=1
live_payloads_match_render 0
assert_head 1

step "Oversized workload Secret"
new_namespace release-size-bad-secret
mkdir -p bad-secret/templates
cp demo/Chart.yaml bad-secret/
printf 'apiVersion: v1\nkind: Secret\nmetadata:\n  name: too-big-workload\nstringData:\n  payload: %s\n' "$(head -c 1048577 /dev/zero | tr '\0' a)" >bad-secret/templates/secret.yaml
must_fail "Helm install of an oversized workload Secret" env HELM_DRIVER=secret helm install example ./bad-secret --kube-context "$CONTEXT" -n "$NS"
output_has too-big-workload
output_has "Too long"
output_has 1048576
must_fail "Nelm install of an oversized workload Secret" nelm release install ./bad-secret -r example -n "$NS" --kube-context "$CONTEXT" --release-storage secret
output_has too-big-workload
output_has "Too long"
output_has 1048576

# Destructive Helm operations run on their own fresh copies of the release.
multipart_release() {
  new_namespace "$1"
  example install
  example multipart
  assert_head 2 deployed multipart-head
  live_payloads_match_render 0 1 2
}

step "Helm upgrade of the multipart release"
multipart_release release-size-helm-upgrade
must_fail "Helm upgrade of the multipart release" env HELM_DRIVER=secret helm upgrade example ./demo --set pieces=1 --kube-context "$CONTEXT" -n "$NS"
output_has "Manage it with Nelm."
live_payloads_match_render 0 1 2
assert_head 2 deployed multipart-head

step "Helm rollback from an ordinary revision to the historical multipart revision 2"
multipart_release release-size-helm-rollback
example rollback
assert_head 3
must_fail "Helm rollback to the multipart revision 2" env HELM_DRIVER=secret helm rollback example 2 --kube-context "$CONTEXT" -n "$NS"
output_has "Manage it with Nelm."
assert_head 4 pending-rollback multipart-head
live_payloads_match_render 0
assert_payloads_absent 1 2

step "Helm uninstall of the multipart release"
multipart_release release-size-helm-uninstall
must_fail "Helm uninstall of the multipart release" env HELM_DRIVER=secret helm uninstall example --kube-context "$CONTEXT" -n "$NS"
output_has "failed to delete release"
assert_head 2 uninstalling multipart-head
live_payloads_match_render 0 1 2
must_fail "Nelm cleanup after Helm rewrote the multipart head" sh "$EXAMPLES/cleanup.sh"
output_has "Nelm cannot manage this release"

echo
echo "PASS: all scenarios passed"
