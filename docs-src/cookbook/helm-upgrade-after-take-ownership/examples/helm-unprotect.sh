HELM_DRIVER=secret helm upgrade second ./transfer --set own=true,keep=false --kube-context "${CONTEXT:?}" -n "${NS:?}"
