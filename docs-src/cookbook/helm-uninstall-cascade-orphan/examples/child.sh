parent_uid=$(kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmap parent -o jsonpath='{.metadata.uid}')
kubectl --context "${CONTEXT:?}" -n "${NS:?}" create -f - <<YAML
apiVersion: v1
kind: ConfigMap
metadata:
  name: child
  ownerReferences:
    - apiVersion: v1
      kind: ConfigMap
      name: parent
      uid: ${parent_uid:?}
YAML
