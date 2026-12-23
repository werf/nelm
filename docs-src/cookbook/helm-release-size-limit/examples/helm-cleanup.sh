HELM_DRIVER=secret helm uninstall example --kube-context "${CONTEXT:?}" -n "${NS:?}"
