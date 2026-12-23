kubectl --context "${CONTEXT:?}" -n "${NS:?}" annotate configmap patched helm.sh/resource-policy=keep
