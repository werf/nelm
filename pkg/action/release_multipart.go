package action

import (
	"context"
	"errors"
	"fmt"

	"github.com/samber/lo"

	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmstatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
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
	revisions := history.Revisions()

	groups := release.LoadRevisionOptions{Resources: opts.needDeployed, CompareDeployed: opts.compareConfig}
	if opts.artifact {
		for _, r := range revisions {
			status := helmstatus.Status(r.Status)
			if status == helmstatus.StatusDeployed || status.IsPending() {
				groups.FullForVersions = append(groups.FullForVersions, r.Version)
			}
		}
	}

	if opts.autoRollback {
		// Pruning can remove the rollback source before the install fails.
		for _, r := range release.DeployedRevisions(revisions) {
			groups.FullForVersions = append(groups.FullForVersions, r.Version)
		}
	}

	data, found, err := history.LoadLastRevision(ctx, groups)
	if err != nil {
		return nil, nil, fmt.Errorf("load latest release: %w", err)
	}

	if !found {
		return nil, nil, nil
	}

	last, err := planningAccessor(ctx, data)
	if err != nil {
		return nil, nil, err
	}

	deployed, hasDeployed := lo.Last(release.DeployedRevisions(history.Revisions()))
	if (!opts.needDeployed && !opts.autoRollback) || !hasDeployed {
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

	previous, err := planningAccessor(ctx, data)

	return last, previous, err
}

func revisionDataResourceSpecs(ctx context.Context, data *release.RevisionData, namespace string) ([]*spec.ResourceSpec, error) {
	if !data.Loaded.Resources || data.Resources == nil {
		return nil, errors.New("resources group is required")
	}

	accessor, err := planningAccessor(ctx, data)
	if err != nil {
		return nil, err
	}

	specs, err := release.ReleaseToResourceSpecs(ctx, accessor, namespace)
	if err != nil {
		return nil, fmt.Errorf("convert resource projection: %w", err)
	}

	return specs, nil
}

func planningAccessor(ctx context.Context, data *release.RevisionData) (helmrel.Accessor, error) {
	if data.Loaded.Archive && data.Loaded.Defaults && data.Loaded.Resources && data.Loaded.Config {
		acc, err := release.FullRevisionAccessor(ctx, data)
		if err != nil {
			return nil, fmt.Errorf("assemble full release: %w", err)
		}

		return acc, nil
	}

	state := data.State

	rls := &helmrelease.Release{Name: data.Revision.Name, Namespace: data.Revision.Namespace, Version: data.Revision.Version, Labels: data.Labels, Config: data.Config, Info: &helmrelease.Info{
		FirstDeployed: state.FirstDeployed, LastDeployed: state.LastDeployed, Deleted: state.Deleted, Description: state.Description, Status: state.Status, Annotations: data.Revision.Annotations,
	}}
	if resources := data.Resources; resources != nil {
		rls.Manifest, rls.UnstoredManifest, rls.Hooks, rls.ApplyMethod, rls.Info.Notes = resources.Manifest, resources.UnstoredManifest, resources.Hooks, resources.ApplyMethod, resources.Notes
	}

	acc, err := helmrel.NewAccessor(rls)
	if err != nil {
		return nil, fmt.Errorf("access planning data: %w", err)
	}

	return acc, nil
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
