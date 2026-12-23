<!-- Generated from docs-src/cookbook/helm-release-size-limit by task cookbook:generate -->

# Helm can't save a release: the Secret exceeds 1 MiB

```text
Error: UPGRADE FAILED: create: failed to create: Secret "sh.helm.release.v1.example.v2" is invalid: data: Too long: may not be more than 1048576 bytes
```

**Check the Secret name.** `sh.helm.release.v1.example.v2` stores revision 2 of the Helm release `example`. Even if every resource in the chart fits, the **release record** can still exceed 1 MiB on install or upgrade. Kubernetes may also report [`must have at most 1048576 bytes`](https://github.com/helm/helm/issues/11464).

If the error names a **Secret or ConfigMap from your chart**, reduce or split that object. SQL can store an oversized **release record**, but it doesn't change the Kubernetes limit on an individual Secret or ConfigMap.

## What made the release too large?

Helm stores the chart, supplied values and rendered manifests together. It compresses and base64-encodes the release before writing the Secret. Neither the chart archive size nor the length of the rendered YAML tells you whether a revision fits.

- **Check the package.** Run `tar -tvzf chart.tgz` on the packaged chart. Look for large files such as build artifacts or nested archives. Even files that no template reads can end up in the release. Exclude them with [`.helmignore`](https://helm.sh/docs/chart_template_guide/helm_ignore_file/) and repackage the chart.
- **Compare the values and rendered manifests** with the last working revision. Look for additions such as large CRD schemas or data embedded in several ConfigMaps. Run `helm template` locally with the same values as the failed deployment. The output can contain credentials.

**Don't prune history to make room.** Each revision has its own Secret. Deleting revision 1 or lowering `--history-max` can't shrink revision 2. Switching to ConfigMap storage doesn't help either: it has the same 1 MiB limit.

## If the release still doesn't fit

| If you need to… | You can… |
| --- | --- |
| Upgrade components independently | Split the chart into separate Helm releases, for example one for CRDs and one for the application. |
| Keep one release and continue using Helm | Use [Helm's SQL storage backend](https://helm.sh/docs/topics/advanced/#sql-storage-backend). Switching drivers doesn't migrate existing history. |
| Keep one release in Kubernetes | Use [Nelm multipart storage](https://github.com/werf/nelm/pull/857). No database or chart changes are required. |

## Keep one release in Kubernetes with Nelm

Nelm uses the standard Helm format when a revision fits in one Secret. Otherwise, it keeps the metadata in the release Secret and splits the data across additional Secrets.

> [!WARNING]
> **After writing a multipart revision, use Nelm for upgrades, rollbacks and uninstall.** Helm can list the release and show its history, but it can't reassemble the parts. For example, `helm uninstall` can update the release record without removing the workload.

For a release you manage directly with Helm, retry with `nelm release install` using the same release name, namespace, chart and values. If a controller manages the release, it must support multipart storage too.

<details>
<summary>Example: reproduce the Helm error and upgrade the same release with Nelm</summary>

## Create the chart

This Bash example uses Helm 4 and `kubectl`. Each ConfigMap contains 512 KiB of data.

```sh
mkdir -p demo demo/templates
cat >demo/Chart.yaml <<'YAML'
apiVersion: v2
name: release-size
version: 0.1.0
YAML
cat >demo/templates/pieces.yaml <<'YAML'
{{ range $i := until (int .Values.pieces) }}
---
apiVersion: v1
kind: ConfigMap
metadata:
  name: piece-{{ $i }}
data:
  payload: '{{ range $j := until 8192 }}{{ printf "%d:%d" $i $j | sha256sum }}{{ end }}'
{{ end }}
YAML
```

```sh
helm template example ./demo --set pieces=3 > rendered.yaml
wc -c rendered.yaml
```

```text
1573242 rendered.yaml
```

## Reproduce the failed upgrade

Set `CONTEXT` to your test context and `NS` to a new namespace, for example `release-size`. Continue only if namespace creation succeeds.

```sh
kubectl --context "$CONTEXT" create namespace "$NS"
```

```text
namespace/release-size created
```

Install the chart with one ConfigMap (output abbreviated):

```sh
helm install example ./demo --set pieces=1 --kube-context "$CONTEXT" -n "$NS"
```

```text
STATUS: deployed
REVISION: 1
```

Upgrade to three ConfigMaps:

```sh
helm upgrade example ./demo --set pieces=3 --kube-context "$CONTEXT" -n "$NS"
```

```text
Error: UPGRADE FAILED: create: failed to create: Secret "sh.helm.release.v1.example.v2" is invalid: data: Too long: may not be more than 1048576 bytes
```

Kubernetes rejected the Secret for revision 2. The original ConfigMap and revision 1 are still in place:

```sh
kubectl --context "$CONTEXT" -n "$NS" get configmaps -l app.kubernetes.io/managed-by=Helm -o name
```

```text
configmap/piece-0
```

```sh
kubectl --context "$CONTEXT" -n "$NS" get secrets -l name=example \
  -o custom-columns=NAME:.metadata.name,STATUS:.metadata.labels.status
```

```text
NAME                            STATUS
sh.helm.release.v1.example.v1   deployed
```

To stop here, remove the release with Helm. To try Nelm, **skip this command**.

```sh
helm uninstall example --kube-context "$CONTEXT" -n "$NS"
```

```text
release "example" uninstalled
```

## Upgrade the same release with Nelm

Retry with a build of Nelm 2 that supports multipart storage (output abbreviated):

```sh
nelm release install -r example -n "$NS" --kube-context "$CONTEXT" --set pieces=3 ./demo
```

```text
Stored revision 2 of release "example" in multipart format: 808 KiB in 2 parts (resources: 1, archive: 1)
```

Nelm reports the combined size of the compressed parts. The original Helm record also included the overhead of base64 encoding.

```sh
kubectl --context "$CONTEXT" -n "$NS" get configmaps -l app.kubernetes.io/managed-by=Helm -o name
```

```text
configmap/piece-0
configmap/piece-1
configmap/piece-2
```

```sh
kubectl --context "$CONTEXT" -n "$NS" get secrets -l name=example \
  -o custom-columns=NAME:.metadata.name,STATUS:.metadata.labels.status
```

```text
NAME                                          STATUS
nelm.release.v1.example.v2.archive.part-0     <none>
nelm.release.v1.example.v2.resources.part-0   <none>
sh.helm.release.v1.example.v1                 superseded
sh.helm.release.v1.example.v2                 deployed
```

The `sh.helm.…v2` Secret holds the revision status. The two `nelm.…part-0` Secrets hold the data.

## Roll back to one ConfigMap

Roll back to revision 1 (output abbreviated):

```sh
nelm release rollback -r example -n "$NS" --kube-context "$CONTEXT" 1
```

```text
Succeeded rollback of release "example" (namespace: "release-size")
```

```sh
kubectl --context "$CONTEXT" -n "$NS" get configmaps -l app.kubernetes.io/managed-by=Helm -o name
```

```text
configmap/piece-0
```

```sh
kubectl --context "$CONTEXT" -n "$NS" get secrets -l name=example \
  -o custom-columns=NAME:.metadata.name,STATUS:.metadata.labels.status
```

```text
NAME                                          STATUS
nelm.release.v1.example.v2.archive.part-0     <none>
nelm.release.v1.example.v2.resources.part-0   <none>
sh.helm.release.v1.example.v1                 superseded
sh.helm.release.v1.example.v2                 superseded
sh.helm.release.v1.example.v3                 deployed
```

Revision 3 fits in one Secret again. Revision 2 is still in the history, so use Nelm to uninstall the release (output abbreviated):

```sh
nelm release uninstall -r example -n "$NS" --kube-context "$CONTEXT"
```

```text
Uninstalled release "example" (namespace: "release-size")
```

</details>
