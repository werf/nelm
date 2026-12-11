package action

import (
	"context"
	"fmt"

	"github.com/samber/lo"

	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func lazyReleaseResourceSpecs(ctx context.Context, rel *release.LazyRelease, namespace string) ([]*spec.ResourceSpec, error) {
	data, err := rel.Data(ctx, release.LoadRevisionOptions{Resources: true})
	if err != nil {
		return nil, fmt.Errorf("load resources of revision %d: %w", rel.Version(), err)
	}

	specs, err := release.RevisionDataToResourceSpecs(ctx, data, namespace)
	if err != nil {
		return nil, fmt.Errorf("convert resources of revision %d: %w", rel.Version(), err)
	}

	return specs, nil
}

// loadInstallPredecessors selects the latest and the latest deployed revisions without reading their
// bodies. When they are the same revision, both are the same value, so a group is read only once.
func loadInstallPredecessors(ctx context.Context, history *release.History) (*release.LazyRelease, *release.LazyRelease, error) {
	revisions, err := history.Revisions(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("get release revisions: %w", err)
	}

	lastRevision, found := lo.Last(revisions)
	if !found {
		return nil, nil, nil
	}

	last := release.NewLazyReleaseFromRevision(lastRevision, history)

	deployedRevision, found := lo.Last(release.DeployedRevisions(revisions))
	if !found {
		return last, nil, nil
	}

	if deployedRevision.Version == lastRevision.Version {
		return last, last, nil
	}

	return last, release.NewLazyReleaseFromRevision(deployedRevision, history), nil
}

func resolveSavedDiffPatches(ctx context.Context, data *release.RevisionData, defaultDisable bool, files []string, legacy spec.Patches) (spec.CompiledPatches, error) {
	var rules []spec.Patch
	if !defaultDisable && data.Resources.Patches != nil {
		var chartScope string
		if data.Chart != nil {
			chartScope = data.Chart.Name
		}

		patches, err := spec.ParseChartPatchesData(ctx, data.Resources.Patches, chartScope)
		if err != nil {
			return spec.CompiledPatches{}, fmt.Errorf("parse saved patches: %w", err)
		}

		rules = append(rules, patches.Diff...)
	}

	supplied, err := spec.LoadPatchesFiles(files)
	if err != nil {
		return spec.CompiledPatches{}, fmt.Errorf("load patches files: %w", err)
	}

	rules = append(rules, supplied.Diff...)
	rules = append(rules, legacy.Diff...)

	compiled, err := spec.CompilePatches(rules)
	if err != nil {
		return spec.CompiledPatches{}, fmt.Errorf("compile saved diff patches: %w", err)
	}

	return spec.CompiledPatches{Diff: compiled}, nil
}
