HELM_DRIVER=secret helm install first ./transfer --set own=true --kube-context "${CONTEXT:?}" -n "${NS:?}"
