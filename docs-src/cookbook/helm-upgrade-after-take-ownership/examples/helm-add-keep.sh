HELM_DRIVER=secret helm upgrade second ./transfer --set own=true,keep=true --kube-context "${CONTEXT:?}" -n "${NS:?}"
