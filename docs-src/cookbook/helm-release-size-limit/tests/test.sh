#!/usr/bin/env bash
set -euo pipefail

source scripts/docgen/kind-lab.sh helm-release-size-limit chart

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

inspect_secrets() {
  example inspect >"$TMP/secrets.out"
  cmp -s <(k get secrets -o name) "$TMP/secrets.out" || fail "expected only Secret names"
  cat "$TMP/secrets.out"
}

assert_release_gone() {
  local secrets
  secrets=$(k get secrets -l name=example -o name)
  [ -z "$secrets" ] || fail "$1 left release Secrets in namespace $NS: $secrets"
  assert_payloads_absent 0 1 2 3
  k get namespace "$NS" >/dev/null || fail "$1 deleted namespace $NS"
  echo "namespace $NS: $1 removed the release and workloads, kept the namespace"
}

new_namespace() { NS=$1; in_lab kubectl --context "$CONTEXT" create namespace "$NS"; }
nelm_lab() { in_lab nelm release "$@" -r example -n "$NS" --kube-context "$CONTEXT"; }

step "Tutorial: render, small Helm release, failed large upgrade, Nelm, smaller upgrade, cleanup"
NS=release-size
helm_lab template example ./chart --set pieces=4 >rendered.yaml
expected_payloads 0 1 2 3
example namespace
example install
assert_head 1
live_payloads_match_render 0
must_fail "upgrade.sh" sh "$EXAMPLES/upgrade.sh"
expect_helm_size_error 2
assert_head 1
assert_payloads_absent 1 2 3
revision=$(k get secrets -l name=example,version=2 -o name)
[ -z "$revision" ] || fail "the failed Helm upgrade left a revision 2"
live_payloads_match_render 0
example multipart
assert_head 2 deployed multipart-head
assert_parts 2
live_payloads_match_render 0 1 2 3
inspect_secrets
nelm_lab history
helm_lab history example | grep -F 'Manage it with Nelm.'
helm_lab list --short | grep -Fx example
example small
assert_head 3
live_payloads_match_render 0
assert_payloads_absent 1 2 3
assert_parts 2
inspect_secrets
helm_lab history example
example cleanup
assert_release_gone "cleanup.sh"

step "Retry an existing release with the same values file"
echo 'pieces: 4' >prod.yaml
helm_lab install example ./chart --set pieces=1
must_fail "helm-upgrade.sh" sh "$EXAMPLES/helm-upgrade.sh"
expect_helm_size_error 2
assert_head 1
example nelm-upgrade
assert_head 2 deployed multipart-head
assert_parts 2
live_payloads_match_render 0 1 2 3
nelm_lab uninstall
assert_release_gone "Nelm uninstall"

step "Helm exit before any Nelm write"
new_namespace release-size-helm-exit
helm_lab install example ./chart --set pieces=1
must_fail "Helm upgrade before exit" helm upgrade example ./chart --set pieces=4 --kube-context "$CONTEXT" -n "$NS"
expect_helm_size_error 2
helm_lab uninstall example
assert_release_gone "Helm uninstall"

step "Accidental chart file and .helmignore"
new_namespace release-size-helmignore
cp -r chart bloated
head -c 655360 /dev/urandom >bloated/backup.tgz
must_fail "Helm install of the chart with backup.tgz" env HELM_DRIVER=secret helm install example ./bloated --set pieces=1 --kube-context "$CONTEXT" -n "$NS"
expect_helm_size_error 1
echo "backup.tgz" >bloated/.helmignore
helm_lab install example ./bloated --set pieces=1
live_payloads_match_render 0
assert_head 1

step "Oversized workload Secret"
new_namespace release-size-bad-secret
mkdir -p bad-secret/templates
cp chart/Chart.yaml bad-secret/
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
  helm_lab install example ./chart --set pieces=1
  nelm_lab install ./chart --set pieces=4
  assert_head 2 deployed multipart-head
  live_payloads_match_render 0 1 2 3
}

step "Helm upgrade of the multipart release"
multipart_release release-size-helm-upgrade
must_fail "Helm upgrade of the multipart release" env HELM_DRIVER=secret helm upgrade example ./chart --set pieces=1 --kube-context "$CONTEXT" -n "$NS"
output_has "Manage it with Nelm."
live_payloads_match_render 0 1 2 3
assert_head 2 deployed multipart-head

step "Helm rollback from an ordinary revision to the historical multipart revision 2"
multipart_release release-size-helm-rollback
nelm_lab rollback 1
assert_head 3
live_payloads_match_render 0
assert_payloads_absent 1 2 3
assert_parts 2
must_fail "Helm rollback to the multipart revision 2" env HELM_DRIVER=secret helm rollback example 2 --kube-context "$CONTEXT" -n "$NS"
output_has "Manage it with Nelm."
assert_head 4 pending-rollback multipart-head
live_payloads_match_render 0
assert_payloads_absent 1 2 3

step "Helm uninstall of the multipart release"
multipart_release release-size-helm-uninstall
must_fail "Helm uninstall of the multipart release" env HELM_DRIVER=secret helm uninstall example --kube-context "$CONTEXT" -n "$NS"
output_has "failed to delete release"
assert_head 2 uninstalling multipart-head
live_payloads_match_render 0 1 2 3
must_fail "Nelm cleanup after Helm rewrote the multipart head" nelm release uninstall -r example -n "$NS" --kube-context "$CONTEXT"
output_has "Nelm cannot manage this release"

echo
echo "PASS: all scenarios passed"
