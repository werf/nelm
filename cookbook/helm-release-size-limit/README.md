<!-- Generated from docs-src/cookbook/helm-release-size-limit by task cookbook:generate -->

# Helm can't save a release: the Secret exceeds 1 MiB

```text
Error: UPGRADE FAILED: create: failed to create: Secret "sh.helm.release.v1.example.v2" is invalid: data: Too long: may not be more than 1048576 bytes
```

**Check the Secret name.** `sh.helm.release.v1.example.v2` is Helm's record of revision 2 of the release `example`. Every resource in the chart can be valid and the upgrade can still fail because the **release** doesn't fit in one Secret. The same limit applies on install. The error can also read [`must have at most 1048576 bytes`](https://github.com/helm/helm/issues/11464).

If the error names a Secret or ConfigMap **from your chart**, reduce or split that object instead. Changing how Helm stores the release won't help. `Request entity too large: limit is 3145728` is a different error about the size of the API request.

## Check what went into the new revision

1. **Check the last successful deployment.** Look at `helm history` and the live resources in the intended namespace. If Kubernetes rejected revision 2, the Secret for revision 1 still describes the old deployment. Leave that Secret in place so the old revision remains available for rollback.
2. **Compare the chart packages.** List the files in the new package with `tar -tvzf chart.tgz` (substitute your archive name) and compare them with the last working package. Look for an archive, build output or another large file that doesn't belong in the chart. Even a file that no template reads can end up in the release. Exclude it in [`.helmignore`](https://helm.sh/docs/chart_template_guide/helm_ignore_file/), rebuild the package and check its contents before retrying with Helm.
3. **Compare the values and rendered resources.** Look for large changes such as new CRD schemas or data embedded in several ConfigMaps. Render the chart with `helm template` using the release name, namespace and values from the failed deployment. Keep the output private: it can contain credentials.

Helm stores the chart, supplied values and rendered manifests together. It compresses and base64-encodes the release before writing the Secret. Neither the package size nor the length of the rendered YAML tells you whether the revision fits.

**Don't prune history to make room.** The limit applies to each Secret separately. Lowering `--history-max` or deleting revision 1 can't shrink revision 2. ConfigMap storage has the same 1 MiB limit, and changing etcd's request limit doesn't change Kubernetes' validation of Secret data.

## If the release still doesn't fit

| Deployment constraint | Option |
| --- | --- |
| You can upgrade components independently. | Split the chart into separate Helm releases. For example, if you move CRDs into their own release, decide which release will manage them before removing them from the original chart. |
| You need one release and must keep using Helm. | Consider [Helm's SQL storage backend](https://helm.sh/docs/topics/advanced/#sql-storage-backend). You'll need a database and a plan for migrating existing history. Changing the driver alone doesn't move it. |
| You need one release stored in Kubernetes. | Use [Nelm multipart storage](https://github.com/werf/nelm/pull/857) if you can manage subsequent revisions with Nelm. |

## Keep one release in Kubernetes with Nelm

Nelm uses the standard Helm format for revisions that fit. For a larger revision, it keeps the release metadata in one Secret and automatically splits the compressed data across additional Secrets. Nelm splits the stored data by bytes, so even a single manifest can span multiple Secrets without changing the resource itself.

> [!WARNING]
> **After writing a multipart revision, use Nelm for upgrades, rollbacks and uninstall.** Helm can display the metadata in `helm list` and `helm history`, but it can't reassemble the parts. For example, `helm uninstall` can update the release record without removing the workload. This also matters after rolling back to a smaller revision: the multipart revision is still in the history.

Before switching, try **path B** in the disposable lab below with the Nelm build you intend to use. Check that the upgrade creates a `multipart-head` Secret and that rollback and cleanup succeed. If a controller manages the release, make sure it can use the same storage format. Don't run a second client against a release the controller is still reconciling.

For the actual upgrade, keep the same cluster, release name, namespace and storage driver. Pass the intended chart and all required values explicitly to `nelm release install`; Nelm doesn't implicitly reuse values from the previous revision. After the upgrade, verify that the new revision is deployed and the live resources match the intended changes.

<details>
<summary>Reproduce the failed upgrade and try multipart storage on a disposable cluster</summary>

## Create the test chart

Use an empty directory, a POSIX shell and Helm 4. The chart generates three ConfigMaps, each with a 512 KiB payload. The test data varies so it won't compress down to a few kilobytes.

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

Expect about 1.5 MiB of YAML in `rendered.yaml`. This step runs locally. It doesn't test release storage.

## Install one ConfigMap, then upgrade to three

Use `kubectl` and a **disposable cluster**. Set `CONTEXT` to its exact kubeconfig context name and `NS` to a new namespace in this shell. For example, for a disposable kind cluster named `lab`, set `CONTEXT=kind-lab` and `NS=release-size`. Run each block separately. Stop if namespace creation fails.

```sh
kubectl --context "${CONTEXT:?choose a disposable context}" create namespace "${NS:?choose a new namespace}"
```

Install revision 1 with one ConfigMap:

```sh
HELM_DRIVER=secret helm install example ./demo --set pieces=1 --kube-context "${CONTEXT:?}" -n "${NS:?}"
```

Upgrade the same release to three ConfigMaps. This command **should fail**:

```sh
HELM_DRIVER=secret helm upgrade example ./demo --set pieces=3 --kube-context "${CONTEXT:?}" -n "${NS:?}"
```

Check for `sh.helm.release.v1.example.v2`, `Too long` and `1048576` together. If the upgrade succeeds or fails for another reason, stop. The rest of the example assumes Kubernetes rejected the release Secret.

```sh
kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmaps -o name
kubectl --context "$CONTEXT" -n "$NS" get secrets -l name=example -L version,status,werf.io/release-role,werf.io/release-group
```

Expect `piece-0` and a deployed revision 1, but no revision 2. The namespace may contain unrelated ConfigMaps. Choose **one** of the following paths.

### A. Stop here and clean up with Helm

If you haven't written a multipart revision, remove the test release with Helm. Skip path B.

```sh
HELM_DRIVER=secret helm uninstall example --kube-context "${CONTEXT:?}" -n "${NS:?}"
```

### B. Upgrade, roll back and clean up with Nelm

For this lab, the [Nelm 2 beta channel](https://github.com/werf/nelm/blob/main/trdl_channels.yaml) includes multipart storage. If you use another build, verify support in this disposable cluster before using it for an existing release. From this step on, use **only Nelm** to change or uninstall this release. Pass the same chart and values as in the failed upgrade:

```sh
nelm release install -r example -n "${NS:?}" --kube-context "${CONTEXT:?}" --release-storage secret --set pieces=3 ./demo
```

```sh
kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmaps -o name
kubectl --context "$CONTEXT" -n "$NS" get secrets -l name=example -L version,status,werf.io/release-role,werf.io/release-group
```

Expect `piece-0`, `piece-1` and `piece-2`. Revision 2 should be deployed. Look for a `multipart-head` Secret and `part` Secrets in both the `resources` and `archive` groups.

Roll back to revision 1 and check what changed:

```sh
nelm release rollback -r example -n "${NS:?}" --kube-context "${CONTEXT:?}" --release-storage secret 1
```

```sh
kubectl --context "${CONTEXT:?}" -n "${NS:?}" get configmaps -o name
kubectl --context "$CONTEXT" -n "$NS" get secrets -l name=example -L version,status,werf.io/release-role,werf.io/release-group
```

Only `piece-0` remains from the chart. Rollback creates revision 3 with the contents of revision 1. It fits in one Secret again, but the parts for revision 2 remain in the history.

Remove the test release and its history with Nelm:

```sh
nelm release uninstall -r example -n "${NS:?}" --kube-context "${CONTEXT:?}" --release-storage secret
```

After either path, discard the disposable cluster and the temporary working directory.

</details>
