<!-- Generated from docs-src/cookbook/helm-release-size-limit by task cookbook:generate -->

# Helm release exceeds the 1 MiB Secret limit

## Problem

Helm fails to install or upgrade a release with an error like this:

```text
Error: UPGRADE FAILED: create: failed to create: Secret "sh.helm.release.v1.example.v2" is invalid: data: Too long: may not be more than 1048576 bytes
```

By default, Helm stores each release revision in a separate Kubernetes Secret. The Secret contains the chart, supplied values and rendered manifests, compressed and base64-encoded. Even if every resource fits individually, the release can exceed the 1 MiB limit. Switching to ConfigMap storage won't help: the same limit applies.

In this error, `sh.helm.release.v1.example.v2` is Helm's record of revision 2 of the release `example`. If the error names a Secret or ConfigMap **from your chart** instead, reduce or split that object.

## Solutions

### Reduce the release size

Check the contents of the packaged chart with `tar -tvzf chart.tgz`. Helm includes files even when no template reads them. For example, if you find an old archive named `backup.tgz` at the root of the chart, add this line to [`.helmignore`](https://helm.sh/docs/chart_template_guide/helm_ignore_file/):

```text
backup.tgz
```

Repackage the chart and retry with Helm.

To find out where the space goes, run [helm-release-size-analyzer](https://github.com/jkroepke/helm-release-size-analyzer) with your chart and values, for example `helm-release-size-analyzer analyze ./chart -f prod.yaml --output table`. Compare the `chart`, `config` and `manifest` rows. They show sizes before compression, not the size of the stored Secret.

Deleting older revisions or lowering `--history-max` won't shrink the new revision: it has its own Secret.

### Keep one release in Kubernetes with Nelm

Use a Nelm build with [multipart storage](https://github.com/werf/nelm/pull/857). Nelm automatically splits oversized revisions across several Kubernetes Secrets. You still manage one release, without a database, extra configuration or changes to the chart. Revisions that fit in one Secret keep the standard Helm format.

> [!IMPORTANT]
> **Helm compatibility:** Helm can list multipart releases and show their history, but it can't reassemble the parts. Once the history contains a multipart revision, use Nelm for upgrades, rollbacks and uninstall. If a controller manages the release, it must support multipart storage too.

If this Helm upgrade failed:

```sh
helm upgrade example ./chart -n release-size -f prod.yaml
```

Use `nelm release install` to upgrade the same release:

```sh
nelm release install -r example -n release-size --values prod.yaml ./chart
```

### Split the chart into separate Helm releases

If you can deploy components independently, give each its own release. Each gets its own storage limit, but you now manage separate release histories. For example, if you split out the CRDs, install them before deploying the resources that depend on them.

### Use Helm's SQL storage backend

To keep a single release and continue managing it with Helm, [store the release in PostgreSQL](https://helm.sh/docs/topics/advanced/#sql-storage-backend) instead of a Kubernetes Secret. Switching drivers doesn't migrate existing release history.

## Example

<details>
<summary>Reproduce the failed Helm upgrade and retry it with Nelm</summary>

### Create the chart

In Bash, create a chart that generates 512 KiB per ConfigMap:

```sh
mkdir -p chart chart/templates

cat >chart/Chart.yaml <<'YAML'
apiVersion: v2
name: release-size
version: 0.1.0
YAML

cat >chart/templates/pieces.yaml <<'YAML'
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
helm install example ./chart -n release-size --set pieces=1
```

Output (abbreviated):

```text
STATUS: deployed
REVISION: 1
```

Upgrade to four ConfigMaps:

```sh
helm upgrade example ./chart -n release-size --set pieces=4
```

Output:

```text
Error: UPGRADE FAILED: create: failed to create: Secret "sh.helm.release.v1.example.v2" is invalid: data: Too long: may not be more than 1048576 bytes
```

### Upgrade the same release with Nelm

Retry the upgrade with Nelm:

```sh
nelm release install -r example -n release-size --set pieces=4 ./chart
```

Output (abbreviated):

```text
Stored revision 2 of release "example" in multipart format: 1.1 MiB in 3 parts (resources: 2, archive: 1)
```

List the release Secrets:

```sh
kubectl get secrets -n release-size -o name
```

Output:

```text
secret/nelm.release.v1.example.v2.archive.part-0
secret/nelm.release.v1.example.v2.resources.part-0
secret/nelm.release.v1.example.v2.resources.part-1
secret/sh.helm.release.v1.example.v1
secret/sh.helm.release.v1.example.v2
```

For revision 2, `sh.helm.release.v1.example.v2` holds the metadata. The three `nelm.*` Secrets hold the 1.1 MiB of compressed data.

### Deploy a smaller revision

Deploy the chart again with one ConfigMap:

```sh
nelm release install -r example -n release-size --set pieces=1 ./chart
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
secret/nelm.release.v1.example.v2.resources.part-1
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
