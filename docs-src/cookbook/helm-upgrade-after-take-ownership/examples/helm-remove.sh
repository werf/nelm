HELM_DRIVER=secret helm uninstall second --kube-context "${CONTEXT:?}" -n "${NS:?}"
