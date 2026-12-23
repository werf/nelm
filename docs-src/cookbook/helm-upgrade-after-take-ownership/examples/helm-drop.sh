HELM_DRIVER=secret helm upgrade first ./transfer --set own=false --kube-context "${CONTEXT:?}" -n "${NS:?}"
