kubectl --context "$CONTEXT" -n "$NS" get configmaps -l app.kubernetes.io/managed-by=Helm -o name
