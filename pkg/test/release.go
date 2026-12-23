package test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"sigs.k8s.io/yaml"

	"github.com/werf/nelm/v2/pkg/common"
	chart "github.com/werf/nelm/v2/pkg/helm/pkg/chart"
	chartv2 "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource/spec"
	"github.com/werf/nelm/v2/pkg/util"
)

// NewRelease builds a release held in memory from a Helm release, the way an action does before
// storing it. The manifest is parsed into resource specs, so the release keeps the resources of
// the release, not its text.
func NewRelease(ctx context.Context, t *testing.T, rls *helmrelease.Release) *release.Release {
	t.Helper()

	var resources []*spec.ResourceSpec

	for _, manifest := range util.SplitManifests(rls.Manifest) {
		res, err := spec.NewResourceSpecFromManifest(ctx, manifest, rls.Namespace, spec.ResourceSpecOptions{
			StoreAs:                         common.StoreAsRegular,
			DropInvalidAnnotationsAndLabels: true,
		})
		require.NoError(t, err, "construct resource spec from manifest")

		resources = append(resources, res)
	}

	for _, hook := range rls.Hooks {
		hookAcc, err := helmrel.NewHookAccessor(hook)
		require.NoError(t, err, "get hook accessor")

		res, err := spec.NewResourceSpecFromManifest(ctx, hookAcc.Manifest(), rls.Namespace, spec.ResourceSpecOptions{
			StoreAs:                         common.StoreAsHook,
			DropInvalidAnnotationsAndLabels: true,
		})
		require.NoError(t, err, "construct resource spec from hook manifest")

		resources = append(resources, res)
	}

	for _, manifest := range util.SplitManifests(rls.UnstoredManifest) {
		res, err := spec.NewResourceSpecFromManifest(ctx, manifest, rls.Namespace, spec.ResourceSpecOptions{
			StoreAs:                         common.StoreAsNone,
			DropInvalidAnnotationsAndLabels: true,
		})
		require.NoError(t, err, "construct resource spec from unstored manifest")

		resources = append(resources, res)
	}

	chrt := rls.Chart
	if chrt == nil {
		chrt = &chartv2.Chart{Metadata: &chartv2.Metadata{Name: "chart", Version: "1.0.0", APIVersion: chartv2.APIVersionV2}}
	}

	accessor, err := chart.NewAccessor(chrt)
	require.NoError(t, err, "access chart")

	opts := release.ReleaseOptions{Labels: rls.Labels}
	if rls.Info != nil {
		opts.InfoAnnotations, opts.Notes = rls.Info.Annotations, rls.Info.Notes
	}

	rel, err := release.NewRelease(rls.Name, rls.Namespace, rls.Version, common.DeployTypeUpgrade, resources, accessor, rls.Config, opts)
	require.NoError(t, err, "construct release")

	if rls.Info != nil && rls.Info.Status != "" {
		rel = rel.WithStatus(ctx, rls.Info.Status)
	}

	return rel
}

// NormalizeManifest parses the manifest into resources and serializes them back, as a release
// built in memory does, so a stored manifest can be compared with the text it was built from.
func NormalizeManifest(ctx context.Context, t *testing.T, releaseNamespace, manifest string) string {
	t.Helper()

	var normalized []string

	for _, doc := range util.SplitManifests(manifest) {
		res, err := spec.NewResourceSpecFromManifest(ctx, doc, releaseNamespace, spec.ResourceSpecOptions{
			StoreAs:                         common.StoreAsNone,
			DropInvalidAnnotationsAndLabels: true,
		})
		require.NoError(t, err, "construct resource spec from manifest")

		data, err := yaml.Marshal(res.Unstruct.UnstructuredContent())
		require.NoError(t, err, "marshal resource")

		normalized = append(normalized, string(data))
	}

	return strings.Join(normalized, "\n---\n")
}
