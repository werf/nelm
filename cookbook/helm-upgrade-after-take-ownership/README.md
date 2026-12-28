<!-- Generated from docs-src/cookbook/helm-upgrade-after-take-ownership by task cookbook:generate -->

# Helm upgrade deletes a resource after --take-ownership

You moved a ConfigMap from release `first` to `second` with `--take-ownership`. Its live annotations now say `second`. Then you upgraded `first` to stop rendering the ConfigMap. The upgrade succeeded and both releases still show `deployed`, but the ConfigMap is gone.

**Adoption changes the live object, not the manifest stored for `first`.** In Helm 4.3.3, the [upgrade deletion loop](https://github.com/helm/helm/blob/v4.3.3/pkg/kube/client.go#L657-L685) compares the old and new manifests. For an object dropped from the chart, it checks the live `helm.sh/resource-policy: keep` annotation but not the new release name. This is [Helm issue #32218](https://github.com/helm/helm/issues/32218). [Uninstall checks ownership separately](https://github.com/helm/helm/blob/v4.3.3/pkg/action/uninstall.go#L356-L402), so a successful uninstall test does not tell you what upgrade will do.

## Check the handover

Compare the previous manifest of `first` with the one that dropped the resource. Check the kind, namespace and name against the manifest of `second`. Keep manifest output private: it can include Secrets. Check the live object too. The release list alone cannot tell you whether it survived.

If the object is already missing, `keep` cannot bring it back. Stop further changes and determine what needs restoring from the intended chart, a backup or another source of truth. A recreated object has a different Kubernetes UID, even if its name is the same.

> [!WARNING]
> Coordinate both releases before adopting anything. Pause competing deployments and reconcilers, and review **all** objects the receiving chart would adopt. Ownership overrides can take objects from unrelated releases. Rehearse on a disposable cluster first. Don't roll either release back across the handover without checking what the old revision would manage.

## Keep the object during a Helm upgrade

1. Have `second` render the object with `helm.sh/resource-policy: keep` in `metadata.annotations` when it adopts it. If `second` has already adopted the object, add the annotation with an upgrade of `second` **before** upgrading `first`.
2. Verify the live release name and namespace, the `keep` annotation, the intended contents and the original UID. Stop if anything differs.
3. Upgrade `first` so it no longer renders the object. Confirm the new revision omitted it and the same live object still belongs to `second`.
4. If `second` should delete the object on normal removal, take `keep` out of its chart and upgrade `second`. Verify the live annotation is gone. Leaving `keep` in place can leave resources behind when the new owner is removed.

**With Nelm**, the old release checks live ownership before deleting a removed resource. In the same ConfigMap test, `nelm release install` preserved the object after `second` adopted it with `--force-adoption`, without `keep`. Like `--take-ownership`, `--force-adoption` applies to the whole deployment. Use it only for the reviewed transfer. These are separate client workflows, not instructions for switching clients mid-transfer.

<details>
<summary>Try it: compare unprotected Helm, temporary keep and Nelm</summary>

## Create the fixture

Use an empty directory, a POSIX shell, `kubectl` and a **disposable cluster**. Set `CONTEXT` to its exact kubeconfig context name, for example `CONTEXT=kind-lab` for a disposable kind cluster named `lab`. Use Helm 4.3.3 for the Helm cases and Nelm 2 for the Nelm case. Each case needs a fresh namespace. Discard the cluster when you finish, even if you only run one case. Run the blocks one at a time and stop on any unexpected result.

The chart creates `shared` when `own=true` and a marker for each release. The `owner` data field is only a way to see which chart last wrote the contents.

```sh
mkdir -p transfer transfer/templates

cat >transfer/Chart.yaml <<'YAML'
apiVersion: v2
name: transfer
version: 0.1.0
YAML

cat >transfer/templates/records.yaml <<'YAML'
{{- if .Values.own }}
apiVersion: v1
kind: ConfigMap
metadata:
  name: shared
  {{- if .Values.keep }}
  annotations:
    helm.sh/resource-policy: keep
  {{- end }}
data:
  owner: {{ .Release.Name }}
---
{{- end }}
apiVersion: v1
kind: ConfigMap
metadata:
  name: marker-{{ .Release.Name }}
data:
  revision: {{ .Release.Revision | quote }}
YAML
```

## A. Reproduce the deletion

Set `NS=transfer-unprotected` in this shell. Stop if namespace creation fails.

```sh
kubectl --context "${CONTEXT:?choose a disposable context}" create namespace "${NS:?choose a new namespace}"
```

```sh
HELM_DRIVER=secret helm install first ./transfer --set own=true --kube-context "${CONTEXT:?}" -n "${NS:?}"
```

```sh
kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmap shared \
  -o 'jsonpath={.metadata.uid}:{.metadata.annotations.meta\.helm\.sh/release-name}:{.metadata.annotations.meta\.helm\.sh/release-namespace}:{.data.owner}:{.metadata.annotations.helm\.sh/resource-policy}{"\n"}'
```

Note the UID before the first colon. The remaining fields are the release name, release namespace, data value and resource policy. Expect `UID:first:transfer-unprotected:first:` with an empty last field.

```sh
HELM_DRIVER=secret helm install second ./transfer --take-ownership --set own=true --kube-context "${CONTEXT:?}" -n "${NS:?}"
```

```sh
kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmap shared \
  -o 'jsonpath={.metadata.uid}:{.metadata.annotations.meta\.helm\.sh/release-name}:{.metadata.annotations.meta\.helm\.sh/release-namespace}:{.data.owner}:{.metadata.annotations.helm\.sh/resource-policy}{"\n"}'
```

The UID should match and both `first` fields should now say `second`. Remove `shared` from the old chart:

```sh
HELM_DRIVER=secret helm upgrade first ./transfer --set own=false --kube-context "${CONTEXT:?}" -n "${NS:?}"
```

```sh
HELM_DRIVER=secret helm list --deployed --short --kube-context "${CONTEXT:?}" -n "${NS:?}"
```

```sh
kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmap shared \
  -o 'jsonpath={.metadata.uid}:{.metadata.annotations.meta\.helm\.sh/release-name}:{.metadata.annotations.meta\.helm\.sh/release-namespace}:{.data.owner}:{.metadata.annotations.helm\.sh/resource-policy}{"\n"}'
```

Both releases are listed, but the last command should report `NotFound` for `shared`. If the object survives, your setup did not reproduce the deletion.

## B. Repeat with temporary protection

Set `NS=transfer-protected`. Start from a new copy, not the missing object from case A.

```sh
kubectl --context "${CONTEXT:?choose a disposable context}" create namespace "${NS:?choose a new namespace}"
```

```sh
HELM_DRIVER=secret helm install first ./transfer --set own=true --kube-context "${CONTEXT:?}" -n "${NS:?}"
```

```sh
kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmap shared \
  -o 'jsonpath={.metadata.uid}:{.metadata.annotations.meta\.helm\.sh/release-name}:{.metadata.annotations.meta\.helm\.sh/release-namespace}:{.data.owner}:{.metadata.annotations.helm\.sh/resource-policy}{"\n"}'
```

Choose **one** of the following two paths. For a new transfer, have `second` add the annotation as part of adoption:

```sh
HELM_DRIVER=secret helm install second ./transfer --take-ownership --set own=true,keep=true --kube-context "${CONTEXT:?}" -n "${NS:?}"
```

Alternatively, to simulate an object already adopted without protection, run these two commands **instead** of the preceding install:

```sh
HELM_DRIVER=secret helm install second ./transfer --take-ownership --set own=true --kube-context "${CONTEXT:?}" -n "${NS:?}"
```

```sh
HELM_DRIVER=secret helm upgrade second ./transfer --set own=true,keep=true --kube-context "${CONTEXT:?}" -n "${NS:?}"
```

For either path, check the object:

```sh
kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmap shared \
  -o 'jsonpath={.metadata.uid}:{.metadata.annotations.meta\.helm\.sh/release-name}:{.metadata.annotations.meta\.helm\.sh/release-namespace}:{.data.owner}:{.metadata.annotations.helm\.sh/resource-policy}{"\n"}'
```

Expect the same UID followed by `:second:transfer-protected:second:keep`. Only then proceed:

```sh
HELM_DRIVER=secret helm upgrade first ./transfer --set own=false --kube-context "${CONTEXT:?}" -n "${NS:?}"
```

```sh
kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmap shared \
  -o 'jsonpath={.metadata.uid}:{.metadata.annotations.meta\.helm\.sh/release-name}:{.metadata.annotations.meta\.helm\.sh/release-namespace}:{.data.owner}:{.metadata.annotations.helm\.sh/resource-policy}{"\n"}'
```

The full line should be unchanged. Restore ordinary cleanup by removing the policy through `second`:

```sh
HELM_DRIVER=secret helm upgrade second ./transfer --set own=true,keep=false --kube-context "${CONTEXT:?}" -n "${NS:?}"
```

```sh
kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmap shared \
  -o 'jsonpath={.metadata.uid}:{.metadata.annotations.meta\.helm\.sh/release-name}:{.metadata.annotations.meta\.helm\.sh/release-namespace}:{.data.owner}:{.metadata.annotations.helm\.sh/resource-policy}{"\n"}'
```

Only `keep` should disappear. To prove `second` can now remove the lab object, uninstall it:

```sh
HELM_DRIVER=secret helm uninstall second --kube-context "${CONTEXT:?}" -n "${NS:?}"
```

```sh
kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmap shared \
  -o 'jsonpath={.metadata.uid}:{.metadata.annotations.meta\.helm\.sh/release-name}:{.metadata.annotations.meta\.helm\.sh/release-namespace}:{.data.owner}:{.metadata.annotations.helm\.sh/resource-policy}{"\n"}'
```

This time `NotFound` for `shared` is expected because you removed its current owner.

## C. Repeat with Nelm, without keep

Set `NS=transfer-nelm`. Use Nelm for both releases in this namespace.

```sh
kubectl --context "${CONTEXT:?choose a disposable context}" create namespace "${NS:?choose a new namespace}"
```

```sh
nelm release install -r first --set own=true --kube-context "${CONTEXT:?}" -n "${NS:?}" --release-storage secret ./transfer
```

```sh
kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmap shared \
  -o 'jsonpath={.metadata.uid}:{.metadata.annotations.meta\.helm\.sh/release-name}:{.metadata.annotations.meta\.helm\.sh/release-namespace}:{.data.owner}:{.metadata.annotations.helm\.sh/resource-policy}{"\n"}'
```

```sh
nelm release install -r second --force-adoption --set own=true --kube-context "${CONTEXT:?}" -n "${NS:?}" --release-storage secret ./transfer
```

```sh
kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmap shared \
  -o 'jsonpath={.metadata.uid}:{.metadata.annotations.meta\.helm\.sh/release-name}:{.metadata.annotations.meta\.helm\.sh/release-namespace}:{.data.owner}:{.metadata.annotations.helm\.sh/resource-policy}{"\n"}'
```

Expect the original UID followed by `:second:transfer-nelm:second:`. Now drop `shared` from `first`:

```sh
nelm release install -r first --set own=false --kube-context "${CONTEXT:?}" -n "${NS:?}" --release-storage secret ./transfer
```

```sh
kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmap shared \
  -o 'jsonpath={.metadata.uid}:{.metadata.annotations.meta\.helm\.sh/release-name}:{.metadata.annotations.meta\.helm\.sh/release-namespace}:{.data.owner}:{.metadata.annotations.helm\.sh/resource-policy}{"\n"}'
```

The line should be unchanged. Remove the object through its new owner:

```sh
nelm release uninstall -r second --kube-context "${CONTEXT:?}" -n "${NS:?}" --release-storage secret
```

```sh
kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmap shared \
  -o 'jsonpath={.metadata.uid}:{.metadata.annotations.meta\.helm\.sh/release-name}:{.metadata.annotations.meta\.helm\.sh/release-namespace}:{.data.owner}:{.metadata.annotations.helm\.sh/resource-policy}{"\n"}'
```

Expect `NotFound` for `shared` after uninstalling `second`.

Discard the disposable cluster and working directory when done. These cases cover ordinary ConfigMaps in one namespace, not persistent data, hooks, rollbacks or controller-managed releases.

</details>
