HELM_DRIVER=secret helm install second ./transfer --take-ownership --set own=true --kube-context "${CONTEXT:?}" -n "${NS:?}"
