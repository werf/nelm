<!-- Generated from docs-src/cookbook/helm-uninstall-cascade-orphan by task cookbook:generate -->

# Why helm uninstall --cascade orphan still deletes chart resources

`helm uninstall --cascade orphan` still asks Kubernetes to delete objects managed by the release. **`orphan` tells Kubernetes what to do with their dependents. It does not tell Helm to keep the objects in the release.**

For example, if a chart creates a ConfigMap and another process creates a second ConfigMap with an `ownerReferences` entry pointing to the first, the first is deleted. The second survives without that owner reference. If both were ordinary resources in the chart, Helm could request deletion of both directly. This distinction also applies to Nelm's `--delete-propagation Orphan`.

## Choose what needs to survive

| Goal | What to check before uninstalling |
| --- | --- |
| Keep a dependent that is not itself a release resource | Inspect its Kubernetes `metadata.ownerReferences`. `orphan` stops garbage collection through the owner being deleted. A matching label, a Helm annotation or a reference in application configuration isn't an owner reference. |
| Keep a specific chart resource | Add `helm.sh/resource-policy: keep` under that resource's `metadata.annotations` in the chart. Deploy the change and verify that it appears in the stored release manifest before uninstalling. |
| Keep everything while changing who manages it | Stop before uninstall. Inventory the release, check the intended new owner and plan the handover. `--cascade orphan` is not a release transfer. |

**A live annotation alone is not enough for Helm uninstall.** Helm 4.3.3 [reads the stored manifest](https://github.com/helm/helm/blob/v4.3.3/pkg/action/uninstall.go#L323-L338) to [filter out resources with `keep`](https://github.com/helm/helm/blob/v4.3.3/pkg/action/resource_policy.go#L26-L44). Inspect it with `helm get manifest` for the intended release and namespace. Keep the output private because it can contain Secrets. In the ConfigMap test below, **Nelm also honored a live-only `keep`**. For a repeatable deployment, put the policy in the chart rather than relying on a manual edit.

> [!WARNING]
> A retained object still needs an owner and a cleanup plan. `keep` does not protect it from namespace deletion, other controllers or direct deletion. It cannot restore an object that is already gone. Verify backups separately before changing anything that holds data.

See [Kubernetes garbage collection](https://kubernetes.io/docs/concepts/architecture/garbage-collection/) and the [Helm maintainer's explanation](https://github.com/helm/helm/issues/13279#issuecomment-7844954923).

<details>
<summary>Try it: compare orphan propagation with two ways of setting keep</summary>


Use a new empty directory, a POSIX shell, `kubectl` and a **disposable cluster**. Set `CONTEXT` to its exact kubeconfig context name. Run each case in a fresh namespace and stop on any unexpected result. Discard the cluster after testing, even if you only run one case.

The chart creates three ConfigMaps: `parent` has no policy, `kept` has a policy in the chart, and `patched` will get the same policy only on the cluster. A fourth ConfigMap, `child`, is created outside the chart.

```sh
mkdir -p orphan orphan/templates

cat >orphan/Chart.yaml <<'YAML'
apiVersion: v2
name: orphan
version: 0.1.0
YAML

cat >orphan/templates/objects.yaml <<'YAML'
apiVersion: v1
kind: ConfigMap
metadata:
  name: parent
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: kept
  annotations:
    helm.sh/resource-policy: keep
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: patched
YAML
```

## A. Helm

Set `NS=example-helm-orphan` in the same shell. Stop if namespace creation fails.

```sh
kubectl --context "${CONTEXT:?choose a disposable context}" create namespace "${NS:?choose a new namespace}"
```

```sh
HELM_DRIVER=secret helm install sample ./orphan --kube-context "${CONTEXT:?}" -n "${NS:?}"
```

Create the dependent using the actual UID of `parent`, then annotate `patched` and inspect all four objects:

```sh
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
```

```sh
kubectl --context "${CONTEXT:?}" -n "${NS:?}" annotate configmap patched helm.sh/resource-policy=keep
```

```sh
kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmaps parent child kept patched --ignore-not-found \
  -o 'custom-columns=NAME:.metadata.name,UID:.metadata.uid,OWNER:.metadata.ownerReferences[*].name,KEEP:.metadata.annotations.helm\.sh/resource-policy'
```

Note the UIDs. The owner of `child` should be `parent`. Both `kept` and `patched` should show `keep`. If not, stop.

```sh
HELM_DRIVER=secret helm uninstall sample --cascade orphan --kube-context "${CONTEXT:?}" -n "${NS:?}"
```

```sh
kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmaps parent child kept patched --ignore-not-found \
  -o 'custom-columns=NAME:.metadata.name,UID:.metadata.uid,OWNER:.metadata.ownerReferences[*].name,KEEP:.metadata.annotations.helm\.sh/resource-policy'
```

Once deletion finishes, only `child` and `kept` should remain with their original UIDs. `child` should have no owner. Helm removed `patched` despite its live annotation.

## B. Nelm

Set `NS=example-nelm-orphan`. Use Nelm for both operations in this fresh namespace.

```sh
kubectl --context "${CONTEXT:?choose a disposable context}" create namespace "${NS:?choose a new namespace}"
```

```sh
nelm release install -r sample ./orphan --kube-context "${CONTEXT:?}" -n "${NS:?}" --release-storage secret
```

```sh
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
```

```sh
kubectl --context "${CONTEXT:?}" -n "${NS:?}" annotate configmap patched helm.sh/resource-policy=keep
```

```sh
kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmaps parent child kept patched --ignore-not-found \
  -o 'custom-columns=NAME:.metadata.name,UID:.metadata.uid,OWNER:.metadata.ownerReferences[*].name,KEEP:.metadata.annotations.helm\.sh/resource-policy'
```

Check for the same initial conditions as in case A. Note the UIDs in this namespace before uninstalling.

```sh
nelm release uninstall -r sample --delete-propagation Orphan --kube-context "${CONTEXT:?}" -n "${NS:?}" --release-storage secret
```

```sh
kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmaps parent child kept patched --ignore-not-found \
  -o 'custom-columns=NAME:.metadata.name,UID:.metadata.uid,OWNER:.metadata.ownerReferences[*].name,KEEP:.metadata.annotations.helm\.sh/resource-policy'
```

Only `parent` should disappear. `child`, `kept` and `patched` retain their UIDs, and `child` loses its owner reference. This comparison covers ordinary namespaced ConfigMaps, not hooks, persistent volumes or deletion by another controller.

</details>
