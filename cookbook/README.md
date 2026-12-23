<!-- Generated from docs-src/cookbook by task cookbook:generate -->

# Kubernetes deployment cookbook

## [Helm upgrade failed: the release Secret exceeds 1 MiB](helm-release-size-limit/README.md)

`Secret sh.helm.release.v1.… is invalid: data: Too long: must have at most 1048576 bytes`

Topics: Helm upgrade, Kubernetes Secrets, CRDs, Nelm multipart releases

## [Why helm uninstall --cascade orphan still deletes chart resources](helm-uninstall-cascade-orphan/README.md)

`helm uninstall --cascade orphan deleted resources I expected to keep`

Topics: Helm uninstall, Kubernetes ownerReferences, resource policies, Nelm delete propagation

## [Helm upgrade deletes a resource after --take-ownership](helm-upgrade-after-take-ownership/README.md)

`Both releases are deployed, but the resource disappeared after upgrading its former owner`

Topics: Helm upgrade, --take-ownership, helm.sh/resource-policy: keep, Nelm adoption

## [Helm says “Chart.yaml file is missing” for a chart that has one](helmignore-chart-yaml-missing/README.md)

`Chart.yaml file is missing`

Topics: Helm lint, helm package, .helmignore, Nelm chart lint
