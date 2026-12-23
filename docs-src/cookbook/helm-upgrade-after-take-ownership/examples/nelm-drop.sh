nelm release install -r first --set own=false --kube-context "${CONTEXT:?}" -n "${NS:?}" --release-storage secret ./transfer
