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
	artifact     bool
	autoRollback bool
	buildPlan    bool
}

func loadInstallPredecessors(ctx context.Context, history *release.History, opts installPredecessorOptions) (helmrel.Accessor, helmrel.Accessor, error) {
	revisions, err := history.Revisions(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("get release revisions: %w", err)
	}

	lastRevision, found := lo.Last(revisions)
	if !found {
		return nil, nil, nil
	}

	deployedRevision, hasDeployed := lo.Last(release.DeployedRevisions(revisions))
	needArchive := func(revision release.Revision) bool {
		status := helmstatus.Status(revision.Status)

		return opts.artifact && (status == helmstatus.StatusDeployed || status.IsPending()) ||
			opts.autoRollback && hasDeployed && revision.Version == deployedRevision.Version
	}

	// A deployed last revision is compared with the new one, which needs its resources and values.
	lastIsDeployed := lastRevision.Status == helmstatus.StatusDeployed.String()

	last, err := loadInstallPredecessor(ctx, history, lastRevision, release.LoadRevisionOptions{
		Resources: opts.buildPlan || lastIsDeployed || needArchive(lastRevision),
		Archive:   needArchive(lastRevision),
	})
	if err != nil {
		return nil, nil, fmt.Errorf("load latest release: %w", err)
	}

	if !hasDeployed || !opts.buildPlan && !opts.autoRollback {
		return last, nil, nil
	}

	if deployedRevision.Version == lastRevision.Version {
		return last, last, nil
	}

	deployed, err := loadInstallPredecessor(ctx, history, deployedRevision, release.LoadRevisionOptions{
		Resources: true,
		Archive:   needArchive(deployedRevision),
	})
	if err != nil {
		return nil, nil, fmt.Errorf("load last deployed release: %w", err)
	}

	return last, deployed, nil
}

func loadInstallPredecessor(ctx context.Context, history *release.History, revision release.Revision, opts release.LoadRevisionOptions) (helmrel.Accessor, error) {
	data, err := history.LoadRevision(ctx, revision, opts)
	if err != nil {
		return nil, fmt.Errorf("load revision %d: %w", revision.Version, err)
	}

	accessor, err := release.RevisionAccessor(ctx, data)
	if err != nil {
		return nil, fmt.Errorf("assemble revision %d: %w", revision.Version, err)
	}

	return accessor, nil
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
