#!/usr/bin/env bash
set -euo pipefail

source scripts/docgen/kind-lab.sh helm-upgrade-after-take-ownership transfer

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
