
<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="resources/images/nelm-logo-white.svg">
    <source media="(prefers-color-scheme: light)" srcset="resources/images/nelm-logo-black.svg">
    <img alt="Nelm logo" src="resources/images/nelm-logo-white.svg" height="70">
  </picture>
</p>

<!-- <p align="center">
  <a href="https://pkg.go.dev/github.com/werf/nelm/v2"><img src="https://pkg.go.dev/badge/github.com/werf/nelm/v2.svg" alt="Go Reference"></a>
  <a href="https://qlty.sh/gh/werf/projects/nelm"><img src="https://qlty.sh/gh/werf/projects/nelm/coverage.svg" alt="Code Coverage" /></a>
</p> -->

**Nelm** is a Helm 4 alternative. It is a Kubernetes deployment tool that manages Helm Charts and deploys them to Kubernetes. It is also the deployment engine of [werf](https://github.com/werf/werf). Nelm does everything that Helm does, but better, and even quite some on top of it. Nelm is based on an improved and partially rewritten Helm codebase, to introduce:

* `terraform plan`-like capabilities with two-stage deployment support;
* improved CRD management;
* out-of-the-box secrets management;
* advanced resource ordering capabilities;
* advanced resource lifecycle capabilities;
* improved resource state/error tracking;
* continuous printing of logs, events, resource statuses, and errors during deployment;
* resource patching to modify chart resources without forking the chart;
* powerful out-of-the-box linting and validation;
* fixed hundreds of Helm bugs, e.g. ["no matches for kind Deployment in version apps/v1beta1"](https://github.com/helm/helm/issues/7219);
* performance and stability improvements and more.

The Nelm goal is to provide a modern alternative to Helm, with long-standing issues fixed and many new major features introduced. Nelm moves fast, but our focus remains on Helm Chart and Release compatibility, to ease the migration from Helm.

Nelm is production-ready: as the werf deployment engine, it was battle-tested across thousands of projects for years.

For GitOps, [nelm-operator](https://github.com/werf/nelm-operator) deploys charts with Nelm continuously from `Release` custom resources in the cluster, and works alongside Flux and Argo CD.

![install](resources/images/nelm-release-install.png)

## Table of Contents

<!-- START doctoc generated TOC please keep comment here to allow auto update -->
<!-- DON'T EDIT THIS SECTION, INSTEAD RE-RUN doctoc TO UPDATE -->

- [Install](#install)
- [Quickstart](#quickstart)
- [CLI overview](#cli-overview)
- [Helm compatibility](#helm-compatibility)
- [Key features](#key-features)
  - [Advanced resource ordering](#advanced-resource-ordering)
  - [Advanced resource lifecycle capabilities](#advanced-resource-lifecycle-capabilities)
  - [Resource state tracking](#resource-state-tracking)
  - [Printing logs and events during deploy](#printing-logs-and-events-during-deploy)
  - [Release planning and two-stage deployment workflow support](#release-planning-and-two-stage-deployment-workflow-support)
  - [Encrypted values and encrypted files](#encrypted-values-and-encrypted-files)
  - [Improved CRD management](#improved-crd-management)
  - [Render and diff patches](#render-and-diff-patches)
  - [Resource validation](#resource-validation)
  - [TypeScript charts](#typescript-charts)
- [Usage](#usage)
  - [Encrypted values files](#encrypted-values-files)
  - [Encrypted arbitrary files](#encrypted-arbitrary-files)
  - [Encrypted values and files compatibility](#encrypted-values-and-files-compatibility)
  - [Render patches](#render-patches)
  - [Diff patches](#diff-patches)
  - [Plan display patches](#plan-display-patches)
- [Reference](#reference)
  - [`werf.io/weight` annotation](#werfioweight-annotation)
  - [`werf.io/deploy-dependency-<id>` annotation](#werfiodeploy-dependency-id-annotation)
  - [`werf.io/delete-dependency-<id>` annotation](#werfiodelete-dependency-id-annotation)
  - [`werf.io/ownership` annotation](#werfioownership-annotation)
  - [`werf.io/deploy-on` annotation](#werfiodeploy-on-annotation)
  - [`werf.io/delete-on` annotation](#werfiodelete-on-annotation)
  - [`werf.io/delete-policy` annotation](#werfiodelete-policy-annotation)
  - [`werf.io/resource-policy` annotation](#werfioresource-policy-annotation)
  - [`werf.io/delete-propagation` annotation](#werfiodelete-propagation-annotation)
  - [`werf.io/triggers-release` annotation](#werfiotriggers-release-annotation)
  - [`werf.io/track-termination-mode` annotation](#werfiotrack-termination-mode-annotation)
  - [`werf.io/fail-mode` annotation](#werfiofail-mode-annotation)
  - [`werf.io/failures-allowed-per-replica` annotation](#werfiofailures-allowed-per-replica-annotation)
  - [`werf.io/no-activity-timeout` annotation](#werfiono-activity-timeout-annotation)
  - [`werf.io/sensitive` annotation](#werfiosensitive-annotation)
  - [`werf.io/sensitive-paths` annotation](#werfiosensitive-paths-annotation)
  - [`werf.io/log-regex` annotation](#werfiolog-regex-annotation)
  - [`werf.io/log-regex-for-<container_name>` annotation](#werfiolog-regex-for-container_name-annotation)
  - [`werf.io/log-regex-skip` annotation](#werfiolog-regex-skip-annotation)
  - [`werf.io/log-regex-skip-for-<container_name>` annotation](#werfiolog-regex-skip-for-container_name-annotation)
  - [`werf.io/skip-logs` annotation](#werfioskip-logs-annotation)
  - [`werf.io/skip-logs-for-containers` annotation](#werfioskip-logs-for-containers-annotation)
  - [`werf.io/show-logs-only-for-number-of-replicas` annotation](#werfioshow-logs-only-for-number-of-replicas-annotation)
  - [`werf.io/show-logs-only-for-containers` annotation](#werfioshow-logs-only-for-containers-annotation)
  - [`werf.io/show-service-messages` annotation](#werfioshow-service-messages-annotation)
  - [`werf_secret_file` function](#werf_secret_file-function)
  - [`dump_debug` function](#dump_debug-function)
  - [`printf_debug` function](#printf_debug-function)
  - [`include_debug` function](#include_debug-function)
  - [`tpl_debug` function](#tpl_debug-function)
  - [`patches.yaml` file](#patchesyaml-file)
- [Feature gates](#feature-gates)
  - [`NELM_FEAT_PERIODIC_STACK_TRACES` environment variable](#nelm_feat_periodic_stack_traces-environment-variable)
  - [`NELM_FEAT_ADOPT_DECKHOUSE_CONTROLLER_FIELDS` environment variable](#nelm_feat_adopt_deckhouse_controller_fields-environment-variable)
- [More documentation](#more-documentation)
- [Limitations](#limitations)
- [Contributing](#contributing)
- [Special thanks](#special-thanks)
- [Future plans](#future-plans)

<!-- END doctoc generated TOC please keep comment here to allow auto update -->

## Install

Follow instructions on [GitHub Releases](https://github.com/werf/nelm/releases). Upgrading from Nelm v1? See the [migration guide](docs/migration-v1-to-v2.md).

Nelm is also published as container images to `registry.werf.io/werf/nelm` and `ghcr.io/werf/nelm`.

Tags: `<group>[-<channel>][-<os>]` and `<version>[-<os>]` (e.g., `2`, `2-stable`, `2-stable-ubuntu`, `2.4.0`), where `<os>` is `alpine` (default) or `ubuntu`. Tags with the `-node` suffix (e.g., `2-node`, `2-stable-node`, `latest-node`) point to the Ubuntu image with Node.js for rendering TypeScript charts.

## Quickstart

1. Create a directory for a new chart:
    ```bash
    mkdir mychart
    cd mychart
    ```

1. Create `Chart.yaml` with the following content:
    ```yaml
    apiVersion: v2
    name: mychart
    version: 1.0.0
    dependencies:
    - name: cert-manager
      version: 1.13.3
      repository: https://charts.jetstack.io
    ```

1. Generate `Chart.lock`:
    ```bash
    nelm chart dependency download
    ```

1. Create `values.yaml` with the following content:
    ```yaml
    cert-manager:
      installCRDs: true
      startupapicheck:
        enabled: false
    ```

1. Deploy the first release:
    ```bash
    nelm release install -n myproject -r myproject
    ```

1. Plan the second release with an increased number of replicas, where only a single field in a single Deployment will be updated:
    ```bash
    nelm release plan install -n myproject -r myproject --set cert-manager.replicaCount=2
    ```

1. Deploy the second release, where only the Deployment will be updated:
    ```bash
    nelm release install -n myproject -r myproject --set cert-manager.replicaCount=2
    ```
   
## CLI overview

```yaml
Release commands:
  release install                    Deploy a chart to Kubernetes.
  release rollback                   Rollback to a previously deployed release.
  release plan install               Plan a release install to Kubernetes.
  release uninstall                  Uninstall a Helm Release from Kubernetes.
  release history                    Show release history.
  release list                       List all deployed releases.
  release get                        Get information about a deployed release.
  release plan show                  Show plan artifact planned changes.

Chart commands:
  chart lint                         Lint a chart.
  chart render                       Render a chart.
  chart download                     Download a chart from a repository.
  chart upload                       Upload a chart archive to a repository.
  chart copy                         Copy a chart with its images.
  chart pack                         Pack a chart into an archive to distribute via a repository.

Secret commands:
  chart secret key create            Create a new chart secret key.
  chart secret values-file edit      Interactively edit encrypted values file.
  chart secret values-file encrypt   Encrypt values file and print result to stdout.
  chart secret values-file decrypt   Decrypt values file and print result to stdout.
  chart secret file edit             Interactively edit encrypted file.
  chart secret file encrypt          Encrypt file and print result to stdout.
  chart secret file decrypt          Decrypt file and print result to stdout.

Dependency commands:
  chart dependency download          Download chart dependencies from Chart.lock.
  chart dependency update            Update Chart.lock and download chart dependencies.

Repo commands:
  chart repo add                     Set up a new chart repository.
  chart repo remove                  Remove a chart repository.
  chart repo update                  Update info about available charts for all chart repositories.
  chart repo login                   Log in to an OCI registry with charts.
  chart repo logout                  Log out from an OCI registry with charts.

TypeScript commands:
  chart ts init                      Initialize the files needed to render manifests using TypeScript.
  chart ts build                     Build TypeScript chart.

Other commands:
  completion bash                    Generate the autocompletion script for bash
  completion fish                    Generate the autocompletion script for fish
  completion powershell              Generate the autocompletion script for powershell
  completion zsh                     Generate the autocompletion script for zsh
  version                            Show version.
```

The full list of options of every command is in the [CLI reference](docs/reference.md).
   
## Helm compatibility

Nelm is built upon the Helm codebase with some parts of Helm reimplemented. It is backward-compatible with Helm Charts and Helm Releases.

Helm Charts can be deployed by Nelm with no changes. All the obscure Helm Chart features, such as `lookup` functions, are supported.

To store release information, Nelm uses Helm Releases. You can deploy the same release with Helm and Nelm interchangeably, and it will work just fine. No migration needed from/to Helm.

Nelm has a different CLI layout, flags and environment variables, but we largely support all the same features as Helm.

Helm plugins support is not planned due to technical difficulties with the Helm plugins API. Instead, we intend to implement functionality of the most useful plugins natively, like we already did with `nelm release plan install` and `nelm chart secret`.

Generally, the migration from Helm to Nelm should be as simple as changing Helm commands to Nelm commands in your CI, for example:

| Helm command | Nelm command equivalent |
| -------- | ------- |
| `helm upgrade --install --atomic --wait -n myns myrls ./chart` | `nelm release install --auto-rollback -n myns -r myrls ./chart` |
| `helm uninstall -n myns myrls` | `nelm release uninstall -n myns -r myrls` |
| `helm template ./chart` | `nelm chart render ./chart` |
| `helm dependency build` | `nelm chart dependency download` |

## Key features

### Advanced resource ordering

The resource deployment subsystem of Helm is rewritten from scratch in Nelm. During the deployment, Nelm builds the Directed Acyclic Graph (DAG) of all operations we want to perform in the cluster to do the release, then the DAG is executed. The DAG allowed us to implement advanced resource ordering capabilities, such as:
* The `werf.io/weight` annotation: similar to `helm.sh/hook-weight`, but also works for non-hook resources. Resources with the same weight deployed in parallel.
* The `werf.io/deploy-dependency-<id>` annotation: do not deploy the annotated resource until the dependency is present or ready. Works for both release resources and external cluster resources (e.g. resources created by a third-party operator). This is the most powerful and effective way to enforce deployment order in Nelm.
* The `werf.io/delete-dependency-<id>` annotation: do not delete the annotated resource until the dependency is absent. Works for both release resources and external cluster resources.
* Helm Hooks and their weights are supported, too.

![ordering](resources/images/graph.png)

### Advanced resource lifecycle capabilities

Helm doesn't offer any resource lifecycle capabilities, except `helm.sh/resource-policy: keep` and `helm.sh/hook-delete-policy` for Hooks. On top of these, Nelm offers the following:
* The `werf.io/delete-policy` annotation. Inspired by `helm.sh/hook-delete-policy`, but works for any resource. Set `before-creation` to always recreate the resource, `before-creation-if-immutable` to only recreate if the resource is immutable, `succeeded` or `failed` to delete the resource on success or failure. 
* The `werf.io/ownership` annotation. `anyone` allows to get Hook-like behavior for regular resources: don't delete the resource if it is removed from the Chart or when the whole release is removed, and never check or apply release annotations.
* The `werf.io/deploy-on` annotation. Inspired by `helm.sh/hook`. Render and deploy the resource only on install/upgrade/rollback/uninstall in a pre/main/post stage.
* The `werf.io/delete-on` annotation. Delete resources removed from the chart after the selected pre/main/post deployment stage. Also applies to release uninstall.
* The `werf.io/resource-policy` annotation. Inspired by `helm.sh/resource-policy`, but adds more options: set `skip-create`, `skip-update`, `skip-recreate` or `skip-delete` to skip the corresponding operation.
* The `werf.io/triggers-release` annotation. Set `false` to never create a new release only because of changes in this resource, e.g. to keep a Job with `werf.io/delete-policy: before-creation` from breaking skipping of up-to-date releases.

These annotations make Helm Hooks obsolete: regular resources can do all the same things now.

### Resource state tracking

Nelm has powerful resource tracking built from the ground up, much more advanced than what Helm has:
* Reliable detection of resources readiness, presence, absence or failures.
* Standard Kubernetes Resources have their own smart status trackers.
* Popular Custom Resources have hand-crafted rules to detect their statuses.
* For unknown Custom Resources, we heuristically determine their readiness by analyzing their status fields. Works for most Custom Resources. No false positives.
* The table with statuses, errors, and other info about currently tracked resources is printed every few seconds during the deployment.

![tracking](resources/images/nelm-release-install.gif)

### Printing logs and events during deploy

During the deployment, Nelm finds Pods of deploying resources and periodically prints their container logs. With annotation `werf.io/show-service-messages: "true"`, resource events are also printed. Can be configured with CLI flags and annotations.

### Release planning and two-stage deployment workflow support

`nelm release plan install` shows exactly what's going to happen in the cluster on the next release. It shows diffs between the current and to-be resource versions, utilizing robust dry-run Kubernetes Server-Side Apply capabilities.

![planning](resources/images/nelm-release-plan-install.png)

To ensure that these exact changes will be applied during the release install, you can utilize a two-stage deployment workflow:

1. **Plan:** Generate, review, and save a plan artifact using the `--save-plan` flag:
```
nelm release plan install -n myns -r myrls --save-plan=plan.gz
```
2. **Review:** Show the changes saved in the plan artifact again at any time, e.g. in another CI job:
```
nelm release plan show plan.gz
```
3. **Apply:** Perform the release install rapidly using the pre-generated reviewed plan:
```
nelm release install -n myns -r myrls --use-plan=plan.gz
```

### Encrypted values and encrypted files

`nelm chart secret` commands manage encrypted values files such as `secret-values.yaml` or encrypted arbitrary files like `secret/mysecret.txt`. These files are decrypted in-memory during templating and can be used in templates as `.Values.my.secret.value` and `{{ werf_secret_file "mysecret.txt" }}`, respectively.

### Improved CRD management

CRDs from the `crds/` directory of the chart deployed not only on the very first release install, but also on release upgrades. Also, CRDs not only can be created, but can be updated as well.

### Render and diff patches

Nelm can patch chart resources with jq after rendering, using `patches.yaml` of the chart or files passed with the `--patches` option. There are three kinds of patches:
* Render patches modify resources before deploy, similar to Helm's `--post-renderer`. Use them to change what the chart doesn't let you configure, without forking it.
* Diff patches don't change what is deployed: they make Nelm ignore changes in the patched fields when deciding whether to update a resource. Use them to avoid needless updates caused by fields that change on every render or are modified in the cluster.
* Plan display patches only change how the `nelm release plan install` diff is displayed: they hide the patched fields from the diff without affecting what is deployed or updated.

### Resource validation

Before deploying, Nelm validates rendered resources against the Kubernetes JSON schemas and a catalog of popular CRD schemas, both embedded into the Nelm binary, so validation works offline. Validation runs in `nelm release install`, `nelm release plan install`, `nelm release rollback` and `nelm chart lint`. Use `--resource-validation-skip` to skip some resources, `--resource-validation-extra-schema` to add your own schema sources, or `--no-resource-validation` to turn validation off.

### TypeScript charts

Charts can render manifests with TypeScript code from the `ts/` directory of the chart, in addition to or instead of Go templates in `templates/`. `nelm chart ts init` adds the TypeScript boilerplate to a chart, `nelm chart ts build` bundles the code into `ts/dist/bundle.js`, and `nelm chart pack` bundles it automatically.

### Releases larger than 1 MiB

Helm's Secret/ConfigMap-based release storage has a size limit of 1 MiB. But Nelm automatically stores a release in multipart format if its encoded size exceeds 1 MiB. Releases that fit within the limit use the standard Helm format.

Multipart releases are **partially compatible with Helm**. They appear in `helm list` and `helm history`, but `helm upgrade` or `helm rollback` will fail. So you can't use Helm and Nelm interchangeably with big Release.

## Usage

Nelm-specific features are described below. For general documentation, see [Helm docs](https://helm.sh/docs/) and [werf docs](https://werf.io/docs/v2/usage/deploy/overview.html).

### Encrypted values files

Values files can be encrypted and stored in a Helm chart or a git repo. Such values files are decrypted in-memory during templating.

Create a secret key:
```bash
export NELM_SECRET_KEY="$(nelm chart secret key create)"
```

Create a new secret-values file:
```bash
nelm chart secret values-file edit secret-values.yaml
```
... with the following content:
```yaml
password: verysecurepassword123
```

Reference encrypted value in Helm templates:
```yaml
password: {{ .Values.password }}
```

Render the chart:
```bash
nelm chart render
```
```yaml
password: verysecurepassword123
```

NOTE: `$NELM_SECRET_KEY` (or the `--secret-key` option) must be set for any command that encrypts/decrypts secrets, including `nelm chart render`, unless `--no-decrypt-secrets` is specified.

`secret-values.yaml` of the chart is used by default. Encrypted values files outside the chart can be passed with the `--secret-values` option.

### Encrypted arbitrary files

Arbitrary files can be encrypted and stored in the `secret/` directory of a Helm chart. Such files are decrypted in-memory during templating.

Create a secret key:
```bash
export NELM_SECRET_KEY="$(nelm chart secret key create)"
```

Create a new secret file:
```bash
nelm chart secret file edit secret/config.yaml
```
... with the following content:
```yaml
user: john-doe
password: verysecurepassword123
```

Reference encrypted secret in Helm templates:
```yaml
config: {{ werf_secret_file "config.yaml" | nindent 4 }}
```

Render the chart:
```bash
nelm chart render
```
```yaml
config:
  user: john-doe
  password: verysecurepassword123
```

### Encrypted values and files compatibility

Since Nelm v2.0.0-alpha.1, secrets are encrypted with AES-GCM, and each value in an encrypted values file keeps its YAML type: `port: 8080` stays a number, `enabled: true` stays a boolean. Secrets encrypted by older versions are still read as before.

Older Nelm versions can't decrypt secrets encrypted by newer ones and fail, e.g. with a `decode file ...` error for a secret values file. Once a secret values file or a secret file is written by a newer version (`edit` or `encrypt`), every Nelm that reads it, including CI jobs, must be upgraded as well. Release plans saved with a secret key are always encrypted in the new format, so applying them needs a newer Nelm too.

Values encrypted by older versions don't store their type, so they are always read as strings: `port: 8080` becomes `port: "8080"`, which may fail `values.schema.json` validation or change template logic. Re-encrypting them, e.g. by decrypting and encrypting the file again, doesn't help, because the type is already lost. The only way to restore the type is to re-enter the value: open the file with `nelm chart secret values-file edit` and remove the quotes, e.g. change `"8080"` to `8080`. Only the values you change are re-encrypted, the others keep their old encryption. When loading secret values files, Nelm warns about old-format values that look like numbers or booleans (`nelm chart render` shows warnings only with `--log-level warning` or a more verbose level).

### Render patches

Render patches change chart resources without editing the chart, e.g. resources of a third-party subchart.

Create `patches.yaml` in the root of the chart:
```yaml
renderPatches:
- match:
    kinds: [Deployment, StatefulSet]
    charts: [redis]
  patch: .spec.template.spec.priorityClassName = $Values.redisPriorityClass
```

Render the chart:
```bash
nelm chart render --set redisPriorityClass=high-priority
```
```yaml
kind: StatefulSet
# ...
spec:
  template:
    spec:
      priorityClassName: high-priority
```

`$Values` here are the values of the parent chart that ships `patches.yaml`, not of the `redis` subchart.

Render and diff patches can also be stored outside the chart, in a file of the same format:
```bash
nelm release install -n myns -r myrls --patches ../ops-patches.yaml ./chart
```

### Diff patches

Diff patches make Nelm ignore changes in fields that differ on every deploy or are changed in the cluster by someone else, so that such changes alone don't update the resource. When the resource is updated for another reason, the patched fields are deployed as rendered.

Create `patches.yaml` in the root of the chart:
```yaml
diffPatches:
- match:
    kinds: [Deployment]
  patch: del(.spec.template.metadata.annotations."example.com/deployed-at")
```

Here, a change of the `example.com/deployed-at` annotation alone, e.g. a timestamp rendered anew on every deploy, no longer updates the Deployment and restarts its Pods.

### Plan display patches

Plan display patches hide noisy fields from the release plan diff. They don't change what is deployed and don't affect whether a resource is updated.

Create `patches.yaml` in the root of the chart:
```yaml
planDisplayPatches:
- match:
    kinds: [ExternalSecret]
  patch: del(.metadata.annotations."force-sync")
```

A plan display patch is applied to both the current and the new version of a resource only when the release plan diff is built. If the patched fields were the only difference, the resource is shown under `Other changes` as `<hidden insignificant changes>` instead of a full diff. Like other patches, plan display patches can also be stored in a file passed with `--patches`.

## Reference

Nelm-specific features are described below. For general documentation, see [Helm docs](https://helm.sh/docs/) and [werf docs](https://werf.io/docs/v2/usage/deploy/overview.html).

### `werf.io/weight` annotation 

This annotation works the same as `helm.sh/hook-weight`, but can be used for both hooks and non-hook resources. Resources with the same weight are grouped together, then the groups deployed one after the other, from low to high weight. Resources in the same group are deployed in parallel. This annotation has higher priority than `helm.sh/hook-weight`, but lower than `werf.io/deploy-dependency-<id>`.

Example:
```yaml
werf.io/weight: "10"
werf.io/weight: "-10"
```
Format:
```
werf.io/weight: "<any number>"
```
Default:
```
0
```

### `werf.io/deploy-dependency-<id>` annotation 

The resource will deploy only after all of its dependencies are satisfied. It waits until the specified resource is just `present` or is also `ready`. It serves as a more powerful alternative to hooks and `werf.io/weight`. This annotation has higher priority than `werf.io/weight` and `helm.sh/hook-weight`. This annotation has no effect on internal (release) dependencies if the resource on which we depend upon is outside the stage (pre, main, post, ...) of the resource with the annotation.

If `external=true` or `external=auto` (default) and the dependency is not found in the release, then the dependency is treated as external to the release: `name`, `kind` and `version` must be specified.

If `external` is omitted and `name`, `kind` or `version` is missing, the dependency is treated as internal.

Example:
```yaml
werf.io/deploy-dependency-db: state=ready,kind=StatefulSet,name=postgres
werf.io/deploy-dependency-app: state=present,kind=Deployment,group=apps,version=v1,name=app,namespace=app
werf.io/deploy-dependency-secret: state=ready,kind=Secret,version=v1,name=my-vault-secret,external=true
```
Format:
```
werf.io/deploy-dependency-<anything>: state=ready|present[,name=<name>][,namespace=<namespace>][,kind=<kind>][,group=<group>][,version=<version>][,external=auto|true|false]
```

### `werf.io/delete-dependency-<id>` annotation

The resource will be deleted only after all of its dependencies are satisfied. It waits until the specified resource is `absent`. This annotation has no effect on internal (release) dependencies if the resource on which we depend upon is outside the stage (pre, main, post, ...) of the resource with the annotation.

If `external=true` or `external=auto` (default) and the dependency is not found in the release, then the dependency is treated as external to the release: `name`, `kind` and `version` must be specified.

If `external` is omitted and `name`, `kind` or `version` is missing, the dependency is treated as internal.

Example:
```yaml
werf.io/delete-dependency-db: state=absent,kind=StatefulSet,name=postgres
werf.io/delete-dependency-app: state=absent,kind=Deployment,group=apps,version=v1,name=app,namespace=app
werf.io/delete-dependency-secret: state=absent,kind=Secret,version=v1,name=my-vault-secret,external=true
```
Format:
```
werf.io/delete-dependency-<anything>: state=absent[,name=<name>][,namespace=<namespace>][,kind=<kind>][,group=<group>][,version=<version>][,external=auto|true|false]
```



### `werf.io/ownership` annotation 

Inspired by Helm hooks. Sets the ownership of the resource. `release` means that the resource is deleted if removed from the chart or when the release is uninstalled, and release annotations of the resource are applied/validated during deploy. `anyone` means the opposite: resource is never deleted on uninstall or when removed from the chart, and release annotations are not applied/validated during deploy.

Example:
```yaml
werf.io/ownership: anyone
```
Format:
```
werf.io/ownership: anyone|release
```
Default:
```
"release" for general resources, "anyone" for hooks, CRDs from "crds/" directory and the release Namespace
```

### `werf.io/deploy-on` annotation 

Inspired by `helm.sh/hook`. Render the resource for deployment only on the specified deploy types and stages. `delete` stands for release uninstall. Has precedence over `helm.sh/hook`.

Beware that with `werf.io/ownership: release` if the resource is rendered for install, but, for example, not for upgrade, then it is going to be deployed on install, but then deleted on upgrade, so you might want to consider `werf.io/ownership: anyone`.

Example:
```yaml
werf.io/deploy-on: pre-install,upgrade
```
Format:
```
werf.io/deploy-on: [pre-install][,install][,post-install][,pre-upgrade][,upgrade][,post-upgrade][,pre-rollback][,rollback][,post-rollback][,pre-delete][,delete][,post-delete]
```
Default:
```
"install,upgrade,rollback" for general resources, populated from "helm.sh/hook" for hooks
```

### `werf.io/delete-on` annotation

Sets the deletion stage separately for each deploy type. Applies when a resource is removed from the chart or the release is uninstalled. Deletion runs after the corresponding pre, main or post deployment stage completes. Only one stage per deploy type is allowed. Doesn't affect deletions caused by `werf.io/delete-policy` or `helm.sh/hook-delete-policy`.

Example:
```yaml
werf.io/delete-on: post-upgrade,post-rollback
```
Format:
```
werf.io/delete-on: [pre-install|install|post-install][,pre-upgrade|upgrade|post-upgrade][,pre-rollback|rollback|post-rollback][,pre-delete|delete|post-delete]
```
Default:
```
before everything else on install, upgrade and rollback, "delete" on uninstall
```

### `werf.io/delete-policy` annotation 

Inspired by `helm.sh/hook-delete-policy`. Controls resource deletions during resource deployment. `before-creation` means always recreate the resource, `before-creation-if-immutable` means recreate the resource only when its update fails because an immutable field changed (for example, `field is immutable` for a Job selector, or `updates to statefulset spec for fields other than ... are forbidden` for a StatefulSet), `succeeded` means delete the resource at the end of the current deployment stage if the resource was successfully deployed, `failed` means delete the resource if its readiness check failed. Has precedence over `helm.sh/hook-delete-policy`.

Example:
```yaml
werf.io/delete-policy: before-creation,succeeded
```
Format:
```
werf.io/delete-policy: [before-creation][,before-creation-if-immutable][,succeeded][,failed]
```
Default:
```
nothing for general resources (unless Job, then "before-creation-if-immutable"), mapped from "helm.sh/hook-delete-policy" for hooks ("before-creation" if it is not set either)
```

### `werf.io/resource-policy` annotation

Inspired by `helm.sh/resource-policy`. Define which operations Nelm may perform on the resource — creation, update, recreation and deletion. Has precedence over `helm.sh/resource-policy`. Allowed values:
* `skip-create`: don't create the resource if it is absent in the cluster.
* `skip-update`: don't update the resource if it is already present in the cluster.
* `skip-recreate`: don't recreate the resource.
* `skip-delete`: don't delete the resource if it is removed from the chart or when the release is uninstalled.
* `keep`: a Helm-compatible alias for `skip-delete`.

Recreations caused by `werf.io/delete-policy` or `helm.sh/hook-delete-policy` are skipped by `skip-recreate`, and deletions caused by them are skipped by `skip-delete`.

`skip-create`, `skip-update` and `skip-recreate` only work if set in the chart, while `skip-delete` also works if set on the resource in the cluster.

Example:
```yaml
werf.io/resource-policy: skip-update,skip-delete
```
Format:
```
werf.io/resource-policy: [skip-create][,skip-update][,skip-recreate][,skip-delete][,keep]
```
Default:
```
nothing for general resources, "skip-delete" for the release Namespace, mapped from "helm.sh/resource-policy" if set
```

### `werf.io/delete-propagation` annotation

Set the deletion propagation policy for the resource. `Foreground` means delete the resource after deleting all of its dependents, `Background` means delete the resource immediately, and delete all of its dependents in the background, and `Orphan` means delete the resource, but leave all of its dependents untouched.

Example:
```yaml
werf.io/delete-propagation: Background
```
Format:
```
werf.io/delete-propagation: Foreground|Background|Orphan
```
Default:
```
the value of the --delete-propagation option, which defaults to Background
```

### `werf.io/triggers-release` annotation

Set to `false` so that the resource never causes a new release on its own. When deciding whether the release is up to date and can be skipped, Nelm ignores changes in the manifest of such a resource and all operations on it: creation, update, recreation (e.g. caused by `werf.io/delete-policy: before-creation` or by the default delete policy of Hooks), deletion and readiness tracking. If there are no other resource changes, then readiness tracking of other unchanged resources is ignored too, e.g. of resources that such a resource depends on. If the release is deployed for any other reason (other resources, values or notes changed, the previous release failed, there is no previous release yet, ...), then the resource is deployed as usual.

Useful for Jobs that should only run when something else is deployed, e.g. database migrations, initialization, backups or notifications. Without this annotation a Job with `werf.io/delete-policy: before-creation` is recreated on every deploy, so the release is never skipped.

Beware that adding such a resource to the chart, removing it from the chart, or the resource being absent in the cluster (e.g. deleted by `werf.io/delete-policy: succeeded` or by `ttlSecondsAfterFinished`) doesn't trigger a release either: the resource will be created or deleted with the next release. Values are always compared as a whole, so changing values used only by such a resource still triggers a release. Changing the value of the annotation itself triggers a release.

Example:
```yaml
werf.io/triggers-release: "false"
```
Format:
```
werf.io/triggers-release: "true"|"false"
```
Default:
```
"true"
```

### `werf.io/track-termination-mode` annotation 

Configure when to stop resource readiness tracking:
* `WaitUntilResourceReady`: wait until the resource is `ready`.
* `NonBlocking`: don't wait until the resource is `ready`.

Example:
```yaml
werf.io/track-termination-mode: NonBlocking
```
Format:
```
werf.io/track-termination-mode: WaitUntilResourceReady|NonBlocking
```
Default:
```
WaitUntilResourceReady
```

### `werf.io/fail-mode` annotation 

Configure what should happen when errors during tracking for the resource exceeded `werf.io/failures-allowed-per-replica`:
* `FailWholeDeployProcessImmediately`: fail the release.
* `IgnoreAndContinueDeployProcess`: do nothing.

Example:
```yaml
werf.io/fail-mode: IgnoreAndContinueDeployProcess
```
Format:
```
werf.io/fail-mode: FailWholeDeployProcessImmediately|IgnoreAndContinueDeployProcess
```
Default:
```
FailWholeDeployProcessImmediately
```

### `werf.io/failures-allowed-per-replica` annotation 

Set the number of allowed errors per replica during resource tracking. The number is multiplied by `spec.replicas`, if the resource has it. When exceeded, act according to `werf.io/fail-mode`. Has no effect on Jobs and on resources with `restartPolicy: Never` in the Pod template: no errors are allowed for them.

Example:
```yaml
werf.io/failures-allowed-per-replica: "0"
```
Format:
```
werf.io/failures-allowed-per-replica: "<any positive number or zero>"
```
Default:
```
1 for Deployment, StatefulSet, DaemonSet and Flagger Canary, 0 for others
```

### `werf.io/no-activity-timeout` annotation 

Take it as a resource tracking error if no new events or resource updates are received during resource tracking for the specified time. Has no effect on Deployments, StatefulSets, DaemonSets, Jobs, Pods and Flagger Canaries, which have their own trackers.

Example:
```yaml
werf.io/no-activity-timeout: 8m30s
```
Format ([more info](https://pkg.go.dev/time#ParseDuration)):
```
werf.io/no-activity-timeout: <golang duration>
```
Default:
```
4m
```

### `werf.io/sensitive` annotation 

DEPRECATED. Use `werf.io/sensitive-paths` instead.

Hide sensitive field values in diffs. `"true"` hides the values of `data.*` and `stringData.*` only — all other fields, the field keys themselves and metadata stay visible. Hidden values are replaced with a placeholder showing the value size (bytes or entries) and a short hash.

`"false"` disables this automatic hiding, unless a non-empty `werf.io/sensitive-paths` annotation is also set, which takes precedence.

To hide sensitive values in other fields (e.g. custom spec fields) use `werf.io/sensitive-paths` with explicit JSONPath expressions. The `--show-sensitive-diffs` option of `nelm release plan install` and `nelm release plan show` disables hiding entirely.

Example:
```yaml
werf.io/sensitive: "true"
```
Format:
```
werf.io/sensitive: "true|false"
```
Default:
```
"false", but for "v1/Secret" — "true"
```

### `werf.io/sensitive-paths` annotation 

Hide the values of resource fields that match the specified comma-separated JSONPath expressions. Replaces (not extends) the default list of hidden fields and overrides `werf.io/sensitive`, including `werf.io/sensitive: "false"`. If no expressions are specified, `werf.io/sensitive` or the resource type's default behavior applies. Include `$.data.*` and `$.stringData.*` when adding custom paths to keep Secret data redacted, as in the example below.

The `--show-sensitive-diffs` option of `nelm release plan install` and `nelm release plan show` disables hiding entirely.

Example:
```yaml
werf.io/sensitive-paths: "$.spec.template.spec.containers[*].env[*].value,$.data.*,$.stringData.*"
```
Format:
```
werf.io/sensitive-paths: <JSONPath>,<JSONPath>,...
```

### `werf.io/log-regex` annotation 

Only show log lines that match the specified regex.

Example:
```yaml
werf.io/log-regex: ".*ERR|err|WARN|warn.*"
```
Format ([more info](https://github.com/google/re2/wiki/Syntax)):
```
werf.io/log-regex: <re2 regex>
```

### `werf.io/log-regex-for-<container_name>` annotation 

For the specified container, only show log lines that match the specified regex.

Example:
```yaml
werf.io/log-regex-for-backend: ".*ERR|err|WARN|warn.*"
```
Format ([more info](https://github.com/google/re2/wiki/Syntax)):
```
werf.io/log-regex-for-backend: <re2 regex>
```

### `werf.io/log-regex-skip` annotation 

Don't show log lines that match the specified regex.

Example:
```yaml
werf.io/log-regex-skip: ".*TRACE|trace|DEBUG|debug.*"
```
Format ([more info](https://github.com/google/re2/wiki/Syntax)):
```
werf.io/log-regex-skip: <re2 regex>
```

### `werf.io/log-regex-skip-for-<container_name>` annotation 

For the specified container, exclude log lines that match the specified regex.

Example:
```yaml
werf.io/log-regex-skip-for-backend: ".*ERR|err|WARN|warn.*"
```
Format ([more info](https://github.com/google/re2/wiki/Syntax)):
```
werf.io/log-regex-skip-for-backend: <re2 regex>
```

### `werf.io/skip-logs` annotation 

Don't print container logs during resource tracking.

Example:
```yaml
werf.io/skip-logs: "true"
```
Format:
```
werf.io/skip-logs: "true|false"
```
Default:
```
false
```

### `werf.io/skip-logs-for-containers` annotation 

Don't print logs for specified containers during resource tracking.

Example:
```yaml
werf.io/skip-logs-for-containers: "backend,frontend"
```
Format:
```
werf.io/skip-logs-for-containers: <container_name>[,<container_name>...]
```

### `werf.io/show-logs-only-for-number-of-replicas` annotation 

Print logs only for the specified number of replicas during resource tracking. We print logs only for a single replica by default to avoid excessive log output and to optimize resource usage.

Example:
```yaml
werf.io/show-logs-only-for-number-of-replicas: "999"
```
Format:
```
werf.io/show-logs-only-for-number-of-replicas: "<any positive number or zero>"
```
Default:
```
1
```

### `werf.io/show-logs-only-for-containers` annotation 

Print logs only for specified containers during resource tracking.

Example:
```yaml
werf.io/show-logs-only-for-containers: "backend,frontend"
```
Format:
```
werf.io/show-logs-only-for-containers: <container_name>[,<container_name>...]
```

### `werf.io/show-service-messages` annotation 

Show resource events during resource tracking.

Example:
```yaml
werf.io/show-service-messages: "true"
```
Format:
```
werf.io/show-service-messages: "true|false"
```
Default:
```
false
```

### `werf_secret_file` function 

Read the specified secret file from the `secret/` directory of the Helm chart.

Example:
```
config: {{ werf_secret_file "config.yaml" | nindent 4 }}
```
Format:
```
{{ werf_secret_file "<filename, relative to secret/ dir>" }}
```

### `dump_debug` function 

If the log level is `debug`, then pretty-dumps the passed value to the logs. Handles just fine any kind of complex types, including .Values, or even root context. Never prints to the templating output.

Example:
```
{{ dump_debug $ }}
```
Format:
```
{{ dump_debug "<value of any type>" }}
```

### `printf_debug` function 

If the log level is `debug`, then prints the result to the logs. Never prints to the templating output.

Example:
```
{{ printf_debug "myval: %s" .Values.myval }}
```
Format:
```
{{ printf_debug "<format string>" <args...> }}
```

### `include_debug` function 

Works exactly like the `include` function, but if the log level is `debug`, then also prints various include-related debug information to the logs. Useful for debugging complex includes/defines.

Example:
```
{{ include_debug "mytemplate" . }}
```
Format:
```
{{ include_debug "<template name>" <context> }}
```

### `tpl_debug` function 

Works exactly like the `tpl` function, but if the log level is `debug`, then also prints various tpl-related debug information to the logs. Useful for debugging complex tpl templates.

Example:
```
{{ tpl_debug "{{ .Values.myval }}" . }}
```
Format:
```
{{ tpl_debug "<template string>" <context> }}
```

### `patches.yaml` file

Defines render patches, which modify the rendered resources before deploy, diff patches, which are applied to both the current and the to-be versions of a resource only when Nelm compares them to decide whether to update it, and plan display patches, which are applied to both versions only when the release plan diff is built.

A patch receives the whole resource and must return exactly one object. A render patch can't change `apiVersion`, `kind`, `name` or `namespace` of the resource. Render patches can use `$Values`, `$Release`, `$Chart` and `$Capabilities`: the same data as in the templates of the chart that ships `patches.yaml` (of the top-level chart for `--patches` files). Diff and plan display patches can't use these variables.

A resource matches if all specified `match` fields match:
* `/.../` values are regular expressions that must match the whole value (case-sensitive); other values are compared literally, case-insensitively for `kinds`, `groups` and `versions`.
* `labels` and `annotations` match if the resource has all of them with the same values.
* `charts` matches the name (or alias, if set) of the chart the resource is rendered from, or its path from the top-level chart, e.g. `app/charts/redis`.

`patches.yaml` applies only to resources of its chart, including subcharts; `--patches` files apply to all resources. Patches are applied in order, each to the result of the previous one: subcharts first, then the parent chart, then `--patches` files. `--no-default-patches` ignores `patches.yaml` of all charts. `nelm release rollback` and `nelm release uninstall` apply only diff patches.

Example:
```yaml
renderPatches:
- match:
    kinds: [Deployment]
    names: [/backend-.*/]
  patch: .metadata.labels.team = $Values.team
diffPatches:
- match:
    kinds: [ConfigMap]
    labels:
      app: backend
  patch: del(.data."generated-at")
planDisplayPatches:
- match:
    kinds: [ExternalSecret]
  patch: del(.metadata.annotations."force-sync")
```
Format:
```
renderPatches:
- match:
    names: [<name or /regexp/>, ...]
    namespaces: [<namespace or /regexp/>, ...]
    groups: [<group or /regexp/>, ...]
    versions: [<version or /regexp/>, ...]
    kinds: [<kind or /regexp/>, ...]
    charts: [<chart name, alias, path or /regexp/>, ...]
    labels: {<key>: <value>, ...}
    annotations: {<key>: <value>, ...}
  patch: <jq program>
diffPatches:
- <same as renderPatches>
planDisplayPatches:
- <same as renderPatches>
```

## Feature gates

Feature gates of Nelm v1 that became the default behavior in Nelm v2, such as `NELM_FEAT_PREVIEW_V2`, `NELM_FEAT_REMOTE_CHARTS`, `NELM_FEAT_NATIVE_RELEASE_LIST`, `NELM_FEAT_NATIVE_RELEASE_UNINSTALL` and `NELM_FEAT_MORE_DETAILED_EXIT_CODE_FOR_PLAN`, no longer exist: setting them only prints a warning. The same applies to `NELM_FEAT_TYPESCRIPT`: TypeScript charts are enabled by default.

### `NELM_FEAT_PERIODIC_STACK_TRACES` environment variable

Every few seconds print stack traces of all goroutines. Useful for debugging purposes.

Example:
```shell
export NELM_FEAT_PERIODIC_STACK_TRACES=true
nelm release install -n myproject -r myproject
```

### `NELM_FEAT_ADOPT_DECKHOUSE_CONTROLLER_FIELDS` environment variable

Adopt managed fields owned by the legacy `deckhouse-controller` field manager (the pre-Nelm Helm 3 engine). Unsafe if any resource still has hook-owned `deckhouse-controller` entries.

Example:
```shell
export NELM_FEAT_ADOPT_DECKHOUSE_CONTROLLER_FIELDS=true
nelm release install -n myproject -r myproject
```

## More documentation

For documentation on regular Helm features, see [Helm docs](https://helm.sh/docs/). A lot of useful documentation can be found in [werf docs](https://werf.io/docs/v2/usage/deploy/overview.html).

All commands and their options are described in the [CLI reference](docs/reference.md).

## Limitations

* Nelm requires Server-Side Apply enabled in Kubernetes. It is enabled by default since Kubernetes 1.16. In Kubernetes 1.14-1.15 it can be enabled, but disabled by default. Kubernetes 1.13 and older doesn't have Server-Side Apply, thus Nelm won't work with it.
* *Helm sometimes uses Values from the previous Helm release to deploy a new release*. This is to make Helm easier to use without a proper CI/CD process. This is dangerous, goes against IaC and this is not what users expect. Nelm will never do this: what you explicitly pass via `--values` and `--set` options will be merged with chart values files, then applied to the cluster, as expected.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md).

## Special thanks

- Helm developers for the Helm codebase that Nelm is built upon.
- [@DmitryBochkarev](https://github.com/DmitryBochkarev) for the [TypeScript support](https://github.com/werf/nelm/pull/502) in charts.
- [@kuzaxak](https://github.com/kuzaxak) for the [werf.io/sensitive-paths](https://github.com/werf/nelm/pull/364) annotation.

## Future plans

- [x] Nelm CLI.
- [x] Nelm v1.
- [x] Refactor, stabilize.
- [x] Advanced resource lifecycle management.
- [x] Advanced Kubeconform-based local validation.
- [x] Nelm v2.
- [x] Migration to Helm v4.
- [x] The [Nelm operator](https://github.com/werf/nelm-operator), which can integrate with ArgoCD/Flux ([#494](https://github.com/werf/nelm/issues/494)).
- [x] An alternative to Helm templating: TypeScript charts ([#54](https://github.com/werf/nelm/issues/54)).
- [x] Resource patching support ([#115](https://github.com/werf/nelm/issues/115)).
- [ ] DRY values.yaml files ([#495](https://github.com/werf/nelm/issues/495)).
- [ ] Downloading charts directly from Git.
- [ ] Nelmfile.
