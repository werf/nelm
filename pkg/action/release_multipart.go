package action

import (
	"context"
	"errors"
	"fmt"

	"github.com/samber/lo"

	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmstatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

type installPredecessorOptions struct {
	artifact      bool
	autoRollback  bool
	compareConfig bool
	needDeployed  bool
}

func loadInstallPredecessors(ctx context.Context, history *release.History, opts installPredecessorOptions) (helmrel.Accessor, helmrel.Accessor, error) {
	var revisions []release.Revision
	if opts.artifact || opts.autoRollback {
		var err error

		revisions, err = history.Revisions(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("get release revisions: %w", err)
		}
	}

	groups := release.LoadRevisionOptions{Resources: opts.needDeployed, CompareDeployed: opts.compareConfig}
	if opts.artifact {
		versions := lo.FilterMap(revisions, func(revision release.Revision, _ int) (int, bool) {
			status := helmstatus.Status(revision.Status)

			return revision.Version, status == helmstatus.StatusDeployed || status.IsPending()
		})
		groups.FullForVersions = append(groups.FullForVersions, versions...)
	}

	if opts.autoRollback {
		versions := lo.Map(release.DeployedRevisions(revisions), func(revision release.Revision, _ int) int {
			return revision.Version
		})
		groups.FullForVersions = append(groups.FullForVersions, versions...)
	}

	data, found, err := history.LoadLastRevision(ctx, groups)
	if err != nil {
		return nil, nil, fmt.Errorf("load latest release: %w", err)
	}

	if !found {
		return nil, nil, nil
	}

	last, err := release.RevisionAccessor(ctx, data)
	if err != nil {
		return nil, nil, fmt.Errorf("assemble latest release: %w", err)
	}

	if !opts.needDeployed && !opts.autoRollback {
		return last, nil, nil
	}

	revisions, err = history.Revisions(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("get release revisions: %w", err)
	}

	deployed, hasDeployed := lo.Last(release.DeployedRevisions(revisions))
	if !hasDeployed {
		return last, nil, nil
	}

	if last.Version() == deployed.Version {
		return last, last, nil
	}

	groups.CompareDeployed = false

	data, err = history.LoadRevision(ctx, deployed, groups)
	if err != nil {
		return nil, nil, fmt.Errorf("load last deployed release: %w", err)
	}

	previous, err := release.RevisionAccessor(ctx, data)
	if err != nil {
		return nil, nil, fmt.Errorf("assemble last deployed release: %w", err)
	}

	return last, previous, nil
}

func revisionDataResourceSpecs(ctx context.Context, data *release.RevisionData, namespace string) ([]*spec.ResourceSpec, error) {
	if !data.Loaded.Resources || data.Resources == nil {
		return nil, errors.New("resources group is required")
	}

	accessor, err := release.RevisionAccessor(ctx, data)
	if err != nil {
		return nil, fmt.Errorf("assemble resource projection: %w", err)
	}

	specs, err := release.ReleaseToResourceSpecs(ctx, accessor, namespace)
	if err != nil {
		return nil, fmt.Errorf("convert resource projection: %w", err)
	}

	return specs, nil
}

func resolveSavedDiffPatches(ctx context.Context, resources *release.RevisionResources, defaultDisable bool, files []string, legacy spec.Patches) (spec.CompiledPatches, error) {
	var rules []spec.Patch
	for _, file := range resources.Patches {
		if defaultDisable {
			continue
		}

		patches, err := spec.ParseChartPatchesData(ctx, file.Data, file.ChartScope)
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
