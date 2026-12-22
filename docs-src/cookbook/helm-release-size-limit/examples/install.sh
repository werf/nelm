HELM_DRIVER=secret helm install example ./demo --set pieces=1 --kube-context "${CONTEXT:?}" -n "${NS:?}"
