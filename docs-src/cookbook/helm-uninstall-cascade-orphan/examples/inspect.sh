kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmaps parent child kept patched --ignore-not-found \
  -o 'custom-columns=NAME:.metadata.name,UID:.metadata.uid,OWNER:.metadata.ownerReferences[*].name,KEEP:.metadata.annotations.helm\.sh/resource-policy'
