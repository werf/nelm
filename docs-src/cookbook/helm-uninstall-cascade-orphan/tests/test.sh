#!/usr/bin/env bash
set -euo pipefail

source scripts/docgen/kind-lab.sh helm-uninstall-cascade-orphan orphan

uid() { k get configmap "$1" -o jsonpath='{.metadata.uid}'; }

for client in helm nelm; do
  for policy in background orphan; do
    NS=example-$client-$policy
    step "$NS"
    example namespace
    example "$client-install"
    parent=$(uid parent)
    kept=$(uid kept)
    patched=$(uid patched)
    [ -n "$parent" ] && [ -n "$kept" ] && [ -n "$patched" ] || fail 'missing chart object'
    example child
    child=$(uid child)
    [ -n "$child" ] || fail 'missing dependent'
    owner=$(k get configmap child -o jsonpath='{.metadata.ownerReferences[0].uid}')
    [ "$parent" = "$owner" ] || fail 'wrong owner UID'
    example annotate
    example inspect
    for cm in patched kept; do
      actual=$(k get configmap "$cm" -o 'jsonpath={.metadata.annotations.helm\.sh/resource-policy}')
      [ "$actual" = keep ] || fail "$cm: missing policy before uninstall"
    done
    if [ "$policy" = orphan ]; then
      example "$client-uninstall"
    elif [ "$client" = helm ]; then
      helm_lab uninstall sample --cascade background
    else
      in_lab nelm release uninstall -r sample --kube-context "$CONTEXT" -n "$NS" --release-storage secret --delete-propagation Background
    fi
    k wait --for=delete configmap/parent --timeout=45s
    if [ "$policy" = orphan ]; then
      actual=$(k get configmap child -o jsonpath='{.metadata.uid}:{.metadata.ownerReferences[*].uid}')
      [ "$actual" = "$child:" ] || fail 'dependent removed, replaced or still owned'
    else
      k wait --for=delete configmap/child --timeout=45s
    fi
    if [ "$client" = helm ]; then
      k wait --for=delete configmap/patched --timeout=45s
    else
      [ "$(uid patched)" = "$patched" ] || fail 'live-only policy lost'
    fi
    [ "$(uid kept)" = "$kept" ] || fail 'stored policy lost'
    releases=$(k get secrets -l owner=helm,name=sample -o name)
    [ -z "$releases" ] || fail 'release still present'
    example inspect
  done
done

echo 'PASS: orphan vs background, manifest vs live-only keep for Helm and Nelm'
