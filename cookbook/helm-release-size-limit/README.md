<!-- Generated from docs-src/cookbook/helm-release-size-limit by task cookbook:generate -->

# Helm can't save a release: the Secret exceeds 1 MiB

A Helm upgrade can fail with this error:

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

In Bash, create a chart that generates 512 KiB per ConfigMap:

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

Render three ConfigMaps and measure the YAML in bytes:

```sh
helm template example ./demo --set pieces=3 > rendered.yaml
wc -c rendered.yaml
```

Output:

```text
1573242 rendered.yaml
```

## Reproduce the failed upgrade

Create a namespace for the example:

```sh
kubectl create namespace release-size
```

Output:

```text
namespace/release-size created
```

Install the chart with one ConfigMap using Helm 4:

```sh
helm install example ./demo -n release-size --set pieces=1
```

Output (abbreviated):

```text
STATUS: deployed
REVISION: 1
```

Upgrade to three ConfigMaps:

```sh
helm upgrade example ./demo -n release-size --set pieces=3
```

Output:

```text
Error: UPGRADE FAILED: create: failed to create: Secret "sh.helm.release.v1.example.v2" is invalid: data: Too long: may not be more than 1048576 bytes
```

Check that the original ConfigMap is still there:

```sh
kubectl get configmap piece-0 -n release-size
```

Output:

```text
NAME      DATA   AGE
piece-0   1      0s
```

## Upgrade the same release with Nelm

Retry the upgrade with Nelm 2 using a build that supports multipart storage:

```sh
nelm release install -r example -n release-size --set pieces=3 ./demo
```

Output (abbreviated):

```text
Stored revision 2 of release "example" in multipart format: 808 KiB in 2 parts (resources: 1, archive: 1)
```

Nelm reports the combined size of the compressed parts. The original Helm record also included the overhead of base64 encoding.

List the release Secrets:

```sh
kubectl get secrets -n release-size -o name
```

Output:

```text
secret/nelm.release.v1.example.v2.archive.part-0
secret/nelm.release.v1.example.v2.resources.part-0
secret/sh.helm.release.v1.example.v1
secret/sh.helm.release.v1.example.v2
```

One Secret belongs to revision 1. Revision 2 uses the other three: one for the release metadata and two for the data.

## Deploy a smaller revision

Deploy the chart again with one ConfigMap:

```sh
nelm release install -r example -n release-size --set pieces=1 ./demo
```

Output (abbreviated):

```text
Succeeded release "example" (namespace: "release-size")
```

Check how Nelm stored revision 3:

```sh
kubectl get secrets -n release-size -o name
```

Output:

```text
secret/nelm.release.v1.example.v2.archive.part-0
secret/nelm.release.v1.example.v2.resources.part-0
secret/sh.helm.release.v1.example.v1
secret/sh.helm.release.v1.example.v2
secret/sh.helm.release.v1.example.v3
```

Revision 3 fits in a single Secret again. The parts for revision 2 remain in the release history.

Uninstall the release with Nelm:

```sh
nelm release uninstall -r example -n release-size
```

Output (abbreviated):

```text
Uninstalled release "example" (namespace: "release-size")
```

</details>
