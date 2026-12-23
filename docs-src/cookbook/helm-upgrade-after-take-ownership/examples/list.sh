HELM_DRIVER=secret helm list --deployed --short --kube-context "${CONTEXT:?}" -n "${NS:?}"
