<!-- START doctoc generated TOC please keep comment here to allow auto update -->
<!-- DON'T EDIT THIS SECTION, INSTEAD RE-RUN doctoc TO UPDATE -->

- [Commands Overview](#commands-overview)
  - [Release commands](#release-commands)
  - [Chart commands](#chart-commands)
  - [Secret commands](#secret-commands)
  - [Dependency commands](#dependency-commands)
  - [Repo commands](#repo-commands)
  - [TypeScript commands](#typescript-commands)
  - [Other commands](#other-commands)
- [Commands](#commands)
  - [release install](#release-install)
  - [release rollback](#release-rollback)
  - [release plan install](#release-plan-install)
  - [release uninstall](#release-uninstall)
  - [release history](#release-history)
  - [release list](#release-list)
  - [release get](#release-get)
  - [release plan show](#release-plan-show)
  - [chart lint](#chart-lint)
  - [chart render](#chart-render)
  - [chart download](#chart-download)
  - [chart upload](#chart-upload)
  - [chart copy](#chart-copy)
  - [chart pack](#chart-pack)
  - [chart secret key create](#chart-secret-key-create)
  - [chart secret values-file edit](#chart-secret-values-file-edit)
  - [chart secret values-file encrypt](#chart-secret-values-file-encrypt)
  - [chart secret values-file decrypt](#chart-secret-values-file-decrypt)
  - [chart secret file edit](#chart-secret-file-edit)
  - [chart secret file encrypt](#chart-secret-file-encrypt)
  - [chart secret file decrypt](#chart-secret-file-decrypt)
  - [chart dependency download](#chart-dependency-download)
  - [chart dependency update](#chart-dependency-update)
  - [chart repo add](#chart-repo-add)
  - [chart repo remove](#chart-repo-remove)
  - [chart repo update](#chart-repo-update)
  - [chart repo login](#chart-repo-login)
  - [chart repo logout](#chart-repo-logout)
  - [chart ts init](#chart-ts-init)
  - [chart ts build](#chart-ts-build)
  - [completion bash](#completion-bash)
  - [completion fish](#completion-fish)
  - [completion powershell](#completion-powershell)
  - [completion zsh](#completion-zsh)
  - [version](#version)
- [Feature Gates](#feature-gates)
  - [NELM_FEAT_PERIODIC_STACK_TRACES](#nelm_feat_periodic_stack_traces)
  - [NELM_FEAT_ADOPT_DECKHOUSE_CONTROLLER_FIELDS](#nelm_feat_adopt_deckhouse_controller_fields)

<!-- END doctoc generated TOC please keep comment here to allow auto update -->

## Commands Overview

### Release commands

- [`nelm release install`](#release-install) — Deploy a chart to Kubernetes\.
- [`nelm release rollback`](#release-rollback) — Rollback to a previously deployed release\.
- [`nelm release plan install`](#release-plan-install) — Plan a release install to Kubernetes\.
- [`nelm release uninstall`](#release-uninstall) — Uninstall a Helm Release from Kubernetes\.
- [`nelm release history`](#release-history) — Show release history\.
- [`nelm release list`](#release-list) — List all deployed releases\.
- [`nelm release get`](#release-get) — Get information about a deployed release\.
- [`nelm release plan show`](#release-plan-show) — Show plan artifact planned changes\.

### Chart commands

- [`nelm chart lint`](#chart-lint) — Lint a chart\.
- [`nelm chart render`](#chart-render) — Render a chart\.
- [`nelm chart download`](#chart-download) — Download a chart from a repository\.
- [`nelm chart upload`](#chart-upload) — Upload a chart archive to a repository\.
- [`nelm chart copy`](#chart-copy) — Copy a chart with its images\.
- [`nelm chart pack`](#chart-pack) — Pack a chart into an archive to distribute via a repository\.

### Secret commands

- [`nelm chart secret key create`](#chart-secret-key-create) — Create a new chart secret key\.
- [`nelm chart secret values-file edit`](#chart-secret-values-file-edit) — Interactively edit encrypted values file\.
- [`nelm chart secret values-file encrypt`](#chart-secret-values-file-encrypt) — Encrypt values file and print result to stdout\.
- [`nelm chart secret values-file decrypt`](#chart-secret-values-file-decrypt) — Decrypt values file and print result to stdout\.
- [`nelm chart secret file edit`](#chart-secret-file-edit) — Interactively edit encrypted file\.
- [`nelm chart secret file encrypt`](#chart-secret-file-encrypt) — Encrypt file and print result to stdout\.
- [`nelm chart secret file decrypt`](#chart-secret-file-decrypt) — Decrypt file and print result to stdout\.

### Dependency commands

- [`nelm chart dependency download`](#chart-dependency-download) — Download chart dependencies from Chart\.lock\.
- [`nelm chart dependency update`](#chart-dependency-update) — Update Chart\.lock and download chart dependencies\.

### Repo commands

- [`nelm chart repo add`](#chart-repo-add) — Set up a new chart repository\.
- [`nelm chart repo remove`](#chart-repo-remove) — Remove a chart repository\.
- [`nelm chart repo update`](#chart-repo-update) — Update info about available charts for all chart repositories\.
- [`nelm chart repo login`](#chart-repo-login) — Log in to an OCI registry with charts\.
- [`nelm chart repo logout`](#chart-repo-logout) — Log out from an OCI registry with charts\.

### TypeScript commands

- [`nelm chart ts init`](#chart-ts-init) — Initialize the files needed to render manifests using TypeScript\.
- [`nelm chart ts build`](#chart-ts-build) — Build TypeScript chart\.

### Other commands

- [`nelm completion bash`](#completion-bash) — Generate the autocompletion script for bash
- [`nelm completion fish`](#completion-fish) — Generate the autocompletion script for fish
- [`nelm completion powershell`](#completion-powershell) — Generate the autocompletion script for powershell
- [`nelm completion zsh`](#completion-zsh) — Generate the autocompletion script for zsh
- [`nelm version`](#version) — Show version\.

## Commands

### release install

Deploy a chart to Kubernetes\.

**Usage:**

```shell
nelm release install [options...] [-n namespace] [-r release] [chart-dir|chart-repo-name/chart-name|chart-archive|chart-archive-url]
```

**Options:**

- `--auto-rollback` (default: `false`)

  Automatically rollback the release on failure\. Var: \$NELM\_RELEASE\_INSTALL\_AUTO\_ROLLBACK

- `--chart-version` (default: `""`)

  Choose a remote chart version, otherwise the latest version is used\. Vars: \$NELM\_CHART\_VERSION, \$NELM\_RELEASE\_INSTALL\_CHART\_VERSION

- `--delete-propagation` (default: `"Background"`)

  Default delete propagation strategy\. Vars: \$NELM\_DELETE\_PROPAGATION, \$NELM\_RELEASE\_INSTALL\_DELETE\_PROPAGATION

- `--force-adoption` (default: `false`)

  Always adopt resources, even if they belong to a different Helm release\. Vars: \$NELM\_FORCE\_ADOPTION, \$NELM\_RELEASE\_INSTALL\_FORCE\_ADOPTION

- `-n`, `--namespace` (default: `""`)

  The release namespace\. Resources with no namespace will be deployed here\. Defaults to the one recorded in the chart's \.werf\-data\. Vars: \$NELM\_NAMESPACE, \$NELM\_RELEASE\_INSTALL\_NAMESPACE

- `--no-create-namespace` (default: `false`)

  Don't create the release namespace\. Vars: \$NELM\_NO\_CREATE\_NAMESPACE, \$NELM\_RELEASE\_INSTALL\_NO\_CREATE\_NAMESPACE

- `--no-install-crds` (default: `false`)

  Don't install CRDs from "crds/" directories of installed charts\. Var: \$NELM\_RELEASE\_INSTALL\_NO\_INSTALL\_CRDS

- `--no-notes` (default: `false`)

  Don't show release notes at the end of the release\. Var: \$NELM\_RELEASE\_INSTALL\_NO\_NOTES

- `--no-remove-manual-changes` (default: `false`)

  Don't remove fields added manually to the resource in the cluster if fields aren't present in the manifest\. Vars: \$NELM\_NO\_REMOVE\_MANUAL\_CHANGES, \$NELM\_RELEASE\_INSTALL\_NO\_REMOVE\_MANUAL\_CHANGES

- `--plan-lifetime` (default: `2h0m0s`)

  How long plan artifact is valid\. Var: \$NELM\_RELEASE\_INSTALL\_PLAN\_LIFETIME

- `--provenance-keyring` (default: `""`)

  Path to keyring containing public keys to verify chart provenance\. Vars: \$NELM\_PROVENANCE\_KEYRING, \$NELM\_RELEASE\_INSTALL\_PROVENANCE\_KEYRING

- `--provenance-strategy` (default: `"never"`)

  Strategy for provenance verifying\. Vars: \$NELM\_PROVENANCE\_STRATEGY, \$NELM\_RELEASE\_INSTALL\_PROVENANCE\_STRATEGY

- `-r`, `--release` (default: `""`)

  The release name\. Must be unique within the release namespace\. Defaults to the one recorded in the chart's \.werf\-data\. Vars: \$NELM\_RELEASE, \$NELM\_RELEASE\_INSTALL\_RELEASE

- `--release-info-annotations` (default: `{}`)

  Add annotations to release metadata\. Vars: \$NELM\_RELEASE\_INFO\_ANNOTATIONS\_\*, \$NELM\_RELEASE\_INSTALL\_RELEASE\_INFO\_ANNOTATIONS\_\*

- `--release-labels` (default: `{}`)

  Add labels to the release\. What kind of labels depends on the storage driver\. Vars: \$NELM\_RELEASE\_LABELS\_\*, \$NELM\_RELEASE\_INSTALL\_RELEASE\_LABELS\_\*

- `--save-graph-to` (default: `""`)

  Save the Graphviz install graph to a file\. Var: \$NELM\_RELEASE\_INSTALL\_SAVE\_GRAPH\_TO

- `--save-report-to` (default: `""`)

  Save the install report to a file\. Var: \$NELM\_RELEASE\_INSTALL\_SAVE\_REPORT\_TO

- `--show-subchart-notes` (default: `false`)

  Show NOTES\.txt of subcharts after the release\. Var: \$NELM\_RELEASE\_INSTALL\_SHOW\_SUBCHART\_NOTES

- `--templates-allow-dns` (default: `false`)

  Allow performing DNS requests in templating\. Vars: \$NELM\_TEMPLATES\_ALLOW\_DNS, \$NELM\_RELEASE\_INSTALL\_TEMPLATES\_ALLOW\_DNS

- `--timeout` (default: `0s`)

  Fail if not finished in time\. On failure, cleanup and auto\-rollback get the same time again\. Vars: \$NELM\_TIMEOUT, \$NELM\_RELEASE\_INSTALL\_TIMEOUT

- `--use-plan` (default: `""`)

  Use the gzip\-compressed JSON plan file from the specified path during release install\. Var: \$NELM\_RELEASE\_INSTALL\_USE\_PLAN


**Values options:**

- `--no-default-values` (default: `false`)

  Ignore values\.yaml of the top\-level chart\. Vars: \$NELM\_NO\_DEFAULT\_VALUES, \$NELM\_RELEASE\_INSTALL\_NO\_DEFAULT\_VALUES

- `--set` (default: `[]`)

  Set new values, where the key is the value path and the value is the value\. Vars: \$NELM\_SET, \$NELM\_RELEASE\_INSTALL\_SET

- `--set-file` (default: `[]`)

  Set new values, where the key is the value path and the value is the path to the file with the value content\. Vars: \$NELM\_SET\_FILE, \$NELM\_RELEASE\_INSTALL\_SET\_FILE

- `--set-json` (default: `[]`)

  Set new values, where the key is the value path and the value is JSON\. Vars: \$NELM\_SET\_JSON, \$NELM\_RELEASE\_INSTALL\_SET\_JSON

- `--set-literal` (default: `[]`)

  Set new values, where the key is the value path and the value is the value\. The value will always become a literal string\. Vars: \$NELM\_SET\_LITERAL, \$NELM\_RELEASE\_INSTALL\_SET\_LITERAL

- `--set-root-json` (default: `[]`)

  Set new keys in the global context \(\$\), where the key is the value path and the value is JSON\. This is meant to be generated inside the program, so use \-\-set\-json instead, unless you know what you are doing\. Vars: \$NELM\_SET\_ROOT\_JSON, \$NELM\_RELEASE\_INSTALL\_SET\_ROOT\_JSON

- `--set-string` (default: `[]`)

  Set new values, where the key is the value path and the value is the value\. The value will always become a string\. Vars: \$NELM\_SET\_STRING, \$NELM\_RELEASE\_INSTALL\_SET\_STRING

- `--values` (default: `[]`)

  Additional values files\. Vars: \$NELM\_VALUES, \$NELM\_RELEASE\_INSTALL\_VALUES


**Secret options:**

- `--no-decrypt-secrets` (default: `false`)

  Do not decrypt secrets and secret values, pass them as is\. Vars: \$NELM\_NO\_DECRYPT\_SECRETS, \$NELM\_RELEASE\_INSTALL\_NO\_DECRYPT\_SECRETS

- `--no-default-secret-values` (default: `false`)

  Ignore secret\-values\.yaml of the top\-level chart and its subcharts\. Vars: \$NELM\_NO\_DEFAULT\_SECRET\_VALUES, \$NELM\_RELEASE\_INSTALL\_NO\_DEFAULT\_SECRET\_VALUES

- `--secret-key` (default: `""`)

  Secret key\. Vars: \$NELM\_SECRET\_KEY, \$NELM\_RELEASE\_INSTALL\_SECRET\_KEY

- `--secret-values` (default: `[]`)

  Secret values files paths\. Vars: \$NELM\_SECRET\_VALUES, \$NELM\_RELEASE\_INSTALL\_SECRET\_VALUES


**Resource validation options:**

- `--no-resource-validation` (default: `false`)

  Disable resource validation\. Vars: \$NELM\_NO\_RESOURCE\_VALIDATION, \$NELM\_RELEASE\_INSTALL\_NO\_RESOURCE\_VALIDATION

- `--no-values-schema-validation` (default: `false`)

  Disable values validation against JSON schema\. Vars: \$NELM\_NO\_VALUES\_SCHEMA\_VALIDATION, \$NELM\_RELEASE\_INSTALL\_NO\_VALUES\_SCHEMA\_VALIDATION

- `--resource-validation-cache-lifetime` (default: `48h0m0s`)

  How long local schema cache will be valid\. Vars: \$NELM\_RESOURCE\_VALIDATION\_CACHE\_LIFETIME, \$NELM\_RELEASE\_INSTALL\_RESOURCE\_VALIDATION\_CACHE\_LIFETIME

- `--resource-validation-extra-schema` (default: `[]`)

  Extra json schema sources to validate resources, preferred over the json schemas embedded into the binary\. Which source served a resource kind is cached for \-\-resource\-validation\-cache\-lifetime, so a schema that only appears in these sources later takes over once that entry expires, whereas changing this option resets the cache at once\. Must be a valid go template defining a http\(s\) URL, or an absolute path on local file system\. Example: https://raw\.githubusercontent\.com/yannh/kubernetes\-json\-schema/master/\{\{ \.NormalizedKubernetesVersion \}\}\-standalone\{\{ \.StrictSuffix \}\}/\{\{ \.ResourceKind \}\}\{\{ \.KindSuffix \}\}\.json\. Vars: \$NELM\_RESOURCE\_VALIDATION\_EXTRA\_SCHEMA\_\*, \$NELM\_RELEASE\_INSTALL\_RESOURCE\_VALIDATION\_EXTRA\_SCHEMA\_\*

- `--resource-validation-skip` (default: `[]`)

  Skip resource validation for resources with specified attributes\. Format: key1=value1,key2=value2\. Supported keys: group, version, kind, name, namespace\. Example: kind=Deployment,name=my\-app\. Vars: \$NELM\_RESOURCE\_VALIDATION\_SKIP, \$NELM\_RELEASE\_INSTALL\_RESOURCE\_VALIDATION\_SKIP


**Patch options:**

- `--annotations` (default: `{}`)

  Add annotations to all resources\. Vars: \$NELM\_ANNOTATIONS\_\*, \$NELM\_RELEASE\_INSTALL\_ANNOTATIONS\_\*

- `--app-version` (default: `""`)

  Set appVersion of Chart\.yaml\. Vars: \$NELM\_APP\_VERSION, \$NELM\_RELEASE\_INSTALL\_APP\_VERSION

- `--labels` (default: `{}`)

  Add labels to all resources\. Vars: \$NELM\_LABELS\_\*, \$NELM\_RELEASE\_INSTALL\_LABELS\_\*

- `--no-default-patches` (default: `false`)

  Ignore patches\.yaml of the top\-level chart and subcharts\. Vars: \$NELM\_NO\_DEFAULT\_PATCHES, \$NELM\_RELEASE\_INSTALL\_NO\_DEFAULT\_PATCHES

- `--patches` (default: `[]`)

  Additional patches files \(render patches for rendered resources, diff patches for drift detection\)\. Vars: \$NELM\_PATCHES, \$NELM\_RELEASE\_INSTALL\_PATCHES

- `--runtime-annotations` (default: `{}`)

  Add annotations which will not trigger resource updates to all resources\. Vars: \$NELM\_RUNTIME\_ANNOTATIONS\_\*, \$NELM\_RELEASE\_INSTALL\_RUNTIME\_ANNOTATIONS\_\*

- `--runtime-labels` (default: `{}`)

  Add labels which will not trigger resource updates to all resources\. Vars: \$NELM\_RUNTIME\_LABELS\_\*, \$NELM\_RELEASE\_INSTALL\_RUNTIME\_LABELS\_\*


**TypeScript options:**

- `--ignore-bundle-js` (default: `false`)

  Do not use the existing bundle\.js file\. Requires TypeScript source files to rebuild\. Vars: \$NELM\_IGNORE\_BUNDLE\_JS, \$NELM\_RELEASE\_INSTALL\_IGNORE\_BUNDLE\_JS

- `--node-binary-path` (default: `""`)

  Path to the Node\.js binary to use instead of the one in PATH\. Vars: \$NELM\_NODE\_BINARY\_PATH, \$NELM\_RELEASE\_INSTALL\_NODE\_BINARY\_PATH


**Progress options:**

- `--no-final-tracking` (default: `false`)

  By default disable tracking operations that have no create/update/delete resource operations after them, which are most tracking operations, to speed up the release\. Vars: \$NELM\_NO\_FINAL\_TRACKING, \$NELM\_RELEASE\_INSTALL\_NO\_FINAL\_TRACKING

- `--no-pod-logs` (default: `false`)

  Disable Pod logs collection and printing\. Vars: \$NELM\_NO\_POD\_LOGS, \$NELM\_RELEASE\_INSTALL\_NO\_POD\_LOGS

- `--no-show-progress` (default: `false`)

  Don't show logs, events and real\-time info about release resources\. Vars: \$NELM\_NO\_SHOW\_PROGRESS, \$NELM\_RELEASE\_INSTALL\_NO\_SHOW\_PROGRESS

- `--progress-interval` (default: `5s`)

  How often to print new logs, events and real\-time info about release resources\. Vars: \$NELM\_PROGRESS\_INTERVAL, \$NELM\_RELEASE\_INSTALL\_PROGRESS\_INTERVAL

- `--resource-creation-timeout` (default: `0s`)

  Fail if resource creation tracking did not finish in time\. Vars: \$NELM\_RESOURCE\_CREATION\_TIMEOUT, \$NELM\_RELEASE\_INSTALL\_RESOURCE\_CREATION\_TIMEOUT

- `--resource-deletion-timeout` (default: `0s`)

  Fail if resource deletion tracking did not finish in time\. Vars: \$NELM\_RESOURCE\_DELETION\_TIMEOUT, \$NELM\_RELEASE\_INSTALL\_RESOURCE\_DELETION\_TIMEOUT

- `--resource-readiness-timeout` (default: `0s`)

  Fail if resource readiness tracking did not finish in time\. Vars: \$NELM\_RESOURCE\_READINESS\_TIMEOUT, \$NELM\_RELEASE\_INSTALL\_RESOURCE\_READINESS\_TIMEOUT


**Chart repository options:**

- `--chart-repo-basic-password` (default: `""`)

  Basic auth password to authenticate in chart repository\. Vars: \$NELM\_CHART\_REPO\_BASIC\_PASSWORD, \$NELM\_RELEASE\_INSTALL\_CHART\_REPO\_BASIC\_PASSWORD

- `--chart-repo-basic-username` (default: `""`)

  Basic auth username to authenticate in chart repository\. Vars: \$NELM\_CHART\_REPO\_BASIC\_USERNAME, \$NELM\_RELEASE\_INSTALL\_CHART\_REPO\_BASIC\_USERNAME

- `--chart-repo-ca` (default: `""`)

  Path to TLS CA file for connecting to chart repository\. Vars: \$NELM\_CHART\_REPO\_CA, \$NELM\_RELEASE\_INSTALL\_CHART\_REPO\_CA

- `--chart-repo-cert` (default: `""`)

  Path to TLS client cert file for connecting to chart repository\. Vars: \$NELM\_CHART\_REPO\_CERT, \$NELM\_RELEASE\_INSTALL\_CHART\_REPO\_CERT

- `--chart-repo-key` (default: `""`)

  Path to TLS client key file for connecting to chart repository\. Vars: \$NELM\_CHART\_REPO\_KEY, \$NELM\_RELEASE\_INSTALL\_CHART\_REPO\_KEY

- `--chart-repo-pass-creds` (default: `false`)

  Allow sending chart repository credentials to domains different from the chart repository domain when downloading charts\. Vars: \$NELM\_CHART\_REPO\_PASS\_CREDS, \$NELM\_RELEASE\_INSTALL\_CHART\_REPO\_PASS\_CREDS

- `--chart-repo-request-timeout` (default: `0s`)

  Set timeout for all requests to chart repository\. A request includes its whole body, so the timeout also bounds a whole blob download or upload\. Vars: \$NELM\_CHART\_REPO\_REQUEST\_TIMEOUT, \$NELM\_RELEASE\_INSTALL\_CHART\_REPO\_REQUEST\_TIMEOUT

- `--chart-repo-url` (default: `""`)

  Set URL of chart repo to be used to look for chart\. Vars: \$NELM\_CHART\_REPO\_URL, \$NELM\_RELEASE\_INSTALL\_CHART\_REPO\_URL

- `--docker-config` (default: `"~/.docker"`)

  Docker config directory path\. Vars: \$DOCKER\_CONFIG, \$NELM\_DOCKER\_CONFIG, \$NELM\_RELEASE\_INSTALL\_DOCKER\_CONFIG

- `--insecure-chart-repos` (default: `false`)

  Allow insecure HTTP connections to chart repository\. Vars: \$NELM\_INSECURE\_CHART\_REPOS, \$NELM\_RELEASE\_INSTALL\_INSECURE\_CHART\_REPOS

- `--no-update-chart-repos` (default: `false`)

  Don't update chart repositories index\. Vars: \$NELM\_NO\_UPDATE\_CHART\_REPOS, \$NELM\_RELEASE\_INSTALL\_NO\_UPDATE\_CHART\_REPOS

- `--no-verify-chart-repos-tls` (default: `false`)

  Don't verify TLS certificates of chart repository\. Vars: \$NELM\_NO\_VERIFY\_CHART\_REPOS\_TLS, \$NELM\_RELEASE\_INSTALL\_NO\_VERIFY\_CHART\_REPOS\_TLS

- `--oci-chart-repos-creds` (default: `""`)

  Credentials to access OCI chart repositories\. Vars: \$NELM\_OCI\_CHART\_REPOS\_CREDS, \$NELM\_RELEASE\_INSTALL\_OCI\_CHART\_REPOS\_CREDS


**Kubernetes connection options:**

- `--kube-api-server` (default: `""`)

  Kubernetes API server address\. Vars: \$NELM\_KUBE\_API\_SERVER, \$NELM\_RELEASE\_INSTALL\_KUBE\_API\_SERVER

- `--kube-api-server-tls-name` (default: `""`)

  Server name for Kubernetes API TLS validation, if different from the hostname of Kubernetes API server\. Vars: \$NELM\_KUBE\_API\_SERVER\_TLS\_NAME, \$NELM\_RELEASE\_INSTALL\_KUBE\_API\_SERVER\_TLS\_NAME

- `--kube-auth-password` (default: `""`)

  Basic auth password for Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_PASSWORD, \$NELM\_RELEASE\_INSTALL\_KUBE\_AUTH\_PASSWORD

- `--kube-auth-provider` (default: `""`)

  Auth provider name for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_AUTH\_PROVIDER, \$NELM\_RELEASE\_INSTALL\_KUBE\_AUTH\_PROVIDER

- `--kube-auth-provider-config` (default: `{}`)

  Auth provider config for authentication in Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_PROVIDER\_CONFIG, \$NELM\_RELEASE\_INSTALL\_KUBE\_AUTH\_PROVIDER\_CONFIG

- `--kube-auth-username` (default: `""`)

  Basic auth username for Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_USERNAME, \$NELM\_RELEASE\_INSTALL\_KUBE\_AUTH\_USERNAME

- `--kube-ca` (default: `""`)

  Path to Kubernetes API server TLS CA file\. Vars: \$NELM\_KUBE\_CA, \$NELM\_RELEASE\_INSTALL\_KUBE\_CA

- `--kube-ca-data` (default: `""`)

  Pass Kubernetes API server TLS CA data\. Vars: \$NELM\_KUBE\_CA\_DATA, \$NELM\_RELEASE\_INSTALL\_KUBE\_CA\_DATA

- `--kube-cert` (default: `""`)

  Path to PEM\-encoded TLS client cert for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_CERT, \$NELM\_RELEASE\_INSTALL\_KUBE\_CERT

- `--kube-cert-data` (default: `""`)

  Pass PEM\-encoded TLS client cert for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_CERT\_DATA, \$NELM\_RELEASE\_INSTALL\_KUBE\_CERT\_DATA

- `--kube-config` (default: `[]`)

  Kubeconfig path\(s\)\. If multiple specified, their contents are merged\. Vars: \$KUBECONFIG, \$NELM\_KUBE\_CONFIG\_\*, \$NELM\_RELEASE\_INSTALL\_KUBE\_CONFIG\_\*

- `--kube-config-base64` (default: `""`)

  Pass Kubeconfig file content encoded as base64\. Vars: \$NELM\_KUBE\_CONFIG\_BASE\_64, \$NELM\_RELEASE\_INSTALL\_KUBE\_CONFIG\_BASE\_64

- `--kube-context` (default: `""`)

  Use specified Kubeconfig context\. Vars: \$NELM\_KUBE\_CONTEXT, \$NELM\_RELEASE\_INSTALL\_KUBE\_CONTEXT

- `--kube-context-cluster` (default: `""`)

  Use cluster from Kubeconfig for current context\. Vars: \$NELM\_KUBE\_CONTEXT\_CLUSTER, \$NELM\_RELEASE\_INSTALL\_KUBE\_CONTEXT\_CLUSTER

- `--kube-context-user` (default: `""`)

  Use user from Kubeconfig for current context\. Vars: \$NELM\_KUBE\_CONTEXT\_USER, \$NELM\_RELEASE\_INSTALL\_KUBE\_CONTEXT\_USER

- `--kube-impersonate-group` (default: `[]`)

  Sets Impersonate\-Group headers when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_GROUP, \$NELM\_RELEASE\_INSTALL\_KUBE\_IMPERSONATE\_GROUP

- `--kube-impersonate-uid` (default: `""`)

  Sets Impersonate\-Uid header when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_UID, \$NELM\_RELEASE\_INSTALL\_KUBE\_IMPERSONATE\_UID

- `--kube-impersonate-user` (default: `""`)

  Sets Impersonate\-User header when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_USER, \$NELM\_RELEASE\_INSTALL\_KUBE\_IMPERSONATE\_USER

- `--kube-key` (default: `""`)

  Path to PEM\-encoded TLS client key for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_KEY, \$NELM\_RELEASE\_INSTALL\_KUBE\_KEY

- `--kube-key-data` (default: `""`)

  Pass PEM\-encoded TLS client key for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_KEY\_DATA, \$NELM\_RELEASE\_INSTALL\_KUBE\_KEY\_DATA

- `--kube-proxy-url` (default: `""`)

  Proxy URL to use for proxying all requests to Kubernetes API\. Vars: \$NELM\_KUBE\_PROXY\_URL, \$NELM\_RELEASE\_INSTALL\_KUBE\_PROXY\_URL

- `--kube-request-timeout` (default: `0s`)

  Timeout for all requests to Kubernetes API\. Vars: \$NELM\_KUBE\_REQUEST\_TIMEOUT, \$NELM\_RELEASE\_INSTALL\_KUBE\_REQUEST\_TIMEOUT

- `--kube-token` (default: `""`)

  Bearer token for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_TOKEN, \$NELM\_RELEASE\_INSTALL\_KUBE\_TOKEN

- `--kube-token-path` (default: `""`)

  Path to file with bearer token for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_TOKEN\_PATH, \$NELM\_RELEASE\_INSTALL\_KUBE\_TOKEN\_PATH

- `--no-verify-kube-tls` (default: `false`)

  Don't verify TLS certificates of Kubernetes API\. Vars: \$NELM\_NO\_VERIFY\_KUBE\_TLS, \$NELM\_RELEASE\_INSTALL\_NO\_VERIFY\_KUBE\_TLS


**Performance options:**

- `--kube-burst-limit` (default: `100`)

  Burst limit for requests to Kubernetes\. Vars: \$NELM\_KUBE\_BURST\_LIMIT, \$NELM\_RELEASE\_INSTALL\_KUBE\_BURST\_LIMIT

- `--kube-qps-limit` (default: `30`)

  Queries Per Second limit for requests to Kubernetes\. Vars: \$NELM\_KUBE\_QPS\_LIMIT, \$NELM\_RELEASE\_INSTALL\_KUBE\_QPS\_LIMIT

- `--network-parallelism` (default: `30`)

  Limit of network\-related tasks to run in parallel\. Vars: \$NELM\_NETWORK\_PARALLELISM, \$NELM\_RELEASE\_INSTALL\_NETWORK\_PARALLELISM


**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Allowed: auto, off, on\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_RELEASE\_INSTALL\_COLOR\_MODE

- `--log-level` (default: `"info"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_RELEASE\_INSTALL\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_RELEASE\_INSTALL\_LOG\_WIDTH

- `--release-history-limit` (default: `10`)

  Limit the number of releases in release history\. When limit is exceeded the oldest releases are deleted\. Release resources are not affected\. Var: \$NELM\_RELEASE\_HISTORY\_LIMIT

- `--release-storage` (default: `""`)

  How releases should be stored\. Var: \$NELM\_RELEASE\_STORAGE

- `--release-storage-sql-connection` (default: `""`)

  SQL connection string for MySQL release storage driver\. Var: \$NELM\_RELEASE\_STORAGE\_SQL\_CONNECTION

- `--temp-dir` (default: `""`)

  The directory for temporary files\. By default, create a new directory in the default system directory for temporary files\. Var: \$NELM\_TEMP\_DIR


### release rollback

Rollback to a previously deployed release\. Choose the last successful revision \(except the very last revision\), by default\.

**Usage:**

```shell
nelm release rollback [options...] -n namespace -r release [revision]
```

**Options:**

- `--delete-propagation` (default: `"Background"`)

  Default delete propagation strategy\. Vars: \$NELM\_DELETE\_PROPAGATION, \$NELM\_RELEASE\_ROLLBACK\_DELETE\_PROPAGATION

- `--force-adoption` (default: `false`)

  Always adopt resources, even if they belong to a different Helm release\. Vars: \$NELM\_FORCE\_ADOPTION, \$NELM\_RELEASE\_ROLLBACK\_FORCE\_ADOPTION

- `-n`, `--namespace` (default: `""`)

  The release namespace\. Resources with no namespace will be deployed here\. Vars: \$NELM\_NAMESPACE, \$NELM\_RELEASE\_ROLLBACK\_NAMESPACE

- `--no-notes` (default: `false`)

  Don't show release notes at the end of the release\. Var: \$NELM\_RELEASE\_ROLLBACK\_NO\_NOTES

- `--no-remove-manual-changes` (default: `false`)

  Don't remove fields added manually to the resource in the cluster if fields aren't present in the manifest\. Vars: \$NELM\_NO\_REMOVE\_MANUAL\_CHANGES, \$NELM\_RELEASE\_ROLLBACK\_NO\_REMOVE\_MANUAL\_CHANGES

- `-r`, `--release` (default: `""`)

  The release name\. Must be unique within the release namespace\. Vars: \$NELM\_RELEASE, \$NELM\_RELEASE\_ROLLBACK\_RELEASE

- `--release-info-annotations` (default: `{}`)

  Add annotations to release metadata\. Vars: \$NELM\_RELEASE\_INFO\_ANNOTATIONS\_\*, \$NELM\_RELEASE\_ROLLBACK\_RELEASE\_INFO\_ANNOTATIONS\_\*

- `--release-labels` (default: `{}`)

  Add labels to the release\. What kind of labels depends on the storage driver\. Vars: \$NELM\_RELEASE\_LABELS\_\*, \$NELM\_RELEASE\_ROLLBACK\_RELEASE\_LABELS\_\*

- `--save-graph-to` (default: `""`)

  Save the Graphviz rollback graph to a file\. Var: \$NELM\_RELEASE\_ROLLBACK\_SAVE\_GRAPH\_TO

- `--save-report-to` (default: `""`)

  Save the rollback report to a file\. Var: \$NELM\_RELEASE\_ROLLBACK\_SAVE\_REPORT\_TO

- `--timeout` (default: `0s`)

  Fail if not finished in time\. On failure, cleanup gets the same time again\. Vars: \$NELM\_TIMEOUT, \$NELM\_RELEASE\_ROLLBACK\_TIMEOUT


**Resource validation options:**

- `--no-resource-validation` (default: `false`)

  Disable resource validation\. Vars: \$NELM\_NO\_RESOURCE\_VALIDATION, \$NELM\_RELEASE\_ROLLBACK\_NO\_RESOURCE\_VALIDATION

- `--no-values-schema-validation` (default: `false`)

  Disable values validation against JSON schema\. Vars: \$NELM\_NO\_VALUES\_SCHEMA\_VALIDATION, \$NELM\_RELEASE\_ROLLBACK\_NO\_VALUES\_SCHEMA\_VALIDATION

- `--resource-validation-cache-lifetime` (default: `48h0m0s`)

  How long local schema cache will be valid\. Vars: \$NELM\_RESOURCE\_VALIDATION\_CACHE\_LIFETIME, \$NELM\_RELEASE\_ROLLBACK\_RESOURCE\_VALIDATION\_CACHE\_LIFETIME

- `--resource-validation-extra-schema` (default: `[]`)

  Extra json schema sources to validate resources, preferred over the json schemas embedded into the binary\. Which source served a resource kind is cached for \-\-resource\-validation\-cache\-lifetime, so a schema that only appears in these sources later takes over once that entry expires, whereas changing this option resets the cache at once\. Must be a valid go template defining a http\(s\) URL, or an absolute path on local file system\. Example: https://raw\.githubusercontent\.com/yannh/kubernetes\-json\-schema/master/\{\{ \.NormalizedKubernetesVersion \}\}\-standalone\{\{ \.StrictSuffix \}\}/\{\{ \.ResourceKind \}\}\{\{ \.KindSuffix \}\}\.json\. Vars: \$NELM\_RESOURCE\_VALIDATION\_EXTRA\_SCHEMA\_\*, \$NELM\_RELEASE\_ROLLBACK\_RESOURCE\_VALIDATION\_EXTRA\_SCHEMA\_\*

- `--resource-validation-skip` (default: `[]`)

  Skip resource validation for resources with specified attributes\. Format: key1=value1,key2=value2\. Supported keys: group, version, kind, name, namespace\. Example: kind=Deployment,name=my\-app\. Vars: \$NELM\_RESOURCE\_VALIDATION\_SKIP, \$NELM\_RELEASE\_ROLLBACK\_RESOURCE\_VALIDATION\_SKIP


**Patch options:**

- `--no-default-patches` (default: `false`)

  Ignore patches\.yaml of the top\-level chart and subcharts\. Vars: \$NELM\_NO\_DEFAULT\_PATCHES, \$NELM\_RELEASE\_ROLLBACK\_NO\_DEFAULT\_PATCHES

- `--patches` (default: `[]`)

  Additional patches files \(diff patches for drift detection\)\. Vars: \$NELM\_PATCHES, \$NELM\_RELEASE\_ROLLBACK\_PATCHES

- `--runtime-annotations` (default: `{}`)

  Add annotations which will not trigger resource updates to all resources\. Vars: \$NELM\_RUNTIME\_ANNOTATIONS\_\*, \$NELM\_RELEASE\_ROLLBACK\_RUNTIME\_ANNOTATIONS\_\*

- `--runtime-labels` (default: `{}`)

  Add labels which will not trigger resource updates to all resources\. Vars: \$NELM\_RUNTIME\_LABELS\_\*, \$NELM\_RELEASE\_ROLLBACK\_RUNTIME\_LABELS\_\*


**Progress options:**

- `--no-final-tracking` (default: `false`)

  By default disable tracking operations that have no create/update/delete resource operations after them, which are most tracking operations, to speed up the release\. Vars: \$NELM\_NO\_FINAL\_TRACKING, \$NELM\_RELEASE\_ROLLBACK\_NO\_FINAL\_TRACKING

- `--no-pod-logs` (default: `false`)

  Disable Pod logs collection and printing\. Vars: \$NELM\_NO\_POD\_LOGS, \$NELM\_RELEASE\_ROLLBACK\_NO\_POD\_LOGS

- `--no-show-progress` (default: `false`)

  Don't show logs, events and real\-time info about release resources\. Vars: \$NELM\_NO\_SHOW\_PROGRESS, \$NELM\_RELEASE\_ROLLBACK\_NO\_SHOW\_PROGRESS

- `--progress-interval` (default: `5s`)

  How often to print new logs, events and real\-time info about release resources\. Vars: \$NELM\_PROGRESS\_INTERVAL, \$NELM\_RELEASE\_ROLLBACK\_PROGRESS\_INTERVAL

- `--resource-creation-timeout` (default: `0s`)

  Fail if resource creation tracking did not finish in time\. Vars: \$NELM\_RESOURCE\_CREATION\_TIMEOUT, \$NELM\_RELEASE\_ROLLBACK\_RESOURCE\_CREATION\_TIMEOUT

- `--resource-deletion-timeout` (default: `0s`)

  Fail if resource deletion tracking did not finish in time\. Vars: \$NELM\_RESOURCE\_DELETION\_TIMEOUT, \$NELM\_RELEASE\_ROLLBACK\_RESOURCE\_DELETION\_TIMEOUT

- `--resource-readiness-timeout` (default: `0s`)

  Fail if resource readiness tracking did not finish in time\. Vars: \$NELM\_RESOURCE\_READINESS\_TIMEOUT, \$NELM\_RELEASE\_ROLLBACK\_RESOURCE\_READINESS\_TIMEOUT


**Kubernetes connection options:**

- `--kube-api-server` (default: `""`)

  Kubernetes API server address\. Vars: \$NELM\_KUBE\_API\_SERVER, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_API\_SERVER

- `--kube-api-server-tls-name` (default: `""`)

  Server name for Kubernetes API TLS validation, if different from the hostname of Kubernetes API server\. Vars: \$NELM\_KUBE\_API\_SERVER\_TLS\_NAME, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_API\_SERVER\_TLS\_NAME

- `--kube-auth-password` (default: `""`)

  Basic auth password for Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_PASSWORD, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_AUTH\_PASSWORD

- `--kube-auth-provider` (default: `""`)

  Auth provider name for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_AUTH\_PROVIDER, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_AUTH\_PROVIDER

- `--kube-auth-provider-config` (default: `{}`)

  Auth provider config for authentication in Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_PROVIDER\_CONFIG, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_AUTH\_PROVIDER\_CONFIG

- `--kube-auth-username` (default: `""`)

  Basic auth username for Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_USERNAME, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_AUTH\_USERNAME

- `--kube-ca` (default: `""`)

  Path to Kubernetes API server TLS CA file\. Vars: \$NELM\_KUBE\_CA, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_CA

- `--kube-ca-data` (default: `""`)

  Pass Kubernetes API server TLS CA data\. Vars: \$NELM\_KUBE\_CA\_DATA, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_CA\_DATA

- `--kube-cert` (default: `""`)

  Path to PEM\-encoded TLS client cert for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_CERT, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_CERT

- `--kube-cert-data` (default: `""`)

  Pass PEM\-encoded TLS client cert for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_CERT\_DATA, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_CERT\_DATA

- `--kube-config` (default: `[]`)

  Kubeconfig path\(s\)\. If multiple specified, their contents are merged\. Vars: \$KUBECONFIG, \$NELM\_KUBE\_CONFIG\_\*, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_CONFIG\_\*

- `--kube-config-base64` (default: `""`)

  Pass Kubeconfig file content encoded as base64\. Vars: \$NELM\_KUBE\_CONFIG\_BASE\_64, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_CONFIG\_BASE\_64

- `--kube-context` (default: `""`)

  Use specified Kubeconfig context\. Vars: \$NELM\_KUBE\_CONTEXT, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_CONTEXT

- `--kube-context-cluster` (default: `""`)

  Use cluster from Kubeconfig for current context\. Vars: \$NELM\_KUBE\_CONTEXT\_CLUSTER, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_CONTEXT\_CLUSTER

- `--kube-context-user` (default: `""`)

  Use user from Kubeconfig for current context\. Vars: \$NELM\_KUBE\_CONTEXT\_USER, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_CONTEXT\_USER

- `--kube-impersonate-group` (default: `[]`)

  Sets Impersonate\-Group headers when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_GROUP, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_IMPERSONATE\_GROUP

- `--kube-impersonate-uid` (default: `""`)

  Sets Impersonate\-Uid header when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_UID, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_IMPERSONATE\_UID

- `--kube-impersonate-user` (default: `""`)

  Sets Impersonate\-User header when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_USER, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_IMPERSONATE\_USER

- `--kube-key` (default: `""`)

  Path to PEM\-encoded TLS client key for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_KEY, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_KEY

- `--kube-key-data` (default: `""`)

  Pass PEM\-encoded TLS client key for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_KEY\_DATA, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_KEY\_DATA

- `--kube-proxy-url` (default: `""`)

  Proxy URL to use for proxying all requests to Kubernetes API\. Vars: \$NELM\_KUBE\_PROXY\_URL, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_PROXY\_URL

- `--kube-request-timeout` (default: `0s`)

  Timeout for all requests to Kubernetes API\. Vars: \$NELM\_KUBE\_REQUEST\_TIMEOUT, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_REQUEST\_TIMEOUT

- `--kube-token` (default: `""`)

  Bearer token for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_TOKEN, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_TOKEN

- `--kube-token-path` (default: `""`)

  Path to file with bearer token for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_TOKEN\_PATH, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_TOKEN\_PATH

- `--no-verify-kube-tls` (default: `false`)

  Don't verify TLS certificates of Kubernetes API\. Vars: \$NELM\_NO\_VERIFY\_KUBE\_TLS, \$NELM\_RELEASE\_ROLLBACK\_NO\_VERIFY\_KUBE\_TLS


**Performance options:**

- `--kube-burst-limit` (default: `100`)

  Burst limit for requests to Kubernetes\. Vars: \$NELM\_KUBE\_BURST\_LIMIT, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_BURST\_LIMIT

- `--kube-qps-limit` (default: `30`)

  Queries Per Second limit for requests to Kubernetes\. Vars: \$NELM\_KUBE\_QPS\_LIMIT, \$NELM\_RELEASE\_ROLLBACK\_KUBE\_QPS\_LIMIT

- `--network-parallelism` (default: `30`)

  Limit of network\-related tasks to run in parallel\. Vars: \$NELM\_NETWORK\_PARALLELISM, \$NELM\_RELEASE\_ROLLBACK\_NETWORK\_PARALLELISM


**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Allowed: auto, off, on\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_RELEASE\_ROLLBACK\_COLOR\_MODE

- `--log-level` (default: `"info"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_RELEASE\_ROLLBACK\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_RELEASE\_ROLLBACK\_LOG\_WIDTH

- `--release-history-limit` (default: `10`)

  Limit the number of releases in release history\. When limit is exceeded the oldest releases are deleted\. Release resources are not affected\. Var: \$NELM\_RELEASE\_HISTORY\_LIMIT

- `--release-storage` (default: `""`)

  How releases should be stored\. Var: \$NELM\_RELEASE\_STORAGE

- `--release-storage-sql-connection` (default: `""`)

  SQL connection string for MySQL release storage driver\. Var: \$NELM\_RELEASE\_STORAGE\_SQL\_CONNECTION

- `--temp-dir` (default: `""`)

  The directory for temporary files\. By default, create a new directory in the default system directory for temporary files\. Var: \$NELM\_TEMP\_DIR


### release plan install

Plan a release install to Kubernetes\.

**Usage:**

```shell
nelm release plan install [options...] [-n namespace] [-r release] [chart-dir|chart-repo-name/chart-name|chart-archive|chart-archive-url]
```

**Options:**

- `--chart-version` (default: `""`)

  Choose a remote chart version, otherwise the latest version is used\. Vars: \$NELM\_CHART\_VERSION, \$NELM\_RELEASE\_PLAN\_INSTALL\_CHART\_VERSION

- `--delete-propagation` (default: `"Background"`)

  Default delete propagation strategy\. Vars: \$NELM\_DELETE\_PROPAGATION, \$NELM\_RELEASE\_PLAN\_INSTALL\_DELETE\_PROPAGATION

- `--diff-context-lines` (default: `3`)

  Show N lines of context around diffs\. Var: \$NELM\_RELEASE\_PLAN\_INSTALL\_DIFF\_CONTEXT\_LINES

- `--exit-code` (default: `false`)

  Return exit code 0 if no changes, 1 if error, 2 if resource changes planned, 3 if no resource changes planned, but release still should be installed\. Var: \$NELM\_RELEASE\_PLAN\_INSTALL\_EXIT\_CODE

- `--force-adoption` (default: `false`)

  Always adopt resources, even if they belong to a different Helm release\. Vars: \$NELM\_FORCE\_ADOPTION, \$NELM\_RELEASE\_PLAN\_INSTALL\_FORCE\_ADOPTION

- `-n`, `--namespace` (default: `""`)

  The release namespace\. Resources with no namespace will be deployed here\. Defaults to the one recorded in the chart's \.werf\-data\. Vars: \$NELM\_NAMESPACE, \$NELM\_RELEASE\_PLAN\_INSTALL\_NAMESPACE

- `--no-install-crds` (default: `false`)

  Don't install CRDs from "crds/" directories of installed charts\. Var: \$NELM\_RELEASE\_PLAN\_INSTALL\_NO\_INSTALL\_CRDS

- `--no-remove-manual-changes` (default: `false`)

  Don't remove fields added manually to the resource in the cluster if fields aren't present in the manifest\. Vars: \$NELM\_NO\_REMOVE\_MANUAL\_CHANGES, \$NELM\_RELEASE\_PLAN\_INSTALL\_NO\_REMOVE\_MANUAL\_CHANGES

- `--provenance-keyring` (default: `""`)

  Path to keyring containing public keys to verify chart provenance\. Vars: \$NELM\_PROVENANCE\_KEYRING, \$NELM\_RELEASE\_PLAN\_INSTALL\_PROVENANCE\_KEYRING

- `--provenance-strategy` (default: `"never"`)

  Strategy for provenance verifying\. Vars: \$NELM\_PROVENANCE\_STRATEGY, \$NELM\_RELEASE\_PLAN\_INSTALL\_PROVENANCE\_STRATEGY

- `-r`, `--release` (default: `""`)

  The release name\. Must be unique within the release namespace\. Defaults to the one recorded in the chart's \.werf\-data\. Vars: \$NELM\_RELEASE, \$NELM\_RELEASE\_PLAN\_INSTALL\_RELEASE

- `--release-info-annotations` (default: `{}`)

  Add annotations to release metadata\. Vars: \$NELM\_RELEASE\_INFO\_ANNOTATIONS\_\*, \$NELM\_RELEASE\_PLAN\_INSTALL\_RELEASE\_INFO\_ANNOTATIONS\_\*

- `--release-labels` (default: `{}`)

  Add labels to the release\. What kind of labels depends on the storage driver\. Vars: \$NELM\_RELEASE\_LABELS\_\*, \$NELM\_RELEASE\_PLAN\_INSTALL\_RELEASE\_LABELS\_\*

- `--save-graph-to` (default: `""`)

  Save the Graphviz install graph to a file\. Var: \$NELM\_RELEASE\_PLAN\_INSTALL\_SAVE\_GRAPH\_TO

- `--save-plan` (default: `""`)

  Save the gzip\-compressed JSON install plan to the specified file\. Var: \$NELM\_RELEASE\_PLAN\_INSTALL\_SAVE\_PLAN

- `--show-insignificant-diffs` (default: `false`)

  Show insignificant diff lines\. Var: \$NELM\_RELEASE\_PLAN\_INSTALL\_SHOW\_INSIGNIFICANT\_DIFFS

- `--show-sensitive-diffs` (default: `false`)

  Show sensitive diff lines\. Var: \$NELM\_RELEASE\_PLAN\_INSTALL\_SHOW\_SENSITIVE\_DIFFS

- `--show-verbose-crd-diffs` (default: `false`)

  Show verbose CRD diff lines\. Var: \$NELM\_RELEASE\_PLAN\_INSTALL\_SHOW\_VERBOSE\_CRD\_DIFFS

- `--templates-allow-dns` (default: `false`)

  Allow performing DNS requests in templating\. Vars: \$NELM\_TEMPLATES\_ALLOW\_DNS, \$NELM\_RELEASE\_PLAN\_INSTALL\_TEMPLATES\_ALLOW\_DNS

- `--timeout` (default: `0s`)

  Fail if not finished in time\. Vars: \$NELM\_TIMEOUT, \$NELM\_RELEASE\_PLAN\_INSTALL\_TIMEOUT


**Values options:**

- `--no-default-values` (default: `false`)

  Ignore values\.yaml of the top\-level chart\. Vars: \$NELM\_NO\_DEFAULT\_VALUES, \$NELM\_RELEASE\_PLAN\_INSTALL\_NO\_DEFAULT\_VALUES

- `--set` (default: `[]`)

  Set new values, where the key is the value path and the value is the value\. Vars: \$NELM\_SET, \$NELM\_RELEASE\_PLAN\_INSTALL\_SET

- `--set-file` (default: `[]`)

  Set new values, where the key is the value path and the value is the path to the file with the value content\. Vars: \$NELM\_SET\_FILE, \$NELM\_RELEASE\_PLAN\_INSTALL\_SET\_FILE

- `--set-json` (default: `[]`)

  Set new values, where the key is the value path and the value is JSON\. Vars: \$NELM\_SET\_JSON, \$NELM\_RELEASE\_PLAN\_INSTALL\_SET\_JSON

- `--set-literal` (default: `[]`)

  Set new values, where the key is the value path and the value is the value\. The value will always become a literal string\. Vars: \$NELM\_SET\_LITERAL, \$NELM\_RELEASE\_PLAN\_INSTALL\_SET\_LITERAL

- `--set-root-json` (default: `[]`)

  Set new keys in the global context \(\$\), where the key is the value path and the value is JSON\. This is meant to be generated inside the program, so use \-\-set\-json instead, unless you know what you are doing\. Vars: \$NELM\_SET\_ROOT\_JSON, \$NELM\_RELEASE\_PLAN\_INSTALL\_SET\_ROOT\_JSON

- `--set-string` (default: `[]`)

  Set new values, where the key is the value path and the value is the value\. The value will always become a string\. Vars: \$NELM\_SET\_STRING, \$NELM\_RELEASE\_PLAN\_INSTALL\_SET\_STRING

- `--values` (default: `[]`)

  Additional values files\. Vars: \$NELM\_VALUES, \$NELM\_RELEASE\_PLAN\_INSTALL\_VALUES


**Secret options:**

- `--no-decrypt-secrets` (default: `false`)

  Do not decrypt secrets and secret values, pass them as is\. Vars: \$NELM\_NO\_DECRYPT\_SECRETS, \$NELM\_RELEASE\_PLAN\_INSTALL\_NO\_DECRYPT\_SECRETS

- `--no-default-secret-values` (default: `false`)

  Ignore secret\-values\.yaml of the top\-level chart and its subcharts\. Vars: \$NELM\_NO\_DEFAULT\_SECRET\_VALUES, \$NELM\_RELEASE\_PLAN\_INSTALL\_NO\_DEFAULT\_SECRET\_VALUES

- `--secret-key` (default: `""`)

  Secret key\. Vars: \$NELM\_SECRET\_KEY, \$NELM\_RELEASE\_PLAN\_INSTALL\_SECRET\_KEY

- `--secret-values` (default: `[]`)

  Secret values files paths\. Vars: \$NELM\_SECRET\_VALUES, \$NELM\_RELEASE\_PLAN\_INSTALL\_SECRET\_VALUES


**Resource validation options:**

- `--no-resource-validation` (default: `false`)

  Disable resource validation\. Vars: \$NELM\_NO\_RESOURCE\_VALIDATION, \$NELM\_RELEASE\_PLAN\_INSTALL\_NO\_RESOURCE\_VALIDATION

- `--no-values-schema-validation` (default: `false`)

  Disable values validation against JSON schema\. Vars: \$NELM\_NO\_VALUES\_SCHEMA\_VALIDATION, \$NELM\_RELEASE\_PLAN\_INSTALL\_NO\_VALUES\_SCHEMA\_VALIDATION

- `--resource-validation-cache-lifetime` (default: `48h0m0s`)

  How long local schema cache will be valid\. Vars: \$NELM\_RESOURCE\_VALIDATION\_CACHE\_LIFETIME, \$NELM\_RELEASE\_PLAN\_INSTALL\_RESOURCE\_VALIDATION\_CACHE\_LIFETIME

- `--resource-validation-extra-schema` (default: `[]`)

  Extra json schema sources to validate resources, preferred over the json schemas embedded into the binary\. Which source served a resource kind is cached for \-\-resource\-validation\-cache\-lifetime, so a schema that only appears in these sources later takes over once that entry expires, whereas changing this option resets the cache at once\. Must be a valid go template defining a http\(s\) URL, or an absolute path on local file system\. Example: https://raw\.githubusercontent\.com/yannh/kubernetes\-json\-schema/master/\{\{ \.NormalizedKubernetesVersion \}\}\-standalone\{\{ \.StrictSuffix \}\}/\{\{ \.ResourceKind \}\}\{\{ \.KindSuffix \}\}\.json\. Vars: \$NELM\_RESOURCE\_VALIDATION\_EXTRA\_SCHEMA\_\*, \$NELM\_RELEASE\_PLAN\_INSTALL\_RESOURCE\_VALIDATION\_EXTRA\_SCHEMA\_\*

- `--resource-validation-skip` (default: `[]`)

  Skip resource validation for resources with specified attributes\. Format: key1=value1,key2=value2\. Supported keys: group, version, kind, name, namespace\. Example: kind=Deployment,name=my\-app\. Vars: \$NELM\_RESOURCE\_VALIDATION\_SKIP, \$NELM\_RELEASE\_PLAN\_INSTALL\_RESOURCE\_VALIDATION\_SKIP


**Patch options:**

- `--annotations` (default: `{}`)

  Add annotations to all resources\. Vars: \$NELM\_ANNOTATIONS\_\*, \$NELM\_RELEASE\_PLAN\_INSTALL\_ANNOTATIONS\_\*

- `--app-version` (default: `""`)

  Set appVersion of Chart\.yaml\. Vars: \$NELM\_APP\_VERSION, \$NELM\_RELEASE\_PLAN\_INSTALL\_APP\_VERSION

- `--labels` (default: `{}`)

  Add labels to all resources\. Vars: \$NELM\_LABELS\_\*, \$NELM\_RELEASE\_PLAN\_INSTALL\_LABELS\_\*

- `--no-default-patches` (default: `false`)

  Ignore patches\.yaml of the top\-level chart and subcharts\. Vars: \$NELM\_NO\_DEFAULT\_PATCHES, \$NELM\_RELEASE\_PLAN\_INSTALL\_NO\_DEFAULT\_PATCHES

- `--patches` (default: `[]`)

  Additional patches files \(render patches for rendered resources, diff patches for drift detection\)\. Vars: \$NELM\_PATCHES, \$NELM\_RELEASE\_PLAN\_INSTALL\_PATCHES

- `--runtime-annotations` (default: `{}`)

  Add annotations which will not trigger resource updates to all resources\. Vars: \$NELM\_RUNTIME\_ANNOTATIONS\_\*, \$NELM\_RELEASE\_PLAN\_INSTALL\_RUNTIME\_ANNOTATIONS\_\*

- `--runtime-labels` (default: `{}`)

  Add labels which will not trigger resource updates to all resources\. Vars: \$NELM\_RUNTIME\_LABELS\_\*, \$NELM\_RELEASE\_PLAN\_INSTALL\_RUNTIME\_LABELS\_\*


**TypeScript options:**

- `--ignore-bundle-js` (default: `false`)

  Do not use the existing bundle\.js file\. Requires TypeScript source files to rebuild\. Vars: \$NELM\_IGNORE\_BUNDLE\_JS, \$NELM\_RELEASE\_PLAN\_INSTALL\_IGNORE\_BUNDLE\_JS

- `--node-binary-path` (default: `""`)

  Path to the Node\.js binary to use instead of the one in PATH\. Vars: \$NELM\_NODE\_BINARY\_PATH, \$NELM\_RELEASE\_PLAN\_INSTALL\_NODE\_BINARY\_PATH


**Progress options:**

- `--no-final-tracking` (default: `false`)

  By default disable tracking operations that have no create/update/delete resource operations after them, which are most tracking operations, to speed up the release\. Vars: \$NELM\_NO\_FINAL\_TRACKING, \$NELM\_RELEASE\_PLAN\_INSTALL\_NO\_FINAL\_TRACKING


**Chart repository options:**

- `--chart-repo-basic-password` (default: `""`)

  Basic auth password to authenticate in chart repository\. Vars: \$NELM\_CHART\_REPO\_BASIC\_PASSWORD, \$NELM\_RELEASE\_PLAN\_INSTALL\_CHART\_REPO\_BASIC\_PASSWORD

- `--chart-repo-basic-username` (default: `""`)

  Basic auth username to authenticate in chart repository\. Vars: \$NELM\_CHART\_REPO\_BASIC\_USERNAME, \$NELM\_RELEASE\_PLAN\_INSTALL\_CHART\_REPO\_BASIC\_USERNAME

- `--chart-repo-ca` (default: `""`)

  Path to TLS CA file for connecting to chart repository\. Vars: \$NELM\_CHART\_REPO\_CA, \$NELM\_RELEASE\_PLAN\_INSTALL\_CHART\_REPO\_CA

- `--chart-repo-cert` (default: `""`)

  Path to TLS client cert file for connecting to chart repository\. Vars: \$NELM\_CHART\_REPO\_CERT, \$NELM\_RELEASE\_PLAN\_INSTALL\_CHART\_REPO\_CERT

- `--chart-repo-key` (default: `""`)

  Path to TLS client key file for connecting to chart repository\. Vars: \$NELM\_CHART\_REPO\_KEY, \$NELM\_RELEASE\_PLAN\_INSTALL\_CHART\_REPO\_KEY

- `--chart-repo-pass-creds` (default: `false`)

  Allow sending chart repository credentials to domains different from the chart repository domain when downloading charts\. Vars: \$NELM\_CHART\_REPO\_PASS\_CREDS, \$NELM\_RELEASE\_PLAN\_INSTALL\_CHART\_REPO\_PASS\_CREDS

- `--chart-repo-request-timeout` (default: `0s`)

  Set timeout for all requests to chart repository\. A request includes its whole body, so the timeout also bounds a whole blob download or upload\. Vars: \$NELM\_CHART\_REPO\_REQUEST\_TIMEOUT, \$NELM\_RELEASE\_PLAN\_INSTALL\_CHART\_REPO\_REQUEST\_TIMEOUT

- `--chart-repo-url` (default: `""`)

  Set URL of chart repo to be used to look for chart\. Vars: \$NELM\_CHART\_REPO\_URL, \$NELM\_RELEASE\_PLAN\_INSTALL\_CHART\_REPO\_URL

- `--docker-config` (default: `"~/.docker"`)

  Docker config directory path\. Vars: \$DOCKER\_CONFIG, \$NELM\_DOCKER\_CONFIG, \$NELM\_RELEASE\_PLAN\_INSTALL\_DOCKER\_CONFIG

- `--insecure-chart-repos` (default: `false`)

  Allow insecure HTTP connections to chart repository\. Vars: \$NELM\_INSECURE\_CHART\_REPOS, \$NELM\_RELEASE\_PLAN\_INSTALL\_INSECURE\_CHART\_REPOS

- `--no-update-chart-repos` (default: `false`)

  Don't update chart repositories index\. Vars: \$NELM\_NO\_UPDATE\_CHART\_REPOS, \$NELM\_RELEASE\_PLAN\_INSTALL\_NO\_UPDATE\_CHART\_REPOS

- `--no-verify-chart-repos-tls` (default: `false`)

  Don't verify TLS certificates of chart repository\. Vars: \$NELM\_NO\_VERIFY\_CHART\_REPOS\_TLS, \$NELM\_RELEASE\_PLAN\_INSTALL\_NO\_VERIFY\_CHART\_REPOS\_TLS

- `--oci-chart-repos-creds` (default: `""`)

  Credentials to access OCI chart repositories\. Vars: \$NELM\_OCI\_CHART\_REPOS\_CREDS, \$NELM\_RELEASE\_PLAN\_INSTALL\_OCI\_CHART\_REPOS\_CREDS


**Kubernetes connection options:**

- `--kube-api-server` (default: `""`)

  Kubernetes API server address\. Vars: \$NELM\_KUBE\_API\_SERVER, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_API\_SERVER

- `--kube-api-server-tls-name` (default: `""`)

  Server name for Kubernetes API TLS validation, if different from the hostname of Kubernetes API server\. Vars: \$NELM\_KUBE\_API\_SERVER\_TLS\_NAME, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_API\_SERVER\_TLS\_NAME

- `--kube-auth-password` (default: `""`)

  Basic auth password for Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_PASSWORD, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_AUTH\_PASSWORD

- `--kube-auth-provider` (default: `""`)

  Auth provider name for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_AUTH\_PROVIDER, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_AUTH\_PROVIDER

- `--kube-auth-provider-config` (default: `{}`)

  Auth provider config for authentication in Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_PROVIDER\_CONFIG, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_AUTH\_PROVIDER\_CONFIG

- `--kube-auth-username` (default: `""`)

  Basic auth username for Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_USERNAME, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_AUTH\_USERNAME

- `--kube-ca` (default: `""`)

  Path to Kubernetes API server TLS CA file\. Vars: \$NELM\_KUBE\_CA, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_CA

- `--kube-ca-data` (default: `""`)

  Pass Kubernetes API server TLS CA data\. Vars: \$NELM\_KUBE\_CA\_DATA, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_CA\_DATA

- `--kube-cert` (default: `""`)

  Path to PEM\-encoded TLS client cert for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_CERT, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_CERT

- `--kube-cert-data` (default: `""`)

  Pass PEM\-encoded TLS client cert for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_CERT\_DATA, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_CERT\_DATA

- `--kube-config` (default: `[]`)

  Kubeconfig path\(s\)\. If multiple specified, their contents are merged\. Vars: \$KUBECONFIG, \$NELM\_KUBE\_CONFIG\_\*, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_CONFIG\_\*

- `--kube-config-base64` (default: `""`)

  Pass Kubeconfig file content encoded as base64\. Vars: \$NELM\_KUBE\_CONFIG\_BASE\_64, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_CONFIG\_BASE\_64

- `--kube-context` (default: `""`)

  Use specified Kubeconfig context\. Vars: \$NELM\_KUBE\_CONTEXT, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_CONTEXT

- `--kube-context-cluster` (default: `""`)

  Use cluster from Kubeconfig for current context\. Vars: \$NELM\_KUBE\_CONTEXT\_CLUSTER, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_CONTEXT\_CLUSTER

- `--kube-context-user` (default: `""`)

  Use user from Kubeconfig for current context\. Vars: \$NELM\_KUBE\_CONTEXT\_USER, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_CONTEXT\_USER

- `--kube-impersonate-group` (default: `[]`)

  Sets Impersonate\-Group headers when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_GROUP, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_IMPERSONATE\_GROUP

- `--kube-impersonate-uid` (default: `""`)

  Sets Impersonate\-Uid header when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_UID, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_IMPERSONATE\_UID

- `--kube-impersonate-user` (default: `""`)

  Sets Impersonate\-User header when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_USER, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_IMPERSONATE\_USER

- `--kube-key` (default: `""`)

  Path to PEM\-encoded TLS client key for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_KEY, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_KEY

- `--kube-key-data` (default: `""`)

  Pass PEM\-encoded TLS client key for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_KEY\_DATA, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_KEY\_DATA

- `--kube-proxy-url` (default: `""`)

  Proxy URL to use for proxying all requests to Kubernetes API\. Vars: \$NELM\_KUBE\_PROXY\_URL, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_PROXY\_URL

- `--kube-request-timeout` (default: `0s`)

  Timeout for all requests to Kubernetes API\. Vars: \$NELM\_KUBE\_REQUEST\_TIMEOUT, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_REQUEST\_TIMEOUT

- `--kube-token` (default: `""`)

  Bearer token for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_TOKEN, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_TOKEN

- `--kube-token-path` (default: `""`)

  Path to file with bearer token for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_TOKEN\_PATH, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_TOKEN\_PATH

- `--no-verify-kube-tls` (default: `false`)

  Don't verify TLS certificates of Kubernetes API\. Vars: \$NELM\_NO\_VERIFY\_KUBE\_TLS, \$NELM\_RELEASE\_PLAN\_INSTALL\_NO\_VERIFY\_KUBE\_TLS


**Performance options:**

- `--kube-burst-limit` (default: `100`)

  Burst limit for requests to Kubernetes\. Vars: \$NELM\_KUBE\_BURST\_LIMIT, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_BURST\_LIMIT

- `--kube-qps-limit` (default: `30`)

  Queries Per Second limit for requests to Kubernetes\. Vars: \$NELM\_KUBE\_QPS\_LIMIT, \$NELM\_RELEASE\_PLAN\_INSTALL\_KUBE\_QPS\_LIMIT

- `--network-parallelism` (default: `30`)

  Limit of network\-related tasks to run in parallel\. Vars: \$NELM\_NETWORK\_PARALLELISM, \$NELM\_RELEASE\_PLAN\_INSTALL\_NETWORK\_PARALLELISM


**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Allowed: auto, off, on\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_RELEASE\_PLAN\_INSTALL\_COLOR\_MODE

- `--log-level` (default: `"info"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_RELEASE\_PLAN\_INSTALL\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_RELEASE\_PLAN\_INSTALL\_LOG\_WIDTH

- `--release-storage` (default: `""`)

  How releases should be stored\. Var: \$NELM\_RELEASE\_STORAGE

- `--release-storage-sql-connection` (default: `""`)

  SQL connection string for MySQL release storage driver\. Var: \$NELM\_RELEASE\_STORAGE\_SQL\_CONNECTION

- `--temp-dir` (default: `""`)

  The directory for temporary files\. By default, create a new directory in the default system directory for temporary files\. Var: \$NELM\_TEMP\_DIR


### release uninstall

Uninstall a Helm Release from Kubernetes\.

**Usage:**

```shell
nelm release uninstall [options...] -n namespace -r release
```

**Options:**

- `--delete-namespace` (default: `false`)

  Delete the release namespace\. Var: \$NELM\_RELEASE\_UNINSTALL\_DELETE\_NAMESPACE

- `--delete-propagation` (default: `"Background"`)

  Default delete propagation strategy\. Vars: \$NELM\_DELETE\_PROPAGATION, \$NELM\_RELEASE\_UNINSTALL\_DELETE\_PROPAGATION

- `-n`, `--namespace` (default: `""`)

  The release namespace\. Resources with no namespace will be deployed here\. Vars: \$NELM\_NAMESPACE, \$NELM\_RELEASE\_UNINSTALL\_NAMESPACE

- `--no-remove-manual-changes` (default: `false`)

  Don't remove fields added manually to the resource in the cluster if fields aren't present in the manifest\. Vars: \$NELM\_NO\_REMOVE\_MANUAL\_CHANGES, \$NELM\_RELEASE\_UNINSTALL\_NO\_REMOVE\_MANUAL\_CHANGES

- `-r`, `--release` (default: `""`)

  The release name\. Must be unique within the release namespace\. Vars: \$NELM\_RELEASE, \$NELM\_RELEASE\_UNINSTALL\_RELEASE

- `--save-graph-to` (default: `""`)

  Save the Graphviz uninstall graph to a file\. Var: \$NELM\_RELEASE\_UNINSTALL\_SAVE\_GRAPH\_TO

- `--save-report-to` (default: `""`)

  Save the uninstall report to a file\. Var: \$NELM\_RELEASE\_UNINSTALL\_SAVE\_REPORT\_TO

- `--timeout` (default: `0s`)

  Fail if not finished in time\. On failure, cleanup gets the same time again\. Vars: \$NELM\_TIMEOUT, \$NELM\_RELEASE\_UNINSTALL\_TIMEOUT


**Patch options:**

- `--no-default-patches` (default: `false`)

  Ignore patches\.yaml of the top\-level chart and subcharts\. Vars: \$NELM\_NO\_DEFAULT\_PATCHES, \$NELM\_RELEASE\_UNINSTALL\_NO\_DEFAULT\_PATCHES

- `--patches` (default: `[]`)

  Additional patches files \(diff patches for drift detection\)\. Vars: \$NELM\_PATCHES, \$NELM\_RELEASE\_UNINSTALL\_PATCHES


**Progress options:**

- `--no-final-tracking` (default: `false`)

  By default disable tracking operations that have no create/update/delete resource operations after them, which are most tracking operations, to speed up the release\. Vars: \$NELM\_NO\_FINAL\_TRACKING, \$NELM\_RELEASE\_UNINSTALL\_NO\_FINAL\_TRACKING

- `--no-pod-logs` (default: `false`)

  Disable Pod logs collection and printing\. Vars: \$NELM\_NO\_POD\_LOGS, \$NELM\_RELEASE\_UNINSTALL\_NO\_POD\_LOGS

- `--no-show-progress` (default: `false`)

  Don't show logs, events and real\-time info about release resources\. Vars: \$NELM\_NO\_SHOW\_PROGRESS, \$NELM\_RELEASE\_UNINSTALL\_NO\_SHOW\_PROGRESS

- `--progress-interval` (default: `5s`)

  How often to print new logs, events and real\-time info about release resources\. Vars: \$NELM\_PROGRESS\_INTERVAL, \$NELM\_RELEASE\_UNINSTALL\_PROGRESS\_INTERVAL

- `--resource-creation-timeout` (default: `0s`)

  Fail if resource creation tracking did not finish in time\. Vars: \$NELM\_RESOURCE\_CREATION\_TIMEOUT, \$NELM\_RELEASE\_UNINSTALL\_RESOURCE\_CREATION\_TIMEOUT

- `--resource-deletion-timeout` (default: `0s`)

  Fail if resource deletion tracking did not finish in time\. Vars: \$NELM\_RESOURCE\_DELETION\_TIMEOUT, \$NELM\_RELEASE\_UNINSTALL\_RESOURCE\_DELETION\_TIMEOUT

- `--resource-readiness-timeout` (default: `0s`)

  Fail if resource readiness tracking did not finish in time\. Vars: \$NELM\_RESOURCE\_READINESS\_TIMEOUT, \$NELM\_RELEASE\_UNINSTALL\_RESOURCE\_READINESS\_TIMEOUT


**Kubernetes connection options:**

- `--kube-api-server` (default: `""`)

  Kubernetes API server address\. Vars: \$NELM\_KUBE\_API\_SERVER, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_API\_SERVER

- `--kube-api-server-tls-name` (default: `""`)

  Server name for Kubernetes API TLS validation, if different from the hostname of Kubernetes API server\. Vars: \$NELM\_KUBE\_API\_SERVER\_TLS\_NAME, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_API\_SERVER\_TLS\_NAME

- `--kube-auth-password` (default: `""`)

  Basic auth password for Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_PASSWORD, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_AUTH\_PASSWORD

- `--kube-auth-provider` (default: `""`)

  Auth provider name for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_AUTH\_PROVIDER, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_AUTH\_PROVIDER

- `--kube-auth-provider-config` (default: `{}`)

  Auth provider config for authentication in Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_PROVIDER\_CONFIG, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_AUTH\_PROVIDER\_CONFIG

- `--kube-auth-username` (default: `""`)

  Basic auth username for Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_USERNAME, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_AUTH\_USERNAME

- `--kube-ca` (default: `""`)

  Path to Kubernetes API server TLS CA file\. Vars: \$NELM\_KUBE\_CA, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_CA

- `--kube-ca-data` (default: `""`)

  Pass Kubernetes API server TLS CA data\. Vars: \$NELM\_KUBE\_CA\_DATA, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_CA\_DATA

- `--kube-cert` (default: `""`)

  Path to PEM\-encoded TLS client cert for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_CERT, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_CERT

- `--kube-cert-data` (default: `""`)

  Pass PEM\-encoded TLS client cert for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_CERT\_DATA, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_CERT\_DATA

- `--kube-config` (default: `[]`)

  Kubeconfig path\(s\)\. If multiple specified, their contents are merged\. Vars: \$KUBECONFIG, \$NELM\_KUBE\_CONFIG\_\*, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_CONFIG\_\*

- `--kube-config-base64` (default: `""`)

  Pass Kubeconfig file content encoded as base64\. Vars: \$NELM\_KUBE\_CONFIG\_BASE\_64, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_CONFIG\_BASE\_64

- `--kube-context` (default: `""`)

  Use specified Kubeconfig context\. Vars: \$NELM\_KUBE\_CONTEXT, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_CONTEXT

- `--kube-context-cluster` (default: `""`)

  Use cluster from Kubeconfig for current context\. Vars: \$NELM\_KUBE\_CONTEXT\_CLUSTER, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_CONTEXT\_CLUSTER

- `--kube-context-user` (default: `""`)

  Use user from Kubeconfig for current context\. Vars: \$NELM\_KUBE\_CONTEXT\_USER, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_CONTEXT\_USER

- `--kube-impersonate-group` (default: `[]`)

  Sets Impersonate\-Group headers when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_GROUP, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_IMPERSONATE\_GROUP

- `--kube-impersonate-uid` (default: `""`)

  Sets Impersonate\-Uid header when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_UID, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_IMPERSONATE\_UID

- `--kube-impersonate-user` (default: `""`)

  Sets Impersonate\-User header when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_USER, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_IMPERSONATE\_USER

- `--kube-key` (default: `""`)

  Path to PEM\-encoded TLS client key for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_KEY, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_KEY

- `--kube-key-data` (default: `""`)

  Pass PEM\-encoded TLS client key for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_KEY\_DATA, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_KEY\_DATA

- `--kube-proxy-url` (default: `""`)

  Proxy URL to use for proxying all requests to Kubernetes API\. Vars: \$NELM\_KUBE\_PROXY\_URL, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_PROXY\_URL

- `--kube-request-timeout` (default: `0s`)

  Timeout for all requests to Kubernetes API\. Vars: \$NELM\_KUBE\_REQUEST\_TIMEOUT, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_REQUEST\_TIMEOUT

- `--kube-token` (default: `""`)

  Bearer token for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_TOKEN, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_TOKEN

- `--kube-token-path` (default: `""`)

  Path to file with bearer token for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_TOKEN\_PATH, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_TOKEN\_PATH

- `--no-verify-kube-tls` (default: `false`)

  Don't verify TLS certificates of Kubernetes API\. Vars: \$NELM\_NO\_VERIFY\_KUBE\_TLS, \$NELM\_RELEASE\_UNINSTALL\_NO\_VERIFY\_KUBE\_TLS


**Performance options:**

- `--kube-burst-limit` (default: `100`)

  Burst limit for requests to Kubernetes\. Vars: \$NELM\_KUBE\_BURST\_LIMIT, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_BURST\_LIMIT

- `--kube-qps-limit` (default: `30`)

  Queries Per Second limit for requests to Kubernetes\. Vars: \$NELM\_KUBE\_QPS\_LIMIT, \$NELM\_RELEASE\_UNINSTALL\_KUBE\_QPS\_LIMIT

- `--network-parallelism` (default: `30`)

  Limit of network\-related tasks to run in parallel\. Vars: \$NELM\_NETWORK\_PARALLELISM, \$NELM\_RELEASE\_UNINSTALL\_NETWORK\_PARALLELISM


**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Allowed: auto, off, on\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_RELEASE\_UNINSTALL\_COLOR\_MODE

- `--log-level` (default: `"info"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_RELEASE\_UNINSTALL\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_RELEASE\_UNINSTALL\_LOG\_WIDTH

- `--release-history-limit` (default: `10`)

  Limit the number of releases in release history\. When limit is exceeded the oldest releases are deleted\. Release resources are not affected\. Var: \$NELM\_RELEASE\_HISTORY\_LIMIT

- `--release-storage` (default: `""`)

  How releases should be stored\. Var: \$NELM\_RELEASE\_STORAGE

- `--release-storage-sql-connection` (default: `""`)

  SQL connection string for MySQL release storage driver\. Var: \$NELM\_RELEASE\_STORAGE\_SQL\_CONNECTION

- `--temp-dir` (default: `""`)

  The directory for temporary files\. By default, create a new directory in the default system directory for temporary files\. Var: \$NELM\_TEMP\_DIR


### release history

Show release history\.

**Usage:**

```shell
nelm release history [options...] -n namespace -r release 
```

**Options:**

- `-n`, `--namespace` (default: `""`)

  The release namespace\. Resources with no namespace will be deployed here\. Vars: \$NELM\_NAMESPACE, \$NELM\_RELEASE\_HISTORY\_NAMESPACE

- `-r`, `--release` (default: `""`)

  The release name\. Must be unique within the release namespace\. Vars: \$NELM\_RELEASE, \$NELM\_RELEASE\_HISTORY\_RELEASE

- `--revisions-limit` (default: `0`)

  Maximum number of revisions to show\. 0 means no limit\. Vars: \$NELM\_REVISIONS\_LIMIT, \$NELM\_RELEASE\_HISTORY\_REVISIONS\_LIMIT


**Kubernetes connection options:**

- `--kube-api-server` (default: `""`)

  Kubernetes API server address\. Vars: \$NELM\_KUBE\_API\_SERVER, \$NELM\_RELEASE\_HISTORY\_KUBE\_API\_SERVER

- `--kube-api-server-tls-name` (default: `""`)

  Server name for Kubernetes API TLS validation, if different from the hostname of Kubernetes API server\. Vars: \$NELM\_KUBE\_API\_SERVER\_TLS\_NAME, \$NELM\_RELEASE\_HISTORY\_KUBE\_API\_SERVER\_TLS\_NAME

- `--kube-auth-password` (default: `""`)

  Basic auth password for Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_PASSWORD, \$NELM\_RELEASE\_HISTORY\_KUBE\_AUTH\_PASSWORD

- `--kube-auth-provider` (default: `""`)

  Auth provider name for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_AUTH\_PROVIDER, \$NELM\_RELEASE\_HISTORY\_KUBE\_AUTH\_PROVIDER

- `--kube-auth-provider-config` (default: `{}`)

  Auth provider config for authentication in Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_PROVIDER\_CONFIG, \$NELM\_RELEASE\_HISTORY\_KUBE\_AUTH\_PROVIDER\_CONFIG

- `--kube-auth-username` (default: `""`)

  Basic auth username for Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_USERNAME, \$NELM\_RELEASE\_HISTORY\_KUBE\_AUTH\_USERNAME

- `--kube-ca` (default: `""`)

  Path to Kubernetes API server TLS CA file\. Vars: \$NELM\_KUBE\_CA, \$NELM\_RELEASE\_HISTORY\_KUBE\_CA

- `--kube-ca-data` (default: `""`)

  Pass Kubernetes API server TLS CA data\. Vars: \$NELM\_KUBE\_CA\_DATA, \$NELM\_RELEASE\_HISTORY\_KUBE\_CA\_DATA

- `--kube-cert` (default: `""`)

  Path to PEM\-encoded TLS client cert for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_CERT, \$NELM\_RELEASE\_HISTORY\_KUBE\_CERT

- `--kube-cert-data` (default: `""`)

  Pass PEM\-encoded TLS client cert for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_CERT\_DATA, \$NELM\_RELEASE\_HISTORY\_KUBE\_CERT\_DATA

- `--kube-config` (default: `[]`)

  Kubeconfig path\(s\)\. If multiple specified, their contents are merged\. Vars: \$KUBECONFIG, \$NELM\_KUBE\_CONFIG\_\*, \$NELM\_RELEASE\_HISTORY\_KUBE\_CONFIG\_\*

- `--kube-config-base64` (default: `""`)

  Pass Kubeconfig file content encoded as base64\. Vars: \$NELM\_KUBE\_CONFIG\_BASE\_64, \$NELM\_RELEASE\_HISTORY\_KUBE\_CONFIG\_BASE\_64

- `--kube-context` (default: `""`)

  Use specified Kubeconfig context\. Vars: \$NELM\_KUBE\_CONTEXT, \$NELM\_RELEASE\_HISTORY\_KUBE\_CONTEXT

- `--kube-context-cluster` (default: `""`)

  Use cluster from Kubeconfig for current context\. Vars: \$NELM\_KUBE\_CONTEXT\_CLUSTER, \$NELM\_RELEASE\_HISTORY\_KUBE\_CONTEXT\_CLUSTER

- `--kube-context-user` (default: `""`)

  Use user from Kubeconfig for current context\. Vars: \$NELM\_KUBE\_CONTEXT\_USER, \$NELM\_RELEASE\_HISTORY\_KUBE\_CONTEXT\_USER

- `--kube-impersonate-group` (default: `[]`)

  Sets Impersonate\-Group headers when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_GROUP, \$NELM\_RELEASE\_HISTORY\_KUBE\_IMPERSONATE\_GROUP

- `--kube-impersonate-uid` (default: `""`)

  Sets Impersonate\-Uid header when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_UID, \$NELM\_RELEASE\_HISTORY\_KUBE\_IMPERSONATE\_UID

- `--kube-impersonate-user` (default: `""`)

  Sets Impersonate\-User header when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_USER, \$NELM\_RELEASE\_HISTORY\_KUBE\_IMPERSONATE\_USER

- `--kube-key` (default: `""`)

  Path to PEM\-encoded TLS client key for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_KEY, \$NELM\_RELEASE\_HISTORY\_KUBE\_KEY

- `--kube-key-data` (default: `""`)

  Pass PEM\-encoded TLS client key for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_KEY\_DATA, \$NELM\_RELEASE\_HISTORY\_KUBE\_KEY\_DATA

- `--kube-proxy-url` (default: `""`)

  Proxy URL to use for proxying all requests to Kubernetes API\. Vars: \$NELM\_KUBE\_PROXY\_URL, \$NELM\_RELEASE\_HISTORY\_KUBE\_PROXY\_URL

- `--kube-request-timeout` (default: `0s`)

  Timeout for all requests to Kubernetes API\. Vars: \$NELM\_KUBE\_REQUEST\_TIMEOUT, \$NELM\_RELEASE\_HISTORY\_KUBE\_REQUEST\_TIMEOUT

- `--kube-token` (default: `""`)

  Bearer token for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_TOKEN, \$NELM\_RELEASE\_HISTORY\_KUBE\_TOKEN

- `--kube-token-path` (default: `""`)

  Path to file with bearer token for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_TOKEN\_PATH, \$NELM\_RELEASE\_HISTORY\_KUBE\_TOKEN\_PATH

- `--no-verify-kube-tls` (default: `false`)

  Don't verify TLS certificates of Kubernetes API\. Vars: \$NELM\_NO\_VERIFY\_KUBE\_TLS, \$NELM\_RELEASE\_HISTORY\_NO\_VERIFY\_KUBE\_TLS


**Performance options:**

- `--kube-burst-limit` (default: `100`)

  Burst limit for requests to Kubernetes\. Vars: \$NELM\_KUBE\_BURST\_LIMIT, \$NELM\_RELEASE\_HISTORY\_KUBE\_BURST\_LIMIT

- `--kube-qps-limit` (default: `30`)

  Queries Per Second limit for requests to Kubernetes\. Vars: \$NELM\_KUBE\_QPS\_LIMIT, \$NELM\_RELEASE\_HISTORY\_KUBE\_QPS\_LIMIT


**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Allowed: auto, off, on\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_RELEASE\_HISTORY\_COLOR\_MODE

- `--log-level` (default: `"error"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_RELEASE\_HISTORY\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_RELEASE\_HISTORY\_LOG\_WIDTH

- `--output-format` (default: `"table"`)

  Result output format\. Vars: \$NELM\_OUTPUT\_FORMAT, \$NELM\_RELEASE\_HISTORY\_OUTPUT\_FORMAT

- `--release-storage` (default: `""`)

  How releases should be stored\. Var: \$NELM\_RELEASE\_STORAGE

- `--release-storage-sql-connection` (default: `""`)

  SQL connection string for MySQL release storage driver\. Var: \$NELM\_RELEASE\_STORAGE\_SQL\_CONNECTION

- `--temp-dir` (default: `""`)

  The directory for temporary files\. By default, create a new directory in the default system directory for temporary files\. Var: \$NELM\_TEMP\_DIR


### release list

List all deployed releases\.

**Usage:**

```shell
nelm release list [options...] [-n namespace]
```

**Options:**

- `-n`, `--namespace` (default: `""`)

  The release namespace\. Query all namespaces if not specified\. Vars: \$NELM\_NAMESPACE, \$NELM\_RELEASE\_LIST\_NAMESPACE

- `--release-label-selector` (default: `""`)

  Kubernetes label selector for stored revisions; list the latest matching revision of each release\. Vars: \$NELM\_RELEASE\_LABEL\_SELECTOR, \$NELM\_RELEASE\_LIST\_RELEASE\_LABEL\_SELECTOR


**Kubernetes connection options:**

- `--kube-api-server` (default: `""`)

  Kubernetes API server address\. Vars: \$NELM\_KUBE\_API\_SERVER, \$NELM\_RELEASE\_LIST\_KUBE\_API\_SERVER

- `--kube-api-server-tls-name` (default: `""`)

  Server name for Kubernetes API TLS validation, if different from the hostname of Kubernetes API server\. Vars: \$NELM\_KUBE\_API\_SERVER\_TLS\_NAME, \$NELM\_RELEASE\_LIST\_KUBE\_API\_SERVER\_TLS\_NAME

- `--kube-auth-password` (default: `""`)

  Basic auth password for Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_PASSWORD, \$NELM\_RELEASE\_LIST\_KUBE\_AUTH\_PASSWORD

- `--kube-auth-provider` (default: `""`)

  Auth provider name for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_AUTH\_PROVIDER, \$NELM\_RELEASE\_LIST\_KUBE\_AUTH\_PROVIDER

- `--kube-auth-provider-config` (default: `{}`)

  Auth provider config for authentication in Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_PROVIDER\_CONFIG, \$NELM\_RELEASE\_LIST\_KUBE\_AUTH\_PROVIDER\_CONFIG

- `--kube-auth-username` (default: `""`)

  Basic auth username for Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_USERNAME, \$NELM\_RELEASE\_LIST\_KUBE\_AUTH\_USERNAME

- `--kube-ca` (default: `""`)

  Path to Kubernetes API server TLS CA file\. Vars: \$NELM\_KUBE\_CA, \$NELM\_RELEASE\_LIST\_KUBE\_CA

- `--kube-ca-data` (default: `""`)

  Pass Kubernetes API server TLS CA data\. Vars: \$NELM\_KUBE\_CA\_DATA, \$NELM\_RELEASE\_LIST\_KUBE\_CA\_DATA

- `--kube-cert` (default: `""`)

  Path to PEM\-encoded TLS client cert for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_CERT, \$NELM\_RELEASE\_LIST\_KUBE\_CERT

- `--kube-cert-data` (default: `""`)

  Pass PEM\-encoded TLS client cert for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_CERT\_DATA, \$NELM\_RELEASE\_LIST\_KUBE\_CERT\_DATA

- `--kube-config` (default: `[]`)

  Kubeconfig path\(s\)\. If multiple specified, their contents are merged\. Vars: \$KUBECONFIG, \$NELM\_KUBE\_CONFIG\_\*, \$NELM\_RELEASE\_LIST\_KUBE\_CONFIG\_\*

- `--kube-config-base64` (default: `""`)

  Pass Kubeconfig file content encoded as base64\. Vars: \$NELM\_KUBE\_CONFIG\_BASE\_64, \$NELM\_RELEASE\_LIST\_KUBE\_CONFIG\_BASE\_64

- `--kube-context` (default: `""`)

  Use specified Kubeconfig context\. Vars: \$NELM\_KUBE\_CONTEXT, \$NELM\_RELEASE\_LIST\_KUBE\_CONTEXT

- `--kube-context-cluster` (default: `""`)

  Use cluster from Kubeconfig for current context\. Vars: \$NELM\_KUBE\_CONTEXT\_CLUSTER, \$NELM\_RELEASE\_LIST\_KUBE\_CONTEXT\_CLUSTER

- `--kube-context-user` (default: `""`)

  Use user from Kubeconfig for current context\. Vars: \$NELM\_KUBE\_CONTEXT\_USER, \$NELM\_RELEASE\_LIST\_KUBE\_CONTEXT\_USER

- `--kube-impersonate-group` (default: `[]`)

  Sets Impersonate\-Group headers when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_GROUP, \$NELM\_RELEASE\_LIST\_KUBE\_IMPERSONATE\_GROUP

- `--kube-impersonate-uid` (default: `""`)

  Sets Impersonate\-Uid header when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_UID, \$NELM\_RELEASE\_LIST\_KUBE\_IMPERSONATE\_UID

- `--kube-impersonate-user` (default: `""`)

  Sets Impersonate\-User header when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_USER, \$NELM\_RELEASE\_LIST\_KUBE\_IMPERSONATE\_USER

- `--kube-key` (default: `""`)

  Path to PEM\-encoded TLS client key for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_KEY, \$NELM\_RELEASE\_LIST\_KUBE\_KEY

- `--kube-key-data` (default: `""`)

  Pass PEM\-encoded TLS client key for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_KEY\_DATA, \$NELM\_RELEASE\_LIST\_KUBE\_KEY\_DATA

- `--kube-proxy-url` (default: `""`)

  Proxy URL to use for proxying all requests to Kubernetes API\. Vars: \$NELM\_KUBE\_PROXY\_URL, \$NELM\_RELEASE\_LIST\_KUBE\_PROXY\_URL

- `--kube-request-timeout` (default: `0s`)

  Timeout for all requests to Kubernetes API\. Vars: \$NELM\_KUBE\_REQUEST\_TIMEOUT, \$NELM\_RELEASE\_LIST\_KUBE\_REQUEST\_TIMEOUT

- `--kube-token` (default: `""`)

  Bearer token for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_TOKEN, \$NELM\_RELEASE\_LIST\_KUBE\_TOKEN

- `--kube-token-path` (default: `""`)

  Path to file with bearer token for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_TOKEN\_PATH, \$NELM\_RELEASE\_LIST\_KUBE\_TOKEN\_PATH

- `--no-verify-kube-tls` (default: `false`)

  Don't verify TLS certificates of Kubernetes API\. Vars: \$NELM\_NO\_VERIFY\_KUBE\_TLS, \$NELM\_RELEASE\_LIST\_NO\_VERIFY\_KUBE\_TLS


**Performance options:**

- `--kube-burst-limit` (default: `100`)

  Burst limit for requests to Kubernetes\. Vars: \$NELM\_KUBE\_BURST\_LIMIT, \$NELM\_RELEASE\_LIST\_KUBE\_BURST\_LIMIT

- `--kube-qps-limit` (default: `30`)

  Queries Per Second limit for requests to Kubernetes\. Vars: \$NELM\_KUBE\_QPS\_LIMIT, \$NELM\_RELEASE\_LIST\_KUBE\_QPS\_LIMIT

- `--network-parallelism` (default: `30`)

  Limit of network\-related tasks to run in parallel\. Vars: \$NELM\_NETWORK\_PARALLELISM, \$NELM\_RELEASE\_LIST\_NETWORK\_PARALLELISM


**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Allowed: auto, off, on\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_RELEASE\_LIST\_COLOR\_MODE

- `--log-level` (default: `"error"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_RELEASE\_LIST\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_RELEASE\_LIST\_LOG\_WIDTH

- `--output-format` (default: `"table"`)

  Result output format\. Vars: \$NELM\_OUTPUT\_FORMAT, \$NELM\_RELEASE\_LIST\_OUTPUT\_FORMAT

- `--release-storage` (default: `""`)

  How releases should be stored\. Var: \$NELM\_RELEASE\_STORAGE

- `--release-storage-sql-connection` (default: `""`)

  SQL connection string for MySQL release storage driver\. Var: \$NELM\_RELEASE\_STORAGE\_SQL\_CONNECTION

- `--temp-dir` (default: `""`)

  The directory for temporary files\. By default, create a new directory in the default system directory for temporary files\. Var: \$NELM\_TEMP\_DIR


### release get

Get information about a deployed release\.

**Usage:**

```shell
nelm release get [options...] -n namespace -r release [revision]
```

**Options:**

- `-n`, `--namespace` (default: `""`)

  The release namespace\. Resources with no namespace will be deployed here\. Vars: \$NELM\_NAMESPACE, \$NELM\_RELEASE\_GET\_NAMESPACE

- `--print-values` (default: `false`)

  Print Values of the last Helm release\. Var: \$NELM\_RELEASE\_GET\_PRINT\_VALUES

- `-r`, `--release` (default: `""`)

  The release name\. Must be unique within the release namespace\. Vars: \$NELM\_RELEASE, \$NELM\_RELEASE\_GET\_RELEASE


**Kubernetes connection options:**

- `--kube-api-server` (default: `""`)

  Kubernetes API server address\. Vars: \$NELM\_KUBE\_API\_SERVER, \$NELM\_RELEASE\_GET\_KUBE\_API\_SERVER

- `--kube-api-server-tls-name` (default: `""`)

  Server name for Kubernetes API TLS validation, if different from the hostname of Kubernetes API server\. Vars: \$NELM\_KUBE\_API\_SERVER\_TLS\_NAME, \$NELM\_RELEASE\_GET\_KUBE\_API\_SERVER\_TLS\_NAME

- `--kube-auth-password` (default: `""`)

  Basic auth password for Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_PASSWORD, \$NELM\_RELEASE\_GET\_KUBE\_AUTH\_PASSWORD

- `--kube-auth-provider` (default: `""`)

  Auth provider name for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_AUTH\_PROVIDER, \$NELM\_RELEASE\_GET\_KUBE\_AUTH\_PROVIDER

- `--kube-auth-provider-config` (default: `{}`)

  Auth provider config for authentication in Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_PROVIDER\_CONFIG, \$NELM\_RELEASE\_GET\_KUBE\_AUTH\_PROVIDER\_CONFIG

- `--kube-auth-username` (default: `""`)

  Basic auth username for Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_USERNAME, \$NELM\_RELEASE\_GET\_KUBE\_AUTH\_USERNAME

- `--kube-ca` (default: `""`)

  Path to Kubernetes API server TLS CA file\. Vars: \$NELM\_KUBE\_CA, \$NELM\_RELEASE\_GET\_KUBE\_CA

- `--kube-ca-data` (default: `""`)

  Pass Kubernetes API server TLS CA data\. Vars: \$NELM\_KUBE\_CA\_DATA, \$NELM\_RELEASE\_GET\_KUBE\_CA\_DATA

- `--kube-cert` (default: `""`)

  Path to PEM\-encoded TLS client cert for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_CERT, \$NELM\_RELEASE\_GET\_KUBE\_CERT

- `--kube-cert-data` (default: `""`)

  Pass PEM\-encoded TLS client cert for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_CERT\_DATA, \$NELM\_RELEASE\_GET\_KUBE\_CERT\_DATA

- `--kube-config` (default: `[]`)

  Kubeconfig path\(s\)\. If multiple specified, their contents are merged\. Vars: \$KUBECONFIG, \$NELM\_KUBE\_CONFIG\_\*, \$NELM\_RELEASE\_GET\_KUBE\_CONFIG\_\*

- `--kube-config-base64` (default: `""`)

  Pass Kubeconfig file content encoded as base64\. Vars: \$NELM\_KUBE\_CONFIG\_BASE\_64, \$NELM\_RELEASE\_GET\_KUBE\_CONFIG\_BASE\_64

- `--kube-context` (default: `""`)

  Use specified Kubeconfig context\. Vars: \$NELM\_KUBE\_CONTEXT, \$NELM\_RELEASE\_GET\_KUBE\_CONTEXT

- `--kube-context-cluster` (default: `""`)

  Use cluster from Kubeconfig for current context\. Vars: \$NELM\_KUBE\_CONTEXT\_CLUSTER, \$NELM\_RELEASE\_GET\_KUBE\_CONTEXT\_CLUSTER

- `--kube-context-user` (default: `""`)

  Use user from Kubeconfig for current context\. Vars: \$NELM\_KUBE\_CONTEXT\_USER, \$NELM\_RELEASE\_GET\_KUBE\_CONTEXT\_USER

- `--kube-impersonate-group` (default: `[]`)

  Sets Impersonate\-Group headers when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_GROUP, \$NELM\_RELEASE\_GET\_KUBE\_IMPERSONATE\_GROUP

- `--kube-impersonate-uid` (default: `""`)

  Sets Impersonate\-Uid header when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_UID, \$NELM\_RELEASE\_GET\_KUBE\_IMPERSONATE\_UID

- `--kube-impersonate-user` (default: `""`)

  Sets Impersonate\-User header when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_USER, \$NELM\_RELEASE\_GET\_KUBE\_IMPERSONATE\_USER

- `--kube-key` (default: `""`)

  Path to PEM\-encoded TLS client key for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_KEY, \$NELM\_RELEASE\_GET\_KUBE\_KEY

- `--kube-key-data` (default: `""`)

  Pass PEM\-encoded TLS client key for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_KEY\_DATA, \$NELM\_RELEASE\_GET\_KUBE\_KEY\_DATA

- `--kube-proxy-url` (default: `""`)

  Proxy URL to use for proxying all requests to Kubernetes API\. Vars: \$NELM\_KUBE\_PROXY\_URL, \$NELM\_RELEASE\_GET\_KUBE\_PROXY\_URL

- `--kube-request-timeout` (default: `0s`)

  Timeout for all requests to Kubernetes API\. Vars: \$NELM\_KUBE\_REQUEST\_TIMEOUT, \$NELM\_RELEASE\_GET\_KUBE\_REQUEST\_TIMEOUT

- `--kube-token` (default: `""`)

  Bearer token for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_TOKEN, \$NELM\_RELEASE\_GET\_KUBE\_TOKEN

- `--kube-token-path` (default: `""`)

  Path to file with bearer token for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_TOKEN\_PATH, \$NELM\_RELEASE\_GET\_KUBE\_TOKEN\_PATH

- `--no-verify-kube-tls` (default: `false`)

  Don't verify TLS certificates of Kubernetes API\. Vars: \$NELM\_NO\_VERIFY\_KUBE\_TLS, \$NELM\_RELEASE\_GET\_NO\_VERIFY\_KUBE\_TLS


**Performance options:**

- `--kube-burst-limit` (default: `100`)

  Burst limit for requests to Kubernetes\. Vars: \$NELM\_KUBE\_BURST\_LIMIT, \$NELM\_RELEASE\_GET\_KUBE\_BURST\_LIMIT

- `--kube-qps-limit` (default: `30`)

  Queries Per Second limit for requests to Kubernetes\. Vars: \$NELM\_KUBE\_QPS\_LIMIT, \$NELM\_RELEASE\_GET\_KUBE\_QPS\_LIMIT

- `--network-parallelism` (default: `30`)

  Limit of network\-related tasks to run in parallel\. Vars: \$NELM\_NETWORK\_PARALLELISM, \$NELM\_RELEASE\_GET\_NETWORK\_PARALLELISM


**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Allowed: auto, off, on\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_RELEASE\_GET\_COLOR\_MODE

- `--log-level` (default: `"error"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_RELEASE\_GET\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_RELEASE\_GET\_LOG\_WIDTH

- `--output-format` (default: `"yaml"`)

  Result output format\. Vars: \$NELM\_OUTPUT\_FORMAT, \$NELM\_RELEASE\_GET\_OUTPUT\_FORMAT

- `--release-storage` (default: `""`)

  How releases should be stored\. Var: \$NELM\_RELEASE\_STORAGE

- `--release-storage-sql-connection` (default: `""`)

  SQL connection string for MySQL release storage driver\. Var: \$NELM\_RELEASE\_STORAGE\_SQL\_CONNECTION

- `--temp-dir` (default: `""`)

  The directory for temporary files\. By default, create a new directory in the default system directory for temporary files\. Var: \$NELM\_TEMP\_DIR


### release plan show

Show plan artifact planned changes\.

**Usage:**

```shell
nelm release plan show [options...] plan.json
```

**Options:**

- `--secret-key` (default: `""`)

  Secret key for decrypting the plan artifact\. Vars: \$NELM\_SECRET\_KEY, \$NELM\_RELEASE\_PLAN\_SHOW\_SECRET\_KEY

- `--secret-work-dir` (default: `""`)

  Working directory for secret operations\. Vars: \$NELM\_SECRET\_WORK\_DIR, \$NELM\_RELEASE\_PLAN\_SHOW\_SECRET\_WORK\_DIR

- `--show-insignificant-diffs` (default: `false`)

  Show insignificant diff lines\. Var: \$NELM\_RELEASE\_PLAN\_SHOW\_SHOW\_INSIGNIFICANT\_DIFFS

- `--show-sensitive-diffs` (default: `false`)

  Show sensitive diff lines\. Var: \$NELM\_RELEASE\_PLAN\_SHOW\_SHOW\_SENSITIVE\_DIFFS

- `--show-verbose-crd-diffs` (default: `false`)

  Show verbose CRD diff lines\. Var: \$NELM\_RELEASE\_PLAN\_SHOW\_SHOW\_VERBOSE\_CRD\_DIFFS


**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Allowed: auto, off, on\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_RELEASE\_PLAN\_SHOW\_COLOR\_MODE

- `--log-level` (default: `"info"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_RELEASE\_PLAN\_SHOW\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_RELEASE\_PLAN\_SHOW\_LOG\_WIDTH

- `--temp-dir` (default: `""`)

  Temporary directory for operation\. Vars: \$NELM\_TEMP\_DIR, \$NELM\_RELEASE\_PLAN\_SHOW\_TEMP\_DIR


### chart lint

Lint a chart\.

**Usage:**

```shell
nelm chart lint [options...] [chart-dir|chart-repo-name/chart-name|chart-archive|chart-archive-url]
```

**Options:**

- `--chart-version` (default: `""`)

  Choose a remote chart version, otherwise the latest version is used\. Vars: \$NELM\_CHART\_VERSION, \$NELM\_CHART\_LINT\_CHART\_VERSION

- `--delete-propagation` (default: `"Background"`)

  Default delete propagation strategy\. Vars: \$NELM\_DELETE\_PROPAGATION, \$NELM\_CHART\_LINT\_DELETE\_PROPAGATION

- `--extra-apiversions` (default: `[]`)

  Extra Kubernetes API versions passed to \$\.Capabilities\.APIVersions\. Vars: \$NELM\_EXTRA\_APIVERSIONS\_\*, \$NELM\_CHART\_LINT\_EXTRA\_APIVERSIONS\_\*

- `--force-adoption` (default: `false`)

  Always adopt resources, even if they belong to a different Helm release\. Vars: \$NELM\_FORCE\_ADOPTION, \$NELM\_CHART\_LINT\_FORCE\_ADOPTION

- `--kube-version` (default: `"1.36.0"`)

  Kubernetes version stub for non\-remote mode\. Var: \$NELM\_CHART\_LINT\_KUBE\_VERSION

- `--lookup-resources` (default: `[]`)

  Manifest files used as a cluster stub for the lookup template function in non\-remote mode\. Multi\-document and kind:List supported\. Namespaced resources must set metadata\.namespace, otherwise namespace\-scoped lookups ignore the requested namespace\. Vars: \$NELM\_LOOKUP\_RESOURCES\_\*, \$NELM\_CHART\_LINT\_LOOKUP\_RESOURCES\_\*

- `-n`, `--namespace` (default: `""`)

  The release namespace\. Resources with no namespace will be deployed here\. Defaults to the one recorded in the chart's \.werf\-data, else to a stub\. Vars: \$NELM\_NAMESPACE, \$NELM\_CHART\_LINT\_NAMESPACE

- `--no-remove-manual-changes` (default: `false`)

  Don't remove fields added manually to the resource in the cluster if fields aren't present in the manifest\. Vars: \$NELM\_NO\_REMOVE\_MANUAL\_CHANGES, \$NELM\_CHART\_LINT\_NO\_REMOVE\_MANUAL\_CHANGES

- `--provenance-keyring` (default: `""`)

  Path to keyring containing public keys to verify chart provenance\. Vars: \$NELM\_PROVENANCE\_KEYRING, \$NELM\_CHART\_LINT\_PROVENANCE\_KEYRING

- `--provenance-strategy` (default: `"never"`)

  Strategy for provenance verifying\. Vars: \$NELM\_PROVENANCE\_STRATEGY, \$NELM\_CHART\_LINT\_PROVENANCE\_STRATEGY

- `-r`, `--release` (default: `""`)

  The release name\. Must be unique within the release namespace\. Defaults to the one recorded in the chart's \.werf\-data, else to a stub\. Vars: \$NELM\_RELEASE, \$NELM\_CHART\_LINT\_RELEASE

- `--remote` (default: `false`)

  Allow cluster access for additional checks\. Var: \$NELM\_CHART\_LINT\_REMOTE

- `--templates-allow-dns` (default: `false`)

  Allow performing DNS requests in templating\. Vars: \$NELM\_TEMPLATES\_ALLOW\_DNS, \$NELM\_CHART\_LINT\_TEMPLATES\_ALLOW\_DNS


**Values options:**

- `--no-default-values` (default: `false`)

  Ignore values\.yaml of the top\-level chart\. Vars: \$NELM\_NO\_DEFAULT\_VALUES, \$NELM\_CHART\_LINT\_NO\_DEFAULT\_VALUES

- `--set` (default: `[]`)

  Set new values, where the key is the value path and the value is the value\. Vars: \$NELM\_SET, \$NELM\_CHART\_LINT\_SET

- `--set-file` (default: `[]`)

  Set new values, where the key is the value path and the value is the path to the file with the value content\. Vars: \$NELM\_SET\_FILE, \$NELM\_CHART\_LINT\_SET\_FILE

- `--set-json` (default: `[]`)

  Set new values, where the key is the value path and the value is JSON\. Vars: \$NELM\_SET\_JSON, \$NELM\_CHART\_LINT\_SET\_JSON

- `--set-literal` (default: `[]`)

  Set new values, where the key is the value path and the value is the value\. The value will always become a literal string\. Vars: \$NELM\_SET\_LITERAL, \$NELM\_CHART\_LINT\_SET\_LITERAL

- `--set-root-json` (default: `[]`)

  Set new keys in the global context \(\$\), where the key is the value path and the value is JSON\. This is meant to be generated inside the program, so use \-\-set\-json instead, unless you know what you are doing\. Vars: \$NELM\_SET\_ROOT\_JSON, \$NELM\_CHART\_LINT\_SET\_ROOT\_JSON

- `--set-string` (default: `[]`)

  Set new values, where the key is the value path and the value is the value\. The value will always become a string\. Vars: \$NELM\_SET\_STRING, \$NELM\_CHART\_LINT\_SET\_STRING

- `--values` (default: `[]`)

  Additional values files\. Vars: \$NELM\_VALUES, \$NELM\_CHART\_LINT\_VALUES


**Secret options:**

- `--no-decrypt-secrets` (default: `false`)

  Do not decrypt secrets and secret values, pass them as is\. Vars: \$NELM\_NO\_DECRYPT\_SECRETS, \$NELM\_CHART\_LINT\_NO\_DECRYPT\_SECRETS

- `--no-default-secret-values` (default: `false`)

  Ignore secret\-values\.yaml of the top\-level chart and its subcharts\. Vars: \$NELM\_NO\_DEFAULT\_SECRET\_VALUES, \$NELM\_CHART\_LINT\_NO\_DEFAULT\_SECRET\_VALUES

- `--secret-key` (default: `""`)

  Secret key\. Vars: \$NELM\_SECRET\_KEY, \$NELM\_CHART\_LINT\_SECRET\_KEY

- `--secret-values` (default: `[]`)

  Secret values files paths\. Vars: \$NELM\_SECRET\_VALUES, \$NELM\_CHART\_LINT\_SECRET\_VALUES


**Resource validation options:**

- `--no-resource-validation` (default: `false`)

  Disable resource validation\. Vars: \$NELM\_NO\_RESOURCE\_VALIDATION, \$NELM\_CHART\_LINT\_NO\_RESOURCE\_VALIDATION

- `--no-values-schema-validation` (default: `false`)

  Disable values validation against JSON schema\. Vars: \$NELM\_NO\_VALUES\_SCHEMA\_VALIDATION, \$NELM\_CHART\_LINT\_NO\_VALUES\_SCHEMA\_VALIDATION

- `--resource-validation-cache-lifetime` (default: `48h0m0s`)

  How long local schema cache will be valid\. Vars: \$NELM\_RESOURCE\_VALIDATION\_CACHE\_LIFETIME, \$NELM\_CHART\_LINT\_RESOURCE\_VALIDATION\_CACHE\_LIFETIME

- `--resource-validation-extra-schema` (default: `[]`)

  Extra json schema sources to validate resources, preferred over the json schemas embedded into the binary\. Which source served a resource kind is cached for \-\-resource\-validation\-cache\-lifetime, so a schema that only appears in these sources later takes over once that entry expires, whereas changing this option resets the cache at once\. Must be a valid go template defining a http\(s\) URL, or an absolute path on local file system\. Example: https://raw\.githubusercontent\.com/yannh/kubernetes\-json\-schema/master/\{\{ \.NormalizedKubernetesVersion \}\}\-standalone\{\{ \.StrictSuffix \}\}/\{\{ \.ResourceKind \}\}\{\{ \.KindSuffix \}\}\.json\. Vars: \$NELM\_RESOURCE\_VALIDATION\_EXTRA\_SCHEMA\_\*, \$NELM\_CHART\_LINT\_RESOURCE\_VALIDATION\_EXTRA\_SCHEMA\_\*

- `--resource-validation-skip` (default: `[]`)

  Skip resource validation for resources with specified attributes\. Format: key1=value1,key2=value2\. Supported keys: group, version, kind, name, namespace\. Example: kind=Deployment,name=my\-app\. Vars: \$NELM\_RESOURCE\_VALIDATION\_SKIP, \$NELM\_CHART\_LINT\_RESOURCE\_VALIDATION\_SKIP


**Patch options:**

- `--annotations` (default: `{}`)

  Add annotations to all resources\. Vars: \$NELM\_ANNOTATIONS\_\*, \$NELM\_CHART\_LINT\_ANNOTATIONS\_\*

- `--app-version` (default: `""`)

  Set appVersion of Chart\.yaml\. Vars: \$NELM\_APP\_VERSION, \$NELM\_CHART\_LINT\_APP\_VERSION

- `--labels` (default: `{}`)

  Add labels to all resources\. Vars: \$NELM\_LABELS\_\*, \$NELM\_CHART\_LINT\_LABELS\_\*

- `--no-default-patches` (default: `false`)

  Ignore patches\.yaml of the top\-level chart and subcharts\. Vars: \$NELM\_NO\_DEFAULT\_PATCHES, \$NELM\_CHART\_LINT\_NO\_DEFAULT\_PATCHES

- `--patches` (default: `[]`)

  Additional patches files \(render patches for rendered resources, diff patches for drift detection\)\. Vars: \$NELM\_PATCHES, \$NELM\_CHART\_LINT\_PATCHES

- `--runtime-annotations` (default: `{}`)

  Add annotations which will not trigger resource updates to all resources\. Vars: \$NELM\_RUNTIME\_ANNOTATIONS\_\*, \$NELM\_CHART\_LINT\_RUNTIME\_ANNOTATIONS\_\*

- `--runtime-labels` (default: `{}`)

  Add labels which will not trigger resource updates to all resources\. Vars: \$NELM\_RUNTIME\_LABELS\_\*, \$NELM\_CHART\_LINT\_RUNTIME\_LABELS\_\*


**TypeScript options:**

- `--ignore-bundle-js` (default: `false`)

  Do not use the existing bundle\.js file\. Requires TypeScript source files to rebuild\. Vars: \$NELM\_IGNORE\_BUNDLE\_JS, \$NELM\_CHART\_LINT\_IGNORE\_BUNDLE\_JS

- `--node-binary-path` (default: `""`)

  Path to the Node\.js binary to use instead of the one in PATH\. Vars: \$NELM\_NODE\_BINARY\_PATH, \$NELM\_CHART\_LINT\_NODE\_BINARY\_PATH


**Progress options:**

- `--no-final-tracking` (default: `false`)

  By default disable tracking operations that have no create/update/delete resource operations after them, which are most tracking operations, to speed up the release\. Vars: \$NELM\_NO\_FINAL\_TRACKING, \$NELM\_CHART\_LINT\_NO\_FINAL\_TRACKING


**Chart repository options:**

- `--chart-repo-basic-password` (default: `""`)

  Basic auth password to authenticate in chart repository\. Vars: \$NELM\_CHART\_REPO\_BASIC\_PASSWORD, \$NELM\_CHART\_LINT\_CHART\_REPO\_BASIC\_PASSWORD

- `--chart-repo-basic-username` (default: `""`)

  Basic auth username to authenticate in chart repository\. Vars: \$NELM\_CHART\_REPO\_BASIC\_USERNAME, \$NELM\_CHART\_LINT\_CHART\_REPO\_BASIC\_USERNAME

- `--chart-repo-ca` (default: `""`)

  Path to TLS CA file for connecting to chart repository\. Vars: \$NELM\_CHART\_REPO\_CA, \$NELM\_CHART\_LINT\_CHART\_REPO\_CA

- `--chart-repo-cert` (default: `""`)

  Path to TLS client cert file for connecting to chart repository\. Vars: \$NELM\_CHART\_REPO\_CERT, \$NELM\_CHART\_LINT\_CHART\_REPO\_CERT

- `--chart-repo-key` (default: `""`)

  Path to TLS client key file for connecting to chart repository\. Vars: \$NELM\_CHART\_REPO\_KEY, \$NELM\_CHART\_LINT\_CHART\_REPO\_KEY

- `--chart-repo-pass-creds` (default: `false`)

  Allow sending chart repository credentials to domains different from the chart repository domain when downloading charts\. Vars: \$NELM\_CHART\_REPO\_PASS\_CREDS, \$NELM\_CHART\_LINT\_CHART\_REPO\_PASS\_CREDS

- `--chart-repo-request-timeout` (default: `0s`)

  Set timeout for all requests to chart repository\. A request includes its whole body, so the timeout also bounds a whole blob download or upload\. Vars: \$NELM\_CHART\_REPO\_REQUEST\_TIMEOUT, \$NELM\_CHART\_LINT\_CHART\_REPO\_REQUEST\_TIMEOUT

- `--chart-repo-url` (default: `""`)

  Set URL of chart repo to be used to look for chart\. Vars: \$NELM\_CHART\_REPO\_URL, \$NELM\_CHART\_LINT\_CHART\_REPO\_URL

- `--docker-config` (default: `"~/.docker"`)

  Docker config directory path\. Vars: \$DOCKER\_CONFIG, \$NELM\_DOCKER\_CONFIG, \$NELM\_CHART\_LINT\_DOCKER\_CONFIG

- `--insecure-chart-repos` (default: `false`)

  Allow insecure HTTP connections to chart repository\. Vars: \$NELM\_INSECURE\_CHART\_REPOS, \$NELM\_CHART\_LINT\_INSECURE\_CHART\_REPOS

- `--no-update-chart-repos` (default: `false`)

  Don't update chart repositories index\. Vars: \$NELM\_NO\_UPDATE\_CHART\_REPOS, \$NELM\_CHART\_LINT\_NO\_UPDATE\_CHART\_REPOS

- `--no-verify-chart-repos-tls` (default: `false`)

  Don't verify TLS certificates of chart repository\. Vars: \$NELM\_NO\_VERIFY\_CHART\_REPOS\_TLS, \$NELM\_CHART\_LINT\_NO\_VERIFY\_CHART\_REPOS\_TLS

- `--oci-chart-repos-creds` (default: `""`)

  Credentials to access OCI chart repositories\. Vars: \$NELM\_OCI\_CHART\_REPOS\_CREDS, \$NELM\_CHART\_LINT\_OCI\_CHART\_REPOS\_CREDS


**Kubernetes connection options:**

- `--kube-api-server` (default: `""`)

  Kubernetes API server address\. Vars: \$NELM\_KUBE\_API\_SERVER, \$NELM\_CHART\_LINT\_KUBE\_API\_SERVER

- `--kube-api-server-tls-name` (default: `""`)

  Server name for Kubernetes API TLS validation, if different from the hostname of Kubernetes API server\. Vars: \$NELM\_KUBE\_API\_SERVER\_TLS\_NAME, \$NELM\_CHART\_LINT\_KUBE\_API\_SERVER\_TLS\_NAME

- `--kube-auth-password` (default: `""`)

  Basic auth password for Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_PASSWORD, \$NELM\_CHART\_LINT\_KUBE\_AUTH\_PASSWORD

- `--kube-auth-provider` (default: `""`)

  Auth provider name for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_AUTH\_PROVIDER, \$NELM\_CHART\_LINT\_KUBE\_AUTH\_PROVIDER

- `--kube-auth-provider-config` (default: `{}`)

  Auth provider config for authentication in Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_PROVIDER\_CONFIG, \$NELM\_CHART\_LINT\_KUBE\_AUTH\_PROVIDER\_CONFIG

- `--kube-auth-username` (default: `""`)

  Basic auth username for Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_USERNAME, \$NELM\_CHART\_LINT\_KUBE\_AUTH\_USERNAME

- `--kube-ca` (default: `""`)

  Path to Kubernetes API server TLS CA file\. Vars: \$NELM\_KUBE\_CA, \$NELM\_CHART\_LINT\_KUBE\_CA

- `--kube-ca-data` (default: `""`)

  Pass Kubernetes API server TLS CA data\. Vars: \$NELM\_KUBE\_CA\_DATA, \$NELM\_CHART\_LINT\_KUBE\_CA\_DATA

- `--kube-cert` (default: `""`)

  Path to PEM\-encoded TLS client cert for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_CERT, \$NELM\_CHART\_LINT\_KUBE\_CERT

- `--kube-cert-data` (default: `""`)

  Pass PEM\-encoded TLS client cert for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_CERT\_DATA, \$NELM\_CHART\_LINT\_KUBE\_CERT\_DATA

- `--kube-config` (default: `[]`)

  Kubeconfig path\(s\)\. If multiple specified, their contents are merged\. Vars: \$KUBECONFIG, \$NELM\_KUBE\_CONFIG\_\*, \$NELM\_CHART\_LINT\_KUBE\_CONFIG\_\*

- `--kube-config-base64` (default: `""`)

  Pass Kubeconfig file content encoded as base64\. Vars: \$NELM\_KUBE\_CONFIG\_BASE\_64, \$NELM\_CHART\_LINT\_KUBE\_CONFIG\_BASE\_64

- `--kube-context` (default: `""`)

  Use specified Kubeconfig context\. Vars: \$NELM\_KUBE\_CONTEXT, \$NELM\_CHART\_LINT\_KUBE\_CONTEXT

- `--kube-context-cluster` (default: `""`)

  Use cluster from Kubeconfig for current context\. Vars: \$NELM\_KUBE\_CONTEXT\_CLUSTER, \$NELM\_CHART\_LINT\_KUBE\_CONTEXT\_CLUSTER

- `--kube-context-user` (default: `""`)

  Use user from Kubeconfig for current context\. Vars: \$NELM\_KUBE\_CONTEXT\_USER, \$NELM\_CHART\_LINT\_KUBE\_CONTEXT\_USER

- `--kube-impersonate-group` (default: `[]`)

  Sets Impersonate\-Group headers when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_GROUP, \$NELM\_CHART\_LINT\_KUBE\_IMPERSONATE\_GROUP

- `--kube-impersonate-uid` (default: `""`)

  Sets Impersonate\-Uid header when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_UID, \$NELM\_CHART\_LINT\_KUBE\_IMPERSONATE\_UID

- `--kube-impersonate-user` (default: `""`)

  Sets Impersonate\-User header when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_USER, \$NELM\_CHART\_LINT\_KUBE\_IMPERSONATE\_USER

- `--kube-key` (default: `""`)

  Path to PEM\-encoded TLS client key for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_KEY, \$NELM\_CHART\_LINT\_KUBE\_KEY

- `--kube-key-data` (default: `""`)

  Pass PEM\-encoded TLS client key for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_KEY\_DATA, \$NELM\_CHART\_LINT\_KUBE\_KEY\_DATA

- `--kube-proxy-url` (default: `""`)

  Proxy URL to use for proxying all requests to Kubernetes API\. Vars: \$NELM\_KUBE\_PROXY\_URL, \$NELM\_CHART\_LINT\_KUBE\_PROXY\_URL

- `--kube-request-timeout` (default: `0s`)

  Timeout for all requests to Kubernetes API\. Vars: \$NELM\_KUBE\_REQUEST\_TIMEOUT, \$NELM\_CHART\_LINT\_KUBE\_REQUEST\_TIMEOUT

- `--kube-token` (default: `""`)

  Bearer token for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_TOKEN, \$NELM\_CHART\_LINT\_KUBE\_TOKEN

- `--kube-token-path` (default: `""`)

  Path to file with bearer token for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_TOKEN\_PATH, \$NELM\_CHART\_LINT\_KUBE\_TOKEN\_PATH

- `--no-verify-kube-tls` (default: `false`)

  Don't verify TLS certificates of Kubernetes API\. Vars: \$NELM\_NO\_VERIFY\_KUBE\_TLS, \$NELM\_CHART\_LINT\_NO\_VERIFY\_KUBE\_TLS


**Performance options:**

- `--kube-burst-limit` (default: `100`)

  Burst limit for requests to Kubernetes\. Vars: \$NELM\_KUBE\_BURST\_LIMIT, \$NELM\_CHART\_LINT\_KUBE\_BURST\_LIMIT

- `--kube-qps-limit` (default: `30`)

  Queries Per Second limit for requests to Kubernetes\. Vars: \$NELM\_KUBE\_QPS\_LIMIT, \$NELM\_CHART\_LINT\_KUBE\_QPS\_LIMIT

- `--network-parallelism` (default: `30`)

  Limit of network\-related tasks to run in parallel\. Vars: \$NELM\_NETWORK\_PARALLELISM, \$NELM\_CHART\_LINT\_NETWORK\_PARALLELISM


**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Allowed: auto, off, on\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_CHART\_LINT\_COLOR\_MODE

- `--log-level` (default: `"info"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_CHART\_LINT\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_CHART\_LINT\_LOG\_WIDTH

- `--release-storage` (default: `""`)

  How releases should be stored\. Var: \$NELM\_RELEASE\_STORAGE

- `--release-storage-sql-connection` (default: `""`)

  SQL connection string for MySQL release storage driver\. Var: \$NELM\_RELEASE\_STORAGE\_SQL\_CONNECTION

- `--temp-dir` (default: `""`)

  The directory for temporary files\. By default, create a new directory in the default system directory for temporary files\. Var: \$NELM\_TEMP\_DIR


### chart render

Render a chart\.

**Usage:**

```shell
nelm chart render [options...] [chart-dir|chart-repo-name/chart-name|chart-archive|chart-archive-url]
```

**Options:**

- `--chart-version` (default: `""`)

  Choose a remote chart version, otherwise the latest version is used\. Vars: \$NELM\_CHART\_VERSION, \$NELM\_CHART\_RENDER\_CHART\_VERSION

- `--extra-apiversions` (default: `[]`)

  Extra Kubernetes API versions passed to \$\.Capabilities\.APIVersions\. Vars: \$NELM\_EXTRA\_APIVERSIONS\_\*, \$NELM\_CHART\_RENDER\_EXTRA\_APIVERSIONS\_\*

- `--kube-version` (default: `"1.36.0"`)

  Kubernetes version stub for non\-remote mode\. Var: \$NELM\_CHART\_RENDER\_KUBE\_VERSION

- `--lookup-resources` (default: `[]`)

  Manifest files used as a cluster stub for the lookup template function in non\-remote mode\. Multi\-document and kind:List supported\. Namespaced resources must set metadata\.namespace, otherwise namespace\-scoped lookups ignore the requested namespace\. Vars: \$NELM\_LOOKUP\_RESOURCES\_\*, \$NELM\_CHART\_RENDER\_LOOKUP\_RESOURCES\_\*

- `-n`, `--namespace` (default: `""`)

  The release namespace\. Resources with no namespace will be deployed here\. Defaults to the one recorded in the chart's \.werf\-data, else to a stub\. Vars: \$NELM\_NAMESPACE, \$NELM\_CHART\_RENDER\_NAMESPACE

- `--provenance-keyring` (default: `""`)

  Path to keyring containing public keys to verify chart provenance\. Vars: \$NELM\_PROVENANCE\_KEYRING, \$NELM\_CHART\_RENDER\_PROVENANCE\_KEYRING

- `--provenance-strategy` (default: `"never"`)

  Strategy for provenance verifying\. Vars: \$NELM\_PROVENANCE\_STRATEGY, \$NELM\_CHART\_RENDER\_PROVENANCE\_STRATEGY

- `-r`, `--release` (default: `""`)

  The release name\. Must be unique within the release namespace\. Defaults to the one recorded in the chart's \.werf\-data, else to a stub\. Vars: \$NELM\_RELEASE, \$NELM\_CHART\_RENDER\_RELEASE

- `--remote` (default: `false`)

  Allow cluster access to retrieve Kubernetes version, capabilities and other dynamic data\. Var: \$NELM\_CHART\_RENDER\_REMOTE

- `--save-output-to` (default: `""`)

  Save output with rendered manifests to a file\. Var: \$NELM\_CHART\_RENDER\_SAVE\_OUTPUT\_TO

- `--show-crds` (default: `false`)

  Show CRDs from "crds/" directories in the output\. Var: \$NELM\_CHART\_RENDER\_SHOW\_CRDS

- `--show-only` (default: `[]`)

  Show manifests only from specified template files\. The render result has corresponding template paths specified before each resource manifest\. Var: \$NELM\_CHART\_RENDER\_SHOW\_ONLY\_\*

- `--templates-allow-dns` (default: `false`)

  Allow performing DNS requests in templating\. Vars: \$NELM\_TEMPLATES\_ALLOW\_DNS, \$NELM\_CHART\_RENDER\_TEMPLATES\_ALLOW\_DNS


**Values options:**

- `--no-default-values` (default: `false`)

  Ignore values\.yaml of the top\-level chart\. Vars: \$NELM\_NO\_DEFAULT\_VALUES, \$NELM\_CHART\_RENDER\_NO\_DEFAULT\_VALUES

- `--set` (default: `[]`)

  Set new values, where the key is the value path and the value is the value\. Vars: \$NELM\_SET, \$NELM\_CHART\_RENDER\_SET

- `--set-file` (default: `[]`)

  Set new values, where the key is the value path and the value is the path to the file with the value content\. Vars: \$NELM\_SET\_FILE, \$NELM\_CHART\_RENDER\_SET\_FILE

- `--set-json` (default: `[]`)

  Set new values, where the key is the value path and the value is JSON\. Vars: \$NELM\_SET\_JSON, \$NELM\_CHART\_RENDER\_SET\_JSON

- `--set-literal` (default: `[]`)

  Set new values, where the key is the value path and the value is the value\. The value will always become a literal string\. Vars: \$NELM\_SET\_LITERAL, \$NELM\_CHART\_RENDER\_SET\_LITERAL

- `--set-root-json` (default: `[]`)

  Set new keys in the global context \(\$\), where the key is the value path and the value is JSON\. This is meant to be generated inside the program, so use \-\-set\-json instead, unless you know what you are doing\. Vars: \$NELM\_SET\_ROOT\_JSON, \$NELM\_CHART\_RENDER\_SET\_ROOT\_JSON

- `--set-string` (default: `[]`)

  Set new values, where the key is the value path and the value is the value\. The value will always become a string\. Vars: \$NELM\_SET\_STRING, \$NELM\_CHART\_RENDER\_SET\_STRING

- `--values` (default: `[]`)

  Additional values files\. Vars: \$NELM\_VALUES, \$NELM\_CHART\_RENDER\_VALUES


**Secret options:**

- `--no-decrypt-secrets` (default: `false`)

  Do not decrypt secrets and secret values, pass them as is\. Vars: \$NELM\_NO\_DECRYPT\_SECRETS, \$NELM\_CHART\_RENDER\_NO\_DECRYPT\_SECRETS

- `--no-default-secret-values` (default: `false`)

  Ignore secret\-values\.yaml of the top\-level chart and its subcharts\. Vars: \$NELM\_NO\_DEFAULT\_SECRET\_VALUES, \$NELM\_CHART\_RENDER\_NO\_DEFAULT\_SECRET\_VALUES

- `--secret-key` (default: `""`)

  Secret key\. Vars: \$NELM\_SECRET\_KEY, \$NELM\_CHART\_RENDER\_SECRET\_KEY

- `--secret-values` (default: `[]`)

  Secret values files paths\. Vars: \$NELM\_SECRET\_VALUES, \$NELM\_CHART\_RENDER\_SECRET\_VALUES


**Resource validation options:**

- `--no-values-schema-validation` (default: `false`)

  Disable values validation against JSON schema\. Vars: \$NELM\_NO\_VALUES\_SCHEMA\_VALIDATION, \$NELM\_CHART\_RENDER\_NO\_VALUES\_SCHEMA\_VALIDATION


**Patch options:**

- `--annotations` (default: `{}`)

  Add annotations to all resources\. Vars: \$NELM\_ANNOTATIONS\_\*, \$NELM\_CHART\_RENDER\_ANNOTATIONS\_\*

- `--app-version` (default: `""`)

  Set appVersion of Chart\.yaml\. Vars: \$NELM\_APP\_VERSION, \$NELM\_CHART\_RENDER\_APP\_VERSION

- `--labels` (default: `{}`)

  Add labels to all resources\. Vars: \$NELM\_LABELS\_\*, \$NELM\_CHART\_RENDER\_LABELS\_\*

- `--no-default-patches` (default: `false`)

  Ignore patches\.yaml of the top\-level chart and subcharts\. Vars: \$NELM\_NO\_DEFAULT\_PATCHES, \$NELM\_CHART\_RENDER\_NO\_DEFAULT\_PATCHES

- `--patches` (default: `[]`)

  Additional patches files \(render patches for rendered resources, diff patches for drift detection\)\. Vars: \$NELM\_PATCHES, \$NELM\_CHART\_RENDER\_PATCHES

- `--runtime-annotations` (default: `{}`)

  Add annotations which will not trigger resource updates to all resources\. Vars: \$NELM\_RUNTIME\_ANNOTATIONS\_\*, \$NELM\_CHART\_RENDER\_RUNTIME\_ANNOTATIONS\_\*


**TypeScript options:**

- `--ignore-bundle-js` (default: `false`)

  Do not use the existing bundle\.js file\. Requires TypeScript source files to rebuild\. Vars: \$NELM\_IGNORE\_BUNDLE\_JS, \$NELM\_CHART\_RENDER\_IGNORE\_BUNDLE\_JS

- `--node-binary-path` (default: `""`)

  Path to the Node\.js binary to use instead of the one in PATH\. Vars: \$NELM\_NODE\_BINARY\_PATH, \$NELM\_CHART\_RENDER\_NODE\_BINARY\_PATH


**Chart repository options:**

- `--chart-repo-basic-password` (default: `""`)

  Basic auth password to authenticate in chart repository\. Vars: \$NELM\_CHART\_REPO\_BASIC\_PASSWORD, \$NELM\_CHART\_RENDER\_CHART\_REPO\_BASIC\_PASSWORD

- `--chart-repo-basic-username` (default: `""`)

  Basic auth username to authenticate in chart repository\. Vars: \$NELM\_CHART\_REPO\_BASIC\_USERNAME, \$NELM\_CHART\_RENDER\_CHART\_REPO\_BASIC\_USERNAME

- `--chart-repo-ca` (default: `""`)

  Path to TLS CA file for connecting to chart repository\. Vars: \$NELM\_CHART\_REPO\_CA, \$NELM\_CHART\_RENDER\_CHART\_REPO\_CA

- `--chart-repo-cert` (default: `""`)

  Path to TLS client cert file for connecting to chart repository\. Vars: \$NELM\_CHART\_REPO\_CERT, \$NELM\_CHART\_RENDER\_CHART\_REPO\_CERT

- `--chart-repo-key` (default: `""`)

  Path to TLS client key file for connecting to chart repository\. Vars: \$NELM\_CHART\_REPO\_KEY, \$NELM\_CHART\_RENDER\_CHART\_REPO\_KEY

- `--chart-repo-pass-creds` (default: `false`)

  Allow sending chart repository credentials to domains different from the chart repository domain when downloading charts\. Vars: \$NELM\_CHART\_REPO\_PASS\_CREDS, \$NELM\_CHART\_RENDER\_CHART\_REPO\_PASS\_CREDS

- `--chart-repo-request-timeout` (default: `0s`)

  Set timeout for all requests to chart repository\. A request includes its whole body, so the timeout also bounds a whole blob download or upload\. Vars: \$NELM\_CHART\_REPO\_REQUEST\_TIMEOUT, \$NELM\_CHART\_RENDER\_CHART\_REPO\_REQUEST\_TIMEOUT

- `--chart-repo-url` (default: `""`)

  Set URL of chart repo to be used to look for chart\. Vars: \$NELM\_CHART\_REPO\_URL, \$NELM\_CHART\_RENDER\_CHART\_REPO\_URL

- `--docker-config` (default: `"~/.docker"`)

  Docker config directory path\. Vars: \$DOCKER\_CONFIG, \$NELM\_DOCKER\_CONFIG, \$NELM\_CHART\_RENDER\_DOCKER\_CONFIG

- `--insecure-chart-repos` (default: `false`)

  Allow insecure HTTP connections to chart repository\. Vars: \$NELM\_INSECURE\_CHART\_REPOS, \$NELM\_CHART\_RENDER\_INSECURE\_CHART\_REPOS

- `--no-update-chart-repos` (default: `false`)

  Don't update chart repositories index\. Vars: \$NELM\_NO\_UPDATE\_CHART\_REPOS, \$NELM\_CHART\_RENDER\_NO\_UPDATE\_CHART\_REPOS

- `--no-verify-chart-repos-tls` (default: `false`)

  Don't verify TLS certificates of chart repository\. Vars: \$NELM\_NO\_VERIFY\_CHART\_REPOS\_TLS, \$NELM\_CHART\_RENDER\_NO\_VERIFY\_CHART\_REPOS\_TLS

- `--oci-chart-repos-creds` (default: `""`)

  Credentials to access OCI chart repositories\. Vars: \$NELM\_OCI\_CHART\_REPOS\_CREDS, \$NELM\_CHART\_RENDER\_OCI\_CHART\_REPOS\_CREDS


**Kubernetes connection options:**

- `--kube-api-server` (default: `""`)

  Kubernetes API server address\. Vars: \$NELM\_KUBE\_API\_SERVER, \$NELM\_CHART\_RENDER\_KUBE\_API\_SERVER

- `--kube-api-server-tls-name` (default: `""`)

  Server name for Kubernetes API TLS validation, if different from the hostname of Kubernetes API server\. Vars: \$NELM\_KUBE\_API\_SERVER\_TLS\_NAME, \$NELM\_CHART\_RENDER\_KUBE\_API\_SERVER\_TLS\_NAME

- `--kube-auth-password` (default: `""`)

  Basic auth password for Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_PASSWORD, \$NELM\_CHART\_RENDER\_KUBE\_AUTH\_PASSWORD

- `--kube-auth-provider` (default: `""`)

  Auth provider name for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_AUTH\_PROVIDER, \$NELM\_CHART\_RENDER\_KUBE\_AUTH\_PROVIDER

- `--kube-auth-provider-config` (default: `{}`)

  Auth provider config for authentication in Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_PROVIDER\_CONFIG, \$NELM\_CHART\_RENDER\_KUBE\_AUTH\_PROVIDER\_CONFIG

- `--kube-auth-username` (default: `""`)

  Basic auth username for Kubernetes API\. Vars: \$NELM\_KUBE\_AUTH\_USERNAME, \$NELM\_CHART\_RENDER\_KUBE\_AUTH\_USERNAME

- `--kube-ca` (default: `""`)

  Path to Kubernetes API server TLS CA file\. Vars: \$NELM\_KUBE\_CA, \$NELM\_CHART\_RENDER\_KUBE\_CA

- `--kube-ca-data` (default: `""`)

  Pass Kubernetes API server TLS CA data\. Vars: \$NELM\_KUBE\_CA\_DATA, \$NELM\_CHART\_RENDER\_KUBE\_CA\_DATA

- `--kube-cert` (default: `""`)

  Path to PEM\-encoded TLS client cert for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_CERT, \$NELM\_CHART\_RENDER\_KUBE\_CERT

- `--kube-cert-data` (default: `""`)

  Pass PEM\-encoded TLS client cert for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_CERT\_DATA, \$NELM\_CHART\_RENDER\_KUBE\_CERT\_DATA

- `--kube-config` (default: `[]`)

  Kubeconfig path\(s\)\. If multiple specified, their contents are merged\. Vars: \$KUBECONFIG, \$NELM\_KUBE\_CONFIG\_\*, \$NELM\_CHART\_RENDER\_KUBE\_CONFIG\_\*

- `--kube-config-base64` (default: `""`)

  Pass Kubeconfig file content encoded as base64\. Vars: \$NELM\_KUBE\_CONFIG\_BASE\_64, \$NELM\_CHART\_RENDER\_KUBE\_CONFIG\_BASE\_64

- `--kube-context` (default: `""`)

  Use specified Kubeconfig context\. Vars: \$NELM\_KUBE\_CONTEXT, \$NELM\_CHART\_RENDER\_KUBE\_CONTEXT

- `--kube-context-cluster` (default: `""`)

  Use cluster from Kubeconfig for current context\. Vars: \$NELM\_KUBE\_CONTEXT\_CLUSTER, \$NELM\_CHART\_RENDER\_KUBE\_CONTEXT\_CLUSTER

- `--kube-context-user` (default: `""`)

  Use user from Kubeconfig for current context\. Vars: \$NELM\_KUBE\_CONTEXT\_USER, \$NELM\_CHART\_RENDER\_KUBE\_CONTEXT\_USER

- `--kube-impersonate-group` (default: `[]`)

  Sets Impersonate\-Group headers when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_GROUP, \$NELM\_CHART\_RENDER\_KUBE\_IMPERSONATE\_GROUP

- `--kube-impersonate-uid` (default: `""`)

  Sets Impersonate\-Uid header when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_UID, \$NELM\_CHART\_RENDER\_KUBE\_IMPERSONATE\_UID

- `--kube-impersonate-user` (default: `""`)

  Sets Impersonate\-User header when authenticating in Kubernetes\. Vars: \$NELM\_KUBE\_IMPERSONATE\_USER, \$NELM\_CHART\_RENDER\_KUBE\_IMPERSONATE\_USER

- `--kube-key` (default: `""`)

  Path to PEM\-encoded TLS client key for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_KEY, \$NELM\_CHART\_RENDER\_KUBE\_KEY

- `--kube-key-data` (default: `""`)

  Pass PEM\-encoded TLS client key for connecting to Kubernetes API\. Vars: \$NELM\_KUBE\_KEY\_DATA, \$NELM\_CHART\_RENDER\_KUBE\_KEY\_DATA

- `--kube-proxy-url` (default: `""`)

  Proxy URL to use for proxying all requests to Kubernetes API\. Vars: \$NELM\_KUBE\_PROXY\_URL, \$NELM\_CHART\_RENDER\_KUBE\_PROXY\_URL

- `--kube-request-timeout` (default: `0s`)

  Timeout for all requests to Kubernetes API\. Vars: \$NELM\_KUBE\_REQUEST\_TIMEOUT, \$NELM\_CHART\_RENDER\_KUBE\_REQUEST\_TIMEOUT

- `--kube-token` (default: `""`)

  Bearer token for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_TOKEN, \$NELM\_CHART\_RENDER\_KUBE\_TOKEN

- `--kube-token-path` (default: `""`)

  Path to file with bearer token for authentication in Kubernetes\. Vars: \$NELM\_KUBE\_TOKEN\_PATH, \$NELM\_CHART\_RENDER\_KUBE\_TOKEN\_PATH

- `--no-verify-kube-tls` (default: `false`)

  Don't verify TLS certificates of Kubernetes API\. Vars: \$NELM\_NO\_VERIFY\_KUBE\_TLS, \$NELM\_CHART\_RENDER\_NO\_VERIFY\_KUBE\_TLS


**Performance options:**

- `--kube-burst-limit` (default: `100`)

  Burst limit for requests to Kubernetes\. Vars: \$NELM\_KUBE\_BURST\_LIMIT, \$NELM\_CHART\_RENDER\_KUBE\_BURST\_LIMIT

- `--kube-qps-limit` (default: `30`)

  Queries Per Second limit for requests to Kubernetes\. Vars: \$NELM\_KUBE\_QPS\_LIMIT, \$NELM\_CHART\_RENDER\_KUBE\_QPS\_LIMIT

- `--network-parallelism` (default: `30`)

  Limit of network\-related tasks to run in parallel\. Vars: \$NELM\_NETWORK\_PARALLELISM, \$NELM\_CHART\_RENDER\_NETWORK\_PARALLELISM


**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Allowed: auto, off, on\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_CHART\_RENDER\_COLOR\_MODE

- `--log-level` (default: `"error"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_CHART\_RENDER\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_CHART\_RENDER\_LOG\_WIDTH

- `--release-storage` (default: `""`)

  How releases should be stored\. Var: \$NELM\_RELEASE\_STORAGE

- `--release-storage-sql-connection` (default: `""`)

  SQL connection string for MySQL release storage driver\. Var: \$NELM\_RELEASE\_STORAGE\_SQL\_CONNECTION

- `--temp-dir` (default: `""`)

  The directory for temporary files\. By default, create a new directory in the default system directory for temporary files\. Var: \$NELM\_TEMP\_DIR


### chart download


Retrieve a package from a package repository, and download it locally\.

This is useful for fetching packages to inspect, modify, or repackage\. It can
also be used to perform cryptographic verification of a chart without installing
the chart\.

There are options for unpacking the chart after download\. This will create a
directory for the chart and uncompress into that directory\.

If the \-\-verify flag is specified, the requested chart MUST have a provenance
file, and MUST pass the verification process\. Failure in any part of this will
result in an error, and the chart will not be saved locally\.


**Usage:**

```shell
nelm chart download [chart URL | repo/chartname] [...] [flags]
```

**Other options:**

- `--burst-limit` (default: `100`)

  client\-side default throttling limit

- `--ca-file` (default: `""`)

  verify certificates of HTTPS\-enabled servers using this CA bundle

- `--cert-file` (default: `""`)

  identify HTTPS client using this SSL certificate file

- `--color` (default: `"auto"`)

  use colored output \(never, auto, always\)

- `--colour` (default: `"auto"`)

  use colored output \(never, auto, always\)

- `--content-cache` (default: `"~/.cache/helm/content"`)

  path to the directory containing cached content \(e\.g\. charts\)

- `--debug` (default: `false`)

  enable verbose output

- `-d`, `--destination` (default: `"."`)

  location to write the chart\. If this and untardir are specified, untardir is appended to this

- `--devel` (default: `false`)

  use development versions, too\. Equivalent to version '\>0\.0\.0\-0'\. If \-\-version is set, this is ignored\.

- `--insecure-skip-tls-verify` (default: `false`)

  skip tls certificate checks for the chart download

- `--key-file` (default: `""`)

  identify HTTPS client using this SSL key file

- `--keyring` (default: `"~/.gnupg/pubring.gpg"`)

  location of public keys used for verification

- `--kube-apiserver` (default: `""`)

  the address and the port for the Kubernetes API server

- `--kube-as-group` (default: `[]`)

  group to impersonate for the operation, this flag can be repeated to specify multiple groups\.

- `--kube-as-user` (default: `""`)

  username to impersonate for the operation

- `--kube-ca-file` (default: `""`)

  the certificate authority file for the Kubernetes API server connection

- `--kube-context` (default: `""`)

  name of the kubeconfig context to use

- `--kube-insecure-skip-tls-verify` (default: `false`)

  if true, the Kubernetes API server's certificate will not be checked for validity\. This will make your HTTPS connections insecure

- `--kube-tls-server-name` (default: `""`)

  server name to use for Kubernetes API server certificate validation\. If it is not provided, the hostname used to contact the server is used

- `--kube-token` (default: `""`)

  bearer token used for authentication

- `--kubeconfig` (default: `""`)

  path to the kubeconfig file

- `-n`, `--namespace` (default: `""`)

  namespace scope for this request

- `--pass-credentials` (default: `false`)

  pass credentials to all domains

- `--password` (default: `""`)

  chart repository password where to locate the requested chart

- `--plain-http` (default: `false`)

  use insecure HTTP connections for the chart download

- `--prov` (default: `false`)

  fetch the provenance file, but don't perform verification

- `--qps` (default: `0`)

  queries per second used when communicating with the Kubernetes API, not including bursting

- `--registry-config` (default: `"~/.config/helm/registry/config.json"`)

  path to the registry config file

- `--repo` (default: `""`)

  chart repository url where to locate the requested chart

- `--repository-cache` (default: `"~/.cache/helm/repository"`)

  path to the directory containing cached repository indexes

- `--repository-config` (default: `"~/.config/helm/repositories.yaml"`)

  path to the file containing repository names and URLs

- `--untar` (default: `false`)

  if set to true, will untar the chart after downloading it

- `--untardir` (default: `"."`)

  if untar is specified, this flag specifies the name of the directory into which the chart is expanded

- `--username` (default: `""`)

  chart repository username where to locate the requested chart

- `--verify` (default: `false`)

  verify the package before using it

- `--version` (default: `""`)

  specify a version constraint for the chart version to use\. This constraint can be a specific tag \(e\.g\. 1\.1\.1\) or it may reference a valid range \(e\.g\. ^2\.0\.0\)\. If this is not specified, the latest version is used


### chart upload

Upload a chart archive to the OCI repository REMOTE/\<chart name\>, where REMOTE is oci://HOST\[/PATH\], under the chart version and the \-\-tag tags, with a "\+" in a tag pushed as "\_"\. The provenance file \<chart\-archive\>\.prov is uploaded with the chart if it exists\. A tag equal to the tag of an image from the helm\.sh/images annotation of the chart in the same repository is refused before anything is uploaded\. Loopback registries, like localhost:5000, are reached over plain HTTP unless TLS options are given\.

**Usage:**

```shell
nelm chart upload [options...] chart-archive remote
```

**Options:**

- `--tag` (default: `[]`)

  Additional tag pointing to the uploaded chart, besides its version tag\. Vars: \$NELM\_TAG, \$NELM\_CHART\_UPLOAD\_TAG


**Chart repository options:**

- `--chart-repo-basic-password` (default: `""`)

  Basic auth password to authenticate in chart repository\. Vars: \$NELM\_CHART\_REPO\_BASIC\_PASSWORD, \$NELM\_CHART\_UPLOAD\_CHART\_REPO\_BASIC\_PASSWORD

- `--chart-repo-basic-username` (default: `""`)

  Basic auth username to authenticate in chart repository\. Vars: \$NELM\_CHART\_REPO\_BASIC\_USERNAME, \$NELM\_CHART\_UPLOAD\_CHART\_REPO\_BASIC\_USERNAME

- `--chart-repo-ca` (default: `""`)

  Path to TLS CA file for connecting to chart repository\. Vars: \$NELM\_CHART\_REPO\_CA, \$NELM\_CHART\_UPLOAD\_CHART\_REPO\_CA

- `--chart-repo-cert` (default: `""`)

  Path to TLS client cert file for connecting to chart repository\. Vars: \$NELM\_CHART\_REPO\_CERT, \$NELM\_CHART\_UPLOAD\_CHART\_REPO\_CERT

- `--chart-repo-key` (default: `""`)

  Path to TLS client key file for connecting to chart repository\. Vars: \$NELM\_CHART\_REPO\_KEY, \$NELM\_CHART\_UPLOAD\_CHART\_REPO\_KEY

- `--chart-repo-request-timeout` (default: `0s`)

  Set timeout for all requests to chart repository\. A request includes its whole body, so the timeout also bounds a whole blob download or upload\. Vars: \$NELM\_CHART\_REPO\_REQUEST\_TIMEOUT, \$NELM\_CHART\_UPLOAD\_CHART\_REPO\_REQUEST\_TIMEOUT

- `--insecure-chart-repos` (default: `false`)

  Allow insecure HTTP connections to chart repository\. Vars: \$NELM\_INSECURE\_CHART\_REPOS, \$NELM\_CHART\_UPLOAD\_INSECURE\_CHART\_REPOS

- `--no-verify-chart-repos-tls` (default: `false`)

  Don't verify TLS certificates of chart repository\. Vars: \$NELM\_NO\_VERIFY\_CHART\_REPOS\_TLS, \$NELM\_CHART\_UPLOAD\_NO\_VERIFY\_CHART\_REPOS\_TLS

- `--oci-chart-repos-creds` (default: `""`)

  Credentials to access OCI chart repositories\. Vars: \$NELM\_OCI\_CHART\_REPOS\_CREDS, \$NELM\_CHART\_UPLOAD\_OCI\_CHART\_REPOS\_CREDS


**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Allowed: auto, off, on\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_CHART\_UPLOAD\_COLOR\_MODE

- `--log-level` (default: `"info"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_CHART\_UPLOAD\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_CHART\_UPLOAD\_LOG\_WIDTH


### chart copy

Copy a chart with every image listed in its helm\.sh/images annotation\. FROM and TO are either an OCI repository, oci://REPO\[:TAG\] \(docker://REPO\[:TAG\] or REPO\[:TAG\] also work\), or an archive, archive:PATH or a path ending in \.tar, \.tar\.gz or \.tgz\. A source repository without a tag means the "latest" tag\. An archive is written as an OCI image layout; legacy bundle archives are also read\. Copied to a repository, the chart is renamed to the repository basename and its images are copied into the repository by digest, keeping their tags\. With TAG the chart version is TAG if it is a semver version \(without the "v" prefix\), or 0\.0\.0\-\<unix time\>\-\<TAG slug\> otherwise, and the chart is pushed under the version and TAG, with a "\+" in either pushed as "\_"; without TAG the chart keeps its version and is pushed under it and the source tag, if any \(a legacy bundle archive has none\)\. Images of chart dependencies are copied too, non\-distributable layers included; referrers of the images, like signatures and SBOMs, are not copied\. Loopback registries, like localhost:5000, are reached over plain HTTP\.

**Usage:**

```shell
nelm chart copy FROM TO
```

**Options:**

- `--archive-max-expanded-size` (default: `"64Gi"`)

  Maximum size the source archive may decompress to, nested image tarballs included, and, separately, the maximum size extracted from its tars, e\.g\. 64Gi\. Temporary files may take up to about twice as much\. Vars: \$NELM\_ARCHIVE\_MAX\_EXPANDED\_SIZE, \$NELM\_CHART\_COPY\_ARCHIVE\_MAX\_EXPANDED\_SIZE

- `--sign` (default: `false`)

  Sign the copy if it changes the chart\. Without it, the provenance of a changed chart is dropped\. Vars: \$NELM\_SIGN, \$NELM\_CHART\_COPY\_SIGN

- `--sign-key` (default: `""`)

  Name of the key to sign with\. Vars: \$NELM\_SIGN\_KEY, \$NELM\_CHART\_COPY\_SIGN\_KEY

- `--sign-keyring` (default: `""`)

  Path to the keyring with the signing key\. Vars: \$NELM\_SIGN\_KEYRING, \$NELM\_CHART\_COPY\_SIGN\_KEYRING

- `--sign-passphrase-file` (default: `""`)

  Path to a file with the passphrase of the signing key, "\-" for stdin\. Vars: \$NELM\_SIGN\_PASSPHRASE\_FILE, \$NELM\_CHART\_COPY\_SIGN\_PASSPHRASE\_FILE


**Chart repository options:**

- `--chart-repo-basic-password` (default: `""`)

  Basic auth password to authenticate in chart repository\. Vars: \$NELM\_CHART\_REPO\_BASIC\_PASSWORD, \$NELM\_CHART\_COPY\_CHART\_REPO\_BASIC\_PASSWORD

- `--chart-repo-basic-username` (default: `""`)

  Basic auth username to authenticate in chart repository\. Vars: \$NELM\_CHART\_REPO\_BASIC\_USERNAME, \$NELM\_CHART\_COPY\_CHART\_REPO\_BASIC\_USERNAME

- `--chart-repo-ca` (default: `""`)

  Path to TLS CA file for connecting to chart repository\. Vars: \$NELM\_CHART\_REPO\_CA, \$NELM\_CHART\_COPY\_CHART\_REPO\_CA

- `--chart-repo-cert` (default: `""`)

  Path to TLS client cert file for connecting to chart repository\. Vars: \$NELM\_CHART\_REPO\_CERT, \$NELM\_CHART\_COPY\_CHART\_REPO\_CERT

- `--chart-repo-key` (default: `""`)

  Path to TLS client key file for connecting to chart repository\. Vars: \$NELM\_CHART\_REPO\_KEY, \$NELM\_CHART\_COPY\_CHART\_REPO\_KEY

- `--chart-repo-pass-creds` (default: `false`)

  Allow sending chart repository credentials to domains different from the chart repository domain when downloading charts\. Vars: \$NELM\_CHART\_REPO\_PASS\_CREDS, \$NELM\_CHART\_COPY\_CHART\_REPO\_PASS\_CREDS

- `--chart-repo-request-timeout` (default: `0s`)

  Set timeout for all requests to chart repository\. A request includes its whole body, so the timeout also bounds a whole blob download or upload\. Vars: \$NELM\_CHART\_REPO\_REQUEST\_TIMEOUT, \$NELM\_CHART\_COPY\_CHART\_REPO\_REQUEST\_TIMEOUT

- `--chart-repo-url` (default: `""`)

  Set URL of chart repo to be used to look for chart\. Vars: \$NELM\_CHART\_REPO\_URL, \$NELM\_CHART\_COPY\_CHART\_REPO\_URL

- `--insecure-chart-repos` (default: `false`)

  Allow insecure HTTP connections to chart repository\. Vars: \$NELM\_INSECURE\_CHART\_REPOS, \$NELM\_CHART\_COPY\_INSECURE\_CHART\_REPOS

- `--no-verify-chart-repos-tls` (default: `false`)

  Don't verify TLS certificates of chart repository\. Vars: \$NELM\_NO\_VERIFY\_CHART\_REPOS\_TLS, \$NELM\_CHART\_COPY\_NO\_VERIFY\_CHART\_REPOS\_TLS

- `--oci-chart-repos-creds` (default: `""`)

  Credentials to access OCI chart repositories\. Vars: \$NELM\_OCI\_CHART\_REPOS\_CREDS, \$NELM\_CHART\_COPY\_OCI\_CHART\_REPOS\_CREDS


**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Allowed: auto, off, on\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_CHART\_COPY\_COLOR\_MODE

- `--log-level` (default: `"info"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_CHART\_COPY\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_CHART\_COPY\_LOG\_WIDTH

- `--temp-dir` (default: `""`)

  The directory for temporary files\. By default, create a new directory in the default system directory for temporary files\. Reading an archive needs space for about the decompressed archive and twice its images\. Var: \$NELM\_TEMP\_DIR


### chart pack

Pack a chart directory into a versioned chart archive\. The publish\-time inputs \(values, secret values, set values, patches and default switches\) are stored in \.werf\-data of the chart, on top of the ones the chart directory already has\.

**Usage:**

```shell
nelm chart pack [options...] [chart-dir]
```

**Options:**

- `--dependency-update` (default: `false`)

  Update Chart\.lock and charts/ of the chart directory from Chart\.yaml before packing\. Vars: \$NELM\_DEPENDENCY\_UPDATE, \$NELM\_CHART\_PACK\_DEPENDENCY\_UPDATE

- `--destination` (default: `"."`)

  The directory to save the chart archive to\. Vars: \$NELM\_DESTINATION, \$NELM\_CHART\_PACK\_DESTINATION

- `--sign` (default: `false`)

  Sign the chart archive with a PGP private key and save the provenance file next to it\. Vars: \$NELM\_SIGN, \$NELM\_CHART\_PACK\_SIGN

- `--sign-key` (default: `""`)

  Name of the key to sign the chart archive with\. Vars: \$NELM\_SIGN\_KEY, \$NELM\_CHART\_PACK\_SIGN\_KEY

- `--sign-keyring` (default: `""`)

  Path to keyring containing the key to sign the chart archive with\. Vars: \$NELM\_SIGN\_KEYRING, \$NELM\_CHART\_PACK\_SIGN\_KEYRING

- `--sign-passphrase-file` (default: `""`)

  Path to file with the passphrase of the signing key, "\-" to read it from stdin\. Prompted for if not set\. Vars: \$NELM\_SIGN\_PASSPHRASE\_FILE, \$NELM\_CHART\_PACK\_SIGN\_PASSPHRASE\_FILE


**Values options:**

- `--no-default-values` (default: `false`)

  Ignore values\.yaml of the top\-level chart\. Vars: \$NELM\_NO\_DEFAULT\_VALUES, \$NELM\_CHART\_PACK\_NO\_DEFAULT\_VALUES

- `--reset-values` (default: `false`)

  Drop all publish\-time inputs stored in \.werf\-data of the chart by previous packs \(values, secret values, set values, patches, default switches, release defaults, extra values, annotations, labels and images\) before storing the ones of this pack\. Vars: \$NELM\_RESET\_VALUES, \$NELM\_CHART\_PACK\_RESET\_VALUES

- `--set` (default: `[]`)

  Set new values, where the key is the value path and the value is the value\. Vars: \$NELM\_SET, \$NELM\_CHART\_PACK\_SET

- `--set-file` (default: `[]`)

  Set new values, where the key is the value path and the value is the path to the file with the value content\. Vars: \$NELM\_SET\_FILE, \$NELM\_CHART\_PACK\_SET\_FILE

- `--set-json` (default: `[]`)

  Set new values, where the key is the value path and the value is JSON\. Vars: \$NELM\_SET\_JSON, \$NELM\_CHART\_PACK\_SET\_JSON

- `--set-literal` (default: `[]`)

  Set new values, where the key is the value path and the value is the value\. The value will always become a literal string\. Vars: \$NELM\_SET\_LITERAL, \$NELM\_CHART\_PACK\_SET\_LITERAL

- `--set-root-json` (default: `[]`)

  Set new keys in the global context \(\$\), where the key is the value path and the value is JSON\. This is meant to be generated inside the program, so use \-\-set\-json instead, unless you know what you are doing\. Vars: \$NELM\_SET\_ROOT\_JSON, \$NELM\_CHART\_PACK\_SET\_ROOT\_JSON

- `--set-string` (default: `[]`)

  Set new values, where the key is the value path and the value is the value\. The value will always become a string\. Vars: \$NELM\_SET\_STRING, \$NELM\_CHART\_PACK\_SET\_STRING

- `--values` (default: `[]`)

  Additional values files\. Vars: \$NELM\_VALUES, \$NELM\_CHART\_PACK\_VALUES


**Secret options:**

- `--no-default-secret-values` (default: `false`)

  Ignore secret\-values\.yaml of the top\-level chart\. Vars: \$NELM\_NO\_DEFAULT\_SECRET\_VALUES, \$NELM\_CHART\_PACK\_NO\_DEFAULT\_SECRET\_VALUES

- `--secret-values` (default: `[]`)

  Secret values files paths\. Vars: \$NELM\_SECRET\_VALUES, \$NELM\_CHART\_PACK\_SECRET\_VALUES


**Patch options:**

- `--app-version` (default: `""`)

  Set appVersion of Chart\.yaml\. Vars: \$NELM\_APP\_VERSION, \$NELM\_CHART\_PACK\_APP\_VERSION

- `--chart-name` (default: `""`)

  Set name of Chart\.yaml\. Vars: \$NELM\_CHART\_NAME, \$NELM\_CHART\_PACK\_CHART\_NAME

- `--chart-version` (default: `""`)

  Set version of Chart\.yaml\. Vars: \$NELM\_CHART\_VERSION, \$NELM\_CHART\_PACK\_CHART\_VERSION

- `--no-default-patches` (default: `false`)

  Ignore patches\.yaml of the top\-level chart and subcharts\. Vars: \$NELM\_NO\_DEFAULT\_PATCHES, \$NELM\_CHART\_PACK\_NO\_DEFAULT\_PATCHES

- `--patches` (default: `[]`)

  Additional patches files \(render patches for rendered resources, diff patches for drift detection\)\. Vars: \$NELM\_PATCHES, \$NELM\_CHART\_PACK\_PATCHES


**TypeScript options:**

- `--ts-no-rebuild` (default: `false`)

  Reuse the existing TypeScript bundle instead of rebuilding it\. Vars: \$NELM\_TS\_NO\_REBUILD, \$NELM\_CHART\_PACK\_TS\_NO\_REBUILD


**Chart repository options:**

- `--chart-repo-basic-password` (default: `""`)

  Basic auth password to authenticate in chart repository\. Vars: \$NELM\_CHART\_REPO\_BASIC\_PASSWORD, \$NELM\_CHART\_PACK\_CHART\_REPO\_BASIC\_PASSWORD

- `--chart-repo-basic-username` (default: `""`)

  Basic auth username to authenticate in chart repository\. Vars: \$NELM\_CHART\_REPO\_BASIC\_USERNAME, \$NELM\_CHART\_PACK\_CHART\_REPO\_BASIC\_USERNAME

- `--chart-repo-ca` (default: `""`)

  Path to TLS CA file for connecting to chart repository\. Vars: \$NELM\_CHART\_REPO\_CA, \$NELM\_CHART\_PACK\_CHART\_REPO\_CA

- `--chart-repo-cert` (default: `""`)

  Path to TLS client cert file for connecting to chart repository\. Vars: \$NELM\_CHART\_REPO\_CERT, \$NELM\_CHART\_PACK\_CHART\_REPO\_CERT

- `--chart-repo-key` (default: `""`)

  Path to TLS client key file for connecting to chart repository\. Vars: \$NELM\_CHART\_REPO\_KEY, \$NELM\_CHART\_PACK\_CHART\_REPO\_KEY

- `--chart-repo-request-timeout` (default: `0s`)

  Set timeout for all requests to chart repository\. A request includes its whole body, so the timeout also bounds a whole blob download or upload\. Vars: \$NELM\_CHART\_REPO\_REQUEST\_TIMEOUT, \$NELM\_CHART\_PACK\_CHART\_REPO\_REQUEST\_TIMEOUT

- `--docker-config` (default: `"~/.docker"`)

  Docker config directory path\. Vars: \$DOCKER\_CONFIG, \$NELM\_DOCKER\_CONFIG, \$NELM\_CHART\_PACK\_DOCKER\_CONFIG

- `--insecure-chart-repos` (default: `false`)

  Allow insecure HTTP connections to chart repository\. Vars: \$NELM\_INSECURE\_CHART\_REPOS, \$NELM\_CHART\_PACK\_INSECURE\_CHART\_REPOS

- `--no-update-chart-repos` (default: `false`)

  Don't update chart repositories index\. Vars: \$NELM\_NO\_UPDATE\_CHART\_REPOS, \$NELM\_CHART\_PACK\_NO\_UPDATE\_CHART\_REPOS

- `--no-verify-chart-repos-tls` (default: `false`)

  Don't verify TLS certificates of chart repository\. Vars: \$NELM\_NO\_VERIFY\_CHART\_REPOS\_TLS, \$NELM\_CHART\_PACK\_NO\_VERIFY\_CHART\_REPOS\_TLS

- `--oci-chart-repos-creds` (default: `""`)

  Credentials to access OCI chart repositories\. Vars: \$NELM\_OCI\_CHART\_REPOS\_CREDS, \$NELM\_CHART\_PACK\_OCI\_CHART\_REPOS\_CREDS


**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Allowed: auto, off, on\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_CHART\_PACK\_COLOR\_MODE

- `--log-level` (default: `"info"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_CHART\_PACK\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_CHART\_PACK\_LOG\_WIDTH

- `--temp-dir` (default: `""`)

  The directory for temporary files\. By default, use the default system directory for temporary files\. Var: \$NELM\_TEMP\_DIR


### chart secret key create

Create a new chart secret key\.

**Usage:**

```shell
nelm chart secret key create [options...]
```

**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Allowed: auto, off, on\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_CHART\_SECRET\_KEY\_CREATE\_COLOR\_MODE

- `--log-level` (default: `"error"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_CHART\_SECRET\_KEY\_CREATE\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_CHART\_SECRET\_KEY\_CREATE\_LOG\_WIDTH

- `--temp-dir` (default: `""`)

  The directory for temporary files\. By default, create a new directory in the default system directory for temporary files\. Var: \$NELM\_TEMP\_DIR


### chart secret values-file edit

Interactively edit encrypted values file\.

**Usage:**

```shell
nelm chart secret values-file edit [options...] --secret-key secret-key values-file
```

**Options:**

- `--secret-key` (default: `""`)

  Secret key\. Vars: \$NELM\_SECRET\_KEY, \$NELM\_CHART\_SECRET\_VALUES\_FILE\_EDIT\_SECRET\_KEY


**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Allowed: auto, off, on\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_CHART\_SECRET\_VALUES\_FILE\_EDIT\_COLOR\_MODE

- `--log-level` (default: `"error"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_CHART\_SECRET\_VALUES\_FILE\_EDIT\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_CHART\_SECRET\_VALUES\_FILE\_EDIT\_LOG\_WIDTH

- `--temp-dir` (default: `""`)

  The directory for temporary files\. By default, create a new directory in the default system directory for temporary files\. Var: \$NELM\_TEMP\_DIR


### chart secret values-file encrypt

Encrypt values file and print result to stdout\.

**Usage:**

```shell
nelm chart secret values-file encrypt [options...] --secret-key secret-key values-file
```

**Options:**

- `--save-output-to` (default: `""`)

  Save encrypted output to a file\. Var: \$NELM\_CHART\_SECRET\_VALUES\_FILE\_ENCRYPT\_SAVE\_OUTPUT\_TO

- `--secret-key` (default: `""`)

  Secret key\. Vars: \$NELM\_SECRET\_KEY, \$NELM\_CHART\_SECRET\_VALUES\_FILE\_ENCRYPT\_SECRET\_KEY


**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Allowed: auto, off, on\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_CHART\_SECRET\_VALUES\_FILE\_ENCRYPT\_COLOR\_MODE

- `--log-level` (default: `"error"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_CHART\_SECRET\_VALUES\_FILE\_ENCRYPT\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_CHART\_SECRET\_VALUES\_FILE\_ENCRYPT\_LOG\_WIDTH

- `--temp-dir` (default: `""`)

  The directory for temporary files\. By default, create a new directory in the default system directory for temporary files\. Var: \$NELM\_TEMP\_DIR


### chart secret values-file decrypt

Decrypt values file and print result to stdout\.

**Usage:**

```shell
nelm chart secret values-file decrypt [options...] --secret-key secret-key values-file
```

**Options:**

- `--save-output-to` (default: `""`)

  Save decrypted output to a file\. Var: \$NELM\_CHART\_SECRET\_VALUES\_FILE\_DECRYPT\_SAVE\_OUTPUT\_TO

- `--secret-key` (default: `""`)

  Secret key\. Vars: \$NELM\_SECRET\_KEY, \$NELM\_CHART\_SECRET\_VALUES\_FILE\_DECRYPT\_SECRET\_KEY


**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Allowed: auto, off, on\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_CHART\_SECRET\_VALUES\_FILE\_DECRYPT\_COLOR\_MODE

- `--log-level` (default: `"error"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_CHART\_SECRET\_VALUES\_FILE\_DECRYPT\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_CHART\_SECRET\_VALUES\_FILE\_DECRYPT\_LOG\_WIDTH

- `--temp-dir` (default: `""`)

  The directory for temporary files\. By default, create a new directory in the default system directory for temporary files\. Var: \$NELM\_TEMP\_DIR


### chart secret file edit

Interactively edit encrypted file\.

**Usage:**

```shell
nelm chart secret file edit [options...] --secret-key secret-key file
```

**Options:**

- `--secret-key` (default: `""`)

  Secret key\. Vars: \$NELM\_SECRET\_KEY, \$NELM\_CHART\_SECRET\_FILE\_EDIT\_SECRET\_KEY


**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_CHART\_SECRET\_FILE\_EDIT\_COLOR\_MODE

- `--log-level` (default: `"error"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_CHART\_SECRET\_FILE\_EDIT\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_CHART\_SECRET\_FILE\_EDIT\_LOG\_WIDTH

- `--temp-dir` (default: `""`)

  The directory for temporary files\. By default, create a new directory in the default system directory for temporary files\. Var: \$NELM\_TEMP\_DIR


### chart secret file encrypt

Encrypt file and print result to stdout\.

**Usage:**

```shell
nelm chart secret file encrypt [options...] --secret-key secret-key file
```

**Options:**

- `--save-output-to` (default: `""`)

  Save encrypted output to a file\. Var: \$NELM\_CHART\_SECRET\_FILE\_ENCRYPT\_SAVE\_OUTPUT\_TO

- `--secret-key` (default: `""`)

  Secret key\. Vars: \$NELM\_SECRET\_KEY, \$NELM\_CHART\_SECRET\_FILE\_ENCRYPT\_SECRET\_KEY


**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Allowed: auto, off, on\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_CHART\_SECRET\_FILE\_ENCRYPT\_COLOR\_MODE

- `--log-level` (default: `"error"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_CHART\_SECRET\_FILE\_ENCRYPT\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_CHART\_SECRET\_FILE\_ENCRYPT\_LOG\_WIDTH

- `--temp-dir` (default: `""`)

  The directory for temporary files\. By default, create a new directory in the default system directory for temporary files\. Var: \$NELM\_TEMP\_DIR


### chart secret file decrypt

Decrypt file and print result to stdout\.

**Usage:**

```shell
nelm chart secret file decrypt [options...] --secret-key secret-key file
```

**Options:**

- `--save-output-to` (default: `""`)

  Save decrypted output to a file\. Var: \$NELM\_CHART\_SECRET\_FILE\_DECRYPT\_SAVE\_OUTPUT\_TO

- `--secret-key` (default: `""`)

  Secret key\. Vars: \$NELM\_SECRET\_KEY, \$NELM\_CHART\_SECRET\_FILE\_DECRYPT\_SECRET\_KEY


**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Allowed: auto, off, on\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_CHART\_SECRET\_FILE\_DECRYPT\_COLOR\_MODE

- `--log-level` (default: `"error"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_CHART\_SECRET\_FILE\_DECRYPT\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_CHART\_SECRET\_FILE\_DECRYPT\_LOG\_WIDTH

- `--temp-dir` (default: `""`)

  The directory for temporary files\. By default, create a new directory in the default system directory for temporary files\. Var: \$NELM\_TEMP\_DIR


### chart dependency download

Download chart dependencies from Chart\.lock\.

**Usage:**

```shell
nelm chart dependency download CHART [flags]
```

**Other options:**

- `--burst-limit` (default: `100`)

  client\-side default throttling limit

- `--ca-file` (default: `""`)

  verify certificates of HTTPS\-enabled servers using this CA bundle

- `--cert-file` (default: `""`)

  identify HTTPS client using this SSL certificate file

- `--color` (default: `"auto"`)

  use colored output \(never, auto, always\)

- `--colour` (default: `"auto"`)

  use colored output \(never, auto, always\)

- `--content-cache` (default: `"~/.cache/helm/content"`)

  path to the directory containing cached content \(e\.g\. charts\)

- `--debug` (default: `false`)

  enable verbose output

- `--insecure-skip-tls-verify` (default: `false`)

  skip tls certificate checks for the chart download

- `--key-file` (default: `""`)

  identify HTTPS client using this SSL key file

- `--keyring` (default: `"~/.gnupg/pubring.gpg"`)

  keyring containing public keys

- `--kube-apiserver` (default: `""`)

  the address and the port for the Kubernetes API server

- `--kube-as-group` (default: `[]`)

  group to impersonate for the operation, this flag can be repeated to specify multiple groups\.

- `--kube-as-user` (default: `""`)

  username to impersonate for the operation

- `--kube-ca-file` (default: `""`)

  the certificate authority file for the Kubernetes API server connection

- `--kube-context` (default: `""`)

  name of the kubeconfig context to use

- `--kube-insecure-skip-tls-verify` (default: `false`)

  if true, the Kubernetes API server's certificate will not be checked for validity\. This will make your HTTPS connections insecure

- `--kube-tls-server-name` (default: `""`)

  server name to use for Kubernetes API server certificate validation\. If it is not provided, the hostname used to contact the server is used

- `--kube-token` (default: `""`)

  bearer token used for authentication

- `--kubeconfig` (default: `""`)

  path to the kubeconfig file

- `-n`, `--namespace` (default: `""`)

  namespace scope for this request

- `--password` (default: `""`)

  chart repository password where to locate the requested chart

- `--plain-http` (default: `false`)

  use insecure HTTP connections for the chart download

- `--qps` (default: `0`)

  queries per second used when communicating with the Kubernetes API, not including bursting

- `--registry-config` (default: `"~/.config/helm/registry/config.json"`)

  path to the registry config file

- `--repository-cache` (default: `"~/.cache/helm/repository"`)

  path to the directory containing cached repository indexes

- `--repository-config` (default: `"~/.config/helm/repositories.yaml"`)

  path to the file containing repository names and URLs

- `--skip-refresh` (default: `false`)

  do not refresh the local repository cache

- `--username` (default: `""`)

  chart repository username where to locate the requested chart

- `--verify` (default: `false`)

  verify the packages against signatures


### chart dependency update


Update the on\-disk dependencies to mirror Chart\.yaml\.

This command verifies that the required charts, as expressed in 'Chart\.yaml',
are present in 'charts/' and are at an acceptable version\. It will pull down
the latest charts that satisfy the dependencies, and clean up old dependencies\.

On successful update, this will generate a lock file that can be used to
rebuild the dependencies to an exact version\.

Dependencies are not required to be represented in 'Chart\.yaml'\. For that
reason, an update command will not remove charts unless they are \(a\) present
in the Chart\.yaml file, but \(b\) at the wrong version\.


**Usage:**

```shell
nelm chart dependency update CHART [flags]
```

**Other options:**

- `--burst-limit` (default: `100`)

  client\-side default throttling limit

- `--ca-file` (default: `""`)

  verify certificates of HTTPS\-enabled servers using this CA bundle

- `--cert-file` (default: `""`)

  identify HTTPS client using this SSL certificate file

- `--color` (default: `"auto"`)

  use colored output \(never, auto, always\)

- `--colour` (default: `"auto"`)

  use colored output \(never, auto, always\)

- `--content-cache` (default: `"~/.cache/helm/content"`)

  path to the directory containing cached content \(e\.g\. charts\)

- `--debug` (default: `false`)

  enable verbose output

- `--insecure-skip-tls-verify` (default: `false`)

  skip tls certificate checks for the chart download

- `--key-file` (default: `""`)

  identify HTTPS client using this SSL key file

- `--keyring` (default: `"~/.gnupg/pubring.gpg"`)

  keyring containing public keys

- `--kube-apiserver` (default: `""`)

  the address and the port for the Kubernetes API server

- `--kube-as-group` (default: `[]`)

  group to impersonate for the operation, this flag can be repeated to specify multiple groups\.

- `--kube-as-user` (default: `""`)

  username to impersonate for the operation

- `--kube-ca-file` (default: `""`)

  the certificate authority file for the Kubernetes API server connection

- `--kube-context` (default: `""`)

  name of the kubeconfig context to use

- `--kube-insecure-skip-tls-verify` (default: `false`)

  if true, the Kubernetes API server's certificate will not be checked for validity\. This will make your HTTPS connections insecure

- `--kube-tls-server-name` (default: `""`)

  server name to use for Kubernetes API server certificate validation\. If it is not provided, the hostname used to contact the server is used

- `--kube-token` (default: `""`)

  bearer token used for authentication

- `--kubeconfig` (default: `""`)

  path to the kubeconfig file

- `-n`, `--namespace` (default: `""`)

  namespace scope for this request

- `--password` (default: `""`)

  chart repository password where to locate the requested chart

- `--plain-http` (default: `false`)

  use insecure HTTP connections for the chart download

- `--qps` (default: `0`)

  queries per second used when communicating with the Kubernetes API, not including bursting

- `--registry-config` (default: `"~/.config/helm/registry/config.json"`)

  path to the registry config file

- `--repository-cache` (default: `"~/.cache/helm/repository"`)

  path to the directory containing cached repository indexes

- `--repository-config` (default: `"~/.config/helm/repositories.yaml"`)

  path to the file containing repository names and URLs

- `--skip-refresh` (default: `false`)

  do not refresh the local repository cache

- `--username` (default: `""`)

  chart repository username where to locate the requested chart

- `--verify` (default: `false`)

  verify the packages against signatures


### chart repo add

Set up a new chart repository\.

**Usage:**

```shell
nelm chart repo add [NAME] [URL] [flags]
```

**Other options:**

- `--allow-deprecated-repos` (default: `false`)

  by default, this command will not allow adding official repos that have been permanently deleted\. This disables that behavior

- `--burst-limit` (default: `100`)

  client\-side default throttling limit

- `--ca-file` (default: `""`)

  verify certificates of HTTPS\-enabled servers using this CA bundle

- `--cert-file` (default: `""`)

  identify HTTPS client using this SSL certificate file

- `--color` (default: `"auto"`)

  use colored output \(never, auto, always\)

- `--colour` (default: `"auto"`)

  use colored output \(never, auto, always\)

- `--content-cache` (default: `"~/.cache/helm/content"`)

  path to the directory containing cached content \(e\.g\. charts\)

- `--debug` (default: `false`)

  enable verbose output

- `--force-update` (default: `false`)

  replace \(overwrite\) the repo if it already exists

- `--insecure-skip-tls-verify` (default: `false`)

  skip tls certificate checks for the repository

- `--key-file` (default: `""`)

  identify HTTPS client using this SSL key file

- `--kube-apiserver` (default: `""`)

  the address and the port for the Kubernetes API server

- `--kube-as-group` (default: `[]`)

  group to impersonate for the operation, this flag can be repeated to specify multiple groups\.

- `--kube-as-user` (default: `""`)

  username to impersonate for the operation

- `--kube-ca-file` (default: `""`)

  the certificate authority file for the Kubernetes API server connection

- `--kube-context` (default: `""`)

  name of the kubeconfig context to use

- `--kube-insecure-skip-tls-verify` (default: `false`)

  if true, the Kubernetes API server's certificate will not be checked for validity\. This will make your HTTPS connections insecure

- `--kube-tls-server-name` (default: `""`)

  server name to use for Kubernetes API server certificate validation\. If it is not provided, the hostname used to contact the server is used

- `--kube-token` (default: `""`)

  bearer token used for authentication

- `--kubeconfig` (default: `""`)

  path to the kubeconfig file

- `-n`, `--namespace` (default: `""`)

  namespace scope for this request

- `--pass-credentials` (default: `false`)

  pass credentials to all domains

- `--password` (default: `""`)

  chart repository password

- `--password-stdin` (default: `false`)

  read chart repository password from stdin

- `--qps` (default: `0`)

  queries per second used when communicating with the Kubernetes API, not including bursting

- `--registry-config` (default: `"~/.config/helm/registry/config.json"`)

  path to the registry config file

- `--repository-cache` (default: `"~/.cache/helm/repository"`)

  path to the directory containing cached repository indexes

- `--repository-config` (default: `"~/.config/helm/repositories.yaml"`)

  path to the file containing repository names and URLs

- `--timeout` (default: `2m0s`)

  time to wait for the index file download to complete

- `--username` (default: `""`)

  chart repository username


### chart repo remove

Remove a chart repository\.

**Usage:**

```shell
nelm chart repo remove [REPO1 [REPO2 ...]] [flags]
```

**Other options:**

- `--burst-limit` (default: `100`)

  client\-side default throttling limit

- `--color` (default: `"auto"`)

  use colored output \(never, auto, always\)

- `--colour` (default: `"auto"`)

  use colored output \(never, auto, always\)

- `--content-cache` (default: `"~/.cache/helm/content"`)

  path to the directory containing cached content \(e\.g\. charts\)

- `--debug` (default: `false`)

  enable verbose output

- `--kube-apiserver` (default: `""`)

  the address and the port for the Kubernetes API server

- `--kube-as-group` (default: `[]`)

  group to impersonate for the operation, this flag can be repeated to specify multiple groups\.

- `--kube-as-user` (default: `""`)

  username to impersonate for the operation

- `--kube-ca-file` (default: `""`)

  the certificate authority file for the Kubernetes API server connection

- `--kube-context` (default: `""`)

  name of the kubeconfig context to use

- `--kube-insecure-skip-tls-verify` (default: `false`)

  if true, the Kubernetes API server's certificate will not be checked for validity\. This will make your HTTPS connections insecure

- `--kube-tls-server-name` (default: `""`)

  server name to use for Kubernetes API server certificate validation\. If it is not provided, the hostname used to contact the server is used

- `--kube-token` (default: `""`)

  bearer token used for authentication

- `--kubeconfig` (default: `""`)

  path to the kubeconfig file

- `-n`, `--namespace` (default: `""`)

  namespace scope for this request

- `--qps` (default: `0`)

  queries per second used when communicating with the Kubernetes API, not including bursting

- `--registry-config` (default: `"~/.config/helm/registry/config.json"`)

  path to the registry config file

- `--repository-cache` (default: `"~/.cache/helm/repository"`)

  path to the directory containing cached repository indexes

- `--repository-config` (default: `"~/.config/helm/repositories.yaml"`)

  path to the file containing repository names and URLs


### chart repo update

Update info about available charts for all chart repositories\.

**Usage:**

```shell
nelm chart repo update [REPO1 [REPO2 ...]] [flags]
```

**Other options:**

- `--burst-limit` (default: `100`)

  client\-side default throttling limit

- `--color` (default: `"auto"`)

  use colored output \(never, auto, always\)

- `--colour` (default: `"auto"`)

  use colored output \(never, auto, always\)

- `--content-cache` (default: `"~/.cache/helm/content"`)

  path to the directory containing cached content \(e\.g\. charts\)

- `--debug` (default: `false`)

  enable verbose output

- `--kube-apiserver` (default: `""`)

  the address and the port for the Kubernetes API server

- `--kube-as-group` (default: `[]`)

  group to impersonate for the operation, this flag can be repeated to specify multiple groups\.

- `--kube-as-user` (default: `""`)

  username to impersonate for the operation

- `--kube-ca-file` (default: `""`)

  the certificate authority file for the Kubernetes API server connection

- `--kube-context` (default: `""`)

  name of the kubeconfig context to use

- `--kube-insecure-skip-tls-verify` (default: `false`)

  if true, the Kubernetes API server's certificate will not be checked for validity\. This will make your HTTPS connections insecure

- `--kube-tls-server-name` (default: `""`)

  server name to use for Kubernetes API server certificate validation\. If it is not provided, the hostname used to contact the server is used

- `--kube-token` (default: `""`)

  bearer token used for authentication

- `--kubeconfig` (default: `""`)

  path to the kubeconfig file

- `-n`, `--namespace` (default: `""`)

  namespace scope for this request

- `--qps` (default: `0`)

  queries per second used when communicating with the Kubernetes API, not including bursting

- `--registry-config` (default: `"~/.config/helm/registry/config.json"`)

  path to the registry config file

- `--repository-cache` (default: `"~/.cache/helm/repository"`)

  path to the directory containing cached repository indexes

- `--repository-config` (default: `"~/.config/helm/repositories.yaml"`)

  path to the file containing repository names and URLs

- `--timeout` (default: `2m0s`)

  time to wait for the index file download to complete


### chart repo login

Log in to an OCI registry with charts\.

**Usage:**

```shell
nelm chart repo login [host] [flags]
```

**Other options:**

- `--burst-limit` (default: `100`)

  client\-side default throttling limit

- `--ca-file` (default: `""`)

  verify certificates of HTTPS\-enabled servers using this CA bundle

- `--cert-file` (default: `""`)

  identify registry client using this SSL certificate file

- `--color` (default: `"auto"`)

  use colored output \(never, auto, always\)

- `--colour` (default: `"auto"`)

  use colored output \(never, auto, always\)

- `--content-cache` (default: `"~/.cache/helm/content"`)

  path to the directory containing cached content \(e\.g\. charts\)

- `--debug` (default: `false`)

  enable verbose output

- `--insecure` (default: `false`)

  allow connections to TLS registry without certs

- `--key-file` (default: `""`)

  identify registry client using this SSL key file

- `--kube-apiserver` (default: `""`)

  the address and the port for the Kubernetes API server

- `--kube-as-group` (default: `[]`)

  group to impersonate for the operation, this flag can be repeated to specify multiple groups\.

- `--kube-as-user` (default: `""`)

  username to impersonate for the operation

- `--kube-ca-file` (default: `""`)

  the certificate authority file for the Kubernetes API server connection

- `--kube-context` (default: `""`)

  name of the kubeconfig context to use

- `--kube-insecure-skip-tls-verify` (default: `false`)

  if true, the Kubernetes API server's certificate will not be checked for validity\. This will make your HTTPS connections insecure

- `--kube-tls-server-name` (default: `""`)

  server name to use for Kubernetes API server certificate validation\. If it is not provided, the hostname used to contact the server is used

- `--kube-token` (default: `""`)

  bearer token used for authentication

- `--kubeconfig` (default: `""`)

  path to the kubeconfig file

- `-n`, `--namespace` (default: `""`)

  namespace scope for this request

- `-p`, `--password` (default: `""`)

  registry password or identity token

- `--password-stdin` (default: `false`)

  read password or identity token from stdin

- `--plain-http` (default: `false`)

  use insecure HTTP connections for the chart upload

- `--qps` (default: `0`)

  queries per second used when communicating with the Kubernetes API, not including bursting

- `--registry-config` (default: `"~/.config/helm/registry/config.json"`)

  path to the registry config file

- `--repository-cache` (default: `"~/.cache/helm/repository"`)

  path to the directory containing cached repository indexes

- `--repository-config` (default: `"~/.config/helm/repositories.yaml"`)

  path to the file containing repository names and URLs

- `-u`, `--username` (default: `""`)

  registry username


### chart repo logout

Log out from an OCI registry with charts\.

**Usage:**

```shell
nelm chart repo logout [host] [flags]
```

**Other options:**

- `--burst-limit` (default: `100`)

  client\-side default throttling limit

- `--color` (default: `"auto"`)

  use colored output \(never, auto, always\)

- `--colour` (default: `"auto"`)

  use colored output \(never, auto, always\)

- `--content-cache` (default: `"~/.cache/helm/content"`)

  path to the directory containing cached content \(e\.g\. charts\)

- `--debug` (default: `false`)

  enable verbose output

- `--kube-apiserver` (default: `""`)

  the address and the port for the Kubernetes API server

- `--kube-as-group` (default: `[]`)

  group to impersonate for the operation, this flag can be repeated to specify multiple groups\.

- `--kube-as-user` (default: `""`)

  username to impersonate for the operation

- `--kube-ca-file` (default: `""`)

  the certificate authority file for the Kubernetes API server connection

- `--kube-context` (default: `""`)

  name of the kubeconfig context to use

- `--kube-insecure-skip-tls-verify` (default: `false`)

  if true, the Kubernetes API server's certificate will not be checked for validity\. This will make your HTTPS connections insecure

- `--kube-tls-server-name` (default: `""`)

  server name to use for Kubernetes API server certificate validation\. If it is not provided, the hostname used to contact the server is used

- `--kube-token` (default: `""`)

  bearer token used for authentication

- `--kubeconfig` (default: `""`)

  path to the kubeconfig file

- `-n`, `--namespace` (default: `""`)

  namespace scope for this request

- `--qps` (default: `0`)

  queries per second used when communicating with the Kubernetes API, not including bursting

- `--registry-config` (default: `"~/.config/helm/registry/config.json"`)

  path to the registry config file

- `--repository-cache` (default: `"~/.cache/helm/repository"`)

  path to the directory containing cached repository indexes

- `--repository-config` (default: `"~/.config/helm/repositories.yaml"`)

  path to the file containing repository names and URLs


### chart ts init

Initialize the files needed to render manifests using TypeScript\. If PATH is not specified, uses the current directory\.

**Usage:**

```shell
nelm chart ts init [PATH]
```

**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Allowed: auto, off, on\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_CHART\_TS\_INIT\_COLOR\_MODE

- `--log-level` (default: `"info"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_CHART\_TS\_INIT\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_CHART\_TS\_INIT\_LOG\_WIDTH

- `--temp-dir` (default: `""`)

  The directory for temporary files\. By default, create a new directory in the default system directory for temporary files\. Var: \$NELM\_TEMP\_DIR


### chart ts build

Build TypeScript chart in the specified directory\. If PATH is not specified, uses the current directory\.

**Usage:**

```shell
nelm chart ts build [PATH]
```

**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Allowed: auto, off, on\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_CHART\_TS\_BUILD\_COLOR\_MODE

- `--log-level` (default: `"info"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_CHART\_TS\_BUILD\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_CHART\_TS\_BUILD\_LOG\_WIDTH

- `--temp-dir` (default: `""`)

  The directory for temporary files\. By default, create a new directory in the default system directory for temporary files\. Var: \$NELM\_TEMP\_DIR


### completion bash

Generate the autocompletion script for the bash shell\.

This script depends on the 'bash\-completion' package\.
If it is not installed already, you can install it via your OS's package manager\.

To load completions in your current shell session:

	source <(nelm completion bash)

To load completions for every new session, execute once:

\#\#\#\# Linux:

	nelm completion bash > /etc/bash_completion.d/nelm

\#\#\#\# macOS:

	nelm completion bash > $(brew --prefix)/etc/bash_completion.d/nelm

You will need to start a new shell for this setup to take effect\.


**Usage:**

```shell
nelm completion bash
```

**Other options:**

- `--no-descriptions` (default: `false`)

  disable completion descriptions


### completion fish

Generate the autocompletion script for the fish shell\.

To load completions in your current shell session:

	nelm completion fish | source

To load completions for every new session, execute once:

	nelm completion fish > ~/.config/fish/completions/nelm.fish

You will need to start a new shell for this setup to take effect\.


**Usage:**

```shell
nelm completion fish [flags]
```

**Other options:**

- `--no-descriptions` (default: `false`)

  disable completion descriptions


### completion powershell

Generate the autocompletion script for powershell\.

To load completions in your current shell session:

	nelm completion powershell | Out-String | Invoke-Expression

To load completions for every new session, add the output of the above command
to your powershell profile\.


**Usage:**

```shell
nelm completion powershell [flags]
```

**Other options:**

- `--no-descriptions` (default: `false`)

  disable completion descriptions


### completion zsh

Generate the autocompletion script for the zsh shell\.

If shell completion is not already enabled in your environment you will need
to enable it\.  You can execute the following once:

	echo "autoload -U compinit; compinit" >> ~/.zshrc

To load completions in your current shell session:

	source <(nelm completion zsh)

To load completions for every new session, execute once:

\#\#\#\# Linux:

	nelm completion zsh > "${fpath[1]}/_nelm"

\#\#\#\# macOS:

	nelm completion zsh > $(brew --prefix)/share/zsh/site-functions/_nelm

You will need to start a new shell for this setup to take effect\.


**Usage:**

```shell
nelm completion zsh [flags]
```

**Other options:**

- `--no-descriptions` (default: `false`)

  disable completion descriptions


### version

Show version\.

**Usage:**

```shell
nelm version [options...]
```

**Other options:**

- `--color-mode` (default: `"auto"`)

  Color mode for logs\. Allowed: auto, off, on\. Vars: \$NELM\_COLOR\_MODE, \$NELM\_VERSION\_COLOR\_MODE

- `--log-level` (default: `"error"`)

  Set log level\. Allowed: silent, error, warning, info, debug, trace\. Both debug and trace can log secrets in rendered manifests, and trace can also log decrypted values\. Vars: \$NELM\_LOG\_LEVEL, \$NELM\_VERSION\_LOG\_LEVEL

- `--log-width` (default: `0`)

  Set log width\. 0 to detect automatically\. Vars: \$NELM\_LOG\_WIDTH, \$NELM\_VERSION\_LOG\_WIDTH

- `--output-format` (default: `"yaml"`)

  Result output format\. Vars: \$NELM\_OUTPUT\_FORMAT, \$NELM\_VERSION\_OUTPUT\_FORMAT

- `--temp-dir` (default: `""`)

  The directory for temporary files\. By default, create a new directory in the default system directory for temporary files\. Var: \$NELM\_TEMP\_DIR


## Feature Gates

Feature gates are experimental features that can be enabled via environment variables.

### NELM_FEAT_PERIODIC_STACK_TRACES

**Default:** `false`

Print stack traces periodically to help with debugging deadlocks and other issues

### NELM_FEAT_ADOPT_DECKHOUSE_CONTROLLER_FIELDS

**Default:** `false`

Adopt managed fields owned by the legacy "deckhouse\-controller" field manager \(the pre\-nelm Helm 3 engine\)\. Unsafe if any resource still has hook\-owned "deckhouse\-controller" entries

