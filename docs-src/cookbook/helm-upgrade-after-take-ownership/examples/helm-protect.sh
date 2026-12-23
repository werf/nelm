HELM_DRIVER=secret helm install second ./transfer --take-ownership --set own=true,keep=true --kube-context "${CONTEXT:?}" -n "${NS:?}"
