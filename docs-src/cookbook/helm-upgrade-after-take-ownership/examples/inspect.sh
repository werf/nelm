kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmap shared \
  -o 'jsonpath={.metadata.uid}:{.metadata.annotations.meta\.helm\.sh/release-name}:{.metadata.annotations.meta\.helm\.sh/release-namespace}:{.data.owner}:{.metadata.annotations.helm\.sh/resource-policy}{"\n"}'
