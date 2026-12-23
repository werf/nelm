HELM_DRIVER=secret helm upgrade example ./demo --set pieces=3 --kube-context "${CONTEXT:?}" -n "${NS:?}"
