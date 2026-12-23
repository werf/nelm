kubectl --context "$CONTEXT" -n "$NS" get secrets -l name=example \
  -o custom-columns=NAME:.metadata.name,STATUS:.metadata.labels.status
