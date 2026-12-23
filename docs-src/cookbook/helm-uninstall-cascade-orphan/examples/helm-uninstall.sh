HELM_DRIVER=secret helm uninstall sample --cascade orphan --kube-context "${CONTEXT:?}" -n "${NS:?}"
