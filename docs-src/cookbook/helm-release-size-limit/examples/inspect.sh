kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmaps -o name
kubectl --context "$CONTEXT" -n "$NS" get secrets -l name=example -L version,status,werf.io/release-role,werf.io/release-group
