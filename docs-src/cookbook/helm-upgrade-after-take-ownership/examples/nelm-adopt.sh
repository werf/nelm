nelm release install -r second --force-adoption --set own=true --kube-context "${CONTEXT:?}" -n "${NS:?}" --release-storage secret ./transfer
