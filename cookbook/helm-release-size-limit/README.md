<!-- Generated from docs-src/cookbook/helm-release-size-limit by task cookbook:generate -->

# Helm release exceeds the 1 MiB Secret limit

## Problem

Helm fails to install or upgrade a release with an error like this:

```text
Error: UPGRADE FAILED: create: failed to create: Secret "sh.helm.release.v1.example.v2" is invalid: data: Too long: may not be more than 1048576 bytes
```

**Check the name of the rejected object.** `sh.helm.release.v1.example.v2` is Helm's Secret for revision 2 of the release `example`. If the error names a Secret or ConfigMap from your chart instead, reduce or split that object. Changing release storage won't help in that case.

By default, Helm stores the chart, supplied values and rendered manifests together in one Secret per revision. Even if every resource fits individually, the compressed, base64-encoded release can exceed 1 MiB. Deleting older revisions or lowering `--history-max` won't make the new revision smaller.

## Solutions

### Reduce the release size

Check the packaged chart with `tar -tvzf chart.tgz`. Helm includes files even if no template uses them. If you find build artifacts or old chart archives, exclude them with [`.helmignore`](https://helm.sh/docs/chart_template_guide/helm_ignore_file/), repackage the chart and retry with Helm.

If the package looks right, compare the values and rendered manifests with the last working revision. Keep `helm template` output private: it can contain credentials. Large CRD schemas or data embedded in several ConfigMaps can account for the increase. If you need all that data, choose one of the following options.

### Keep one release in Kubernetes with Nelm

Nelm can [split a release across several Secrets](https://github.com/werf/nelm/pull/857) without changing the chart or requiring a database. It does this automatically when a revision no longer fits in a single Secret.

> [!WARNING]
> **After writing a multipart revision, use Nelm for upgrades, rollbacks and uninstall.** Helm can display the release metadata but can't reassemble the parts. For example, `helm uninstall` can update the release record without removing the workload.

If you manage the release directly with Helm, keep the same release name, namespace, chart and values. For example, if this upgrade failed:

```sh
helm upgrade example ./chart -n apps -f prod.yaml
```

Retry it with a Nelm build that supports multipart storage:

```sh
nelm release install -r example -n apps --values prod.yaml ./chart
```

`nelm release install` upgrades the existing release. If a controller manages your release, it must support multipart storage too.

### Split the chart into separate Helm releases

If you can deploy components independently, give each its own release. For example, you can manage CRDs separately from the application. Each release gets its own storage limit, but you now need to coordinate the order of upgrades.

### Use Helm's SQL storage backend

If you need to keep one release and continue managing it with Helm, [store the release in PostgreSQL](https://helm.sh/docs/topics/advanced/#sql-storage-backend) instead of a Kubernetes Secret. Switching drivers doesn't migrate existing release history. The ConfigMap driver has the same 1 MiB limit as the Secret driver.

## Example

<details>
<summary>Reproduce the failed Helm upgrade and retry it with Nelm</summary>

### Create the chart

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

### Reproduce the failed upgrade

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

### Upgrade the same release with Nelm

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

### Deploy a smaller revision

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
