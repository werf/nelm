package action

import (
	"context"
	"errors"
	"fmt"

	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/log"
	"github.com/werf/nelm/v2/pkg/plan"
	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func buildMultipartDeleteOnlyResSpecs(ctx context.Context, history *release.History, namespace string, excluded, existing []*spec.ResourceSpec) ([]*spec.ResourceSpec, error) {
	seen := map[string]bool{}
	for _, resource := range excluded {
		seen[resource.ID()] = true
	}

	var result []*spec.ResourceSpec
	for _, candidate := range existing {
		if seen[candidate.ID()] {
			continue
		}

		seen[candidate.ID()] = true
		result = append(result, candidate)
	}

	revisions := history.Revisions()
	for index := len(revisions) - 1; index >= 0; index-- {
		revision := revisions[index]
		if !revision.Multipart || revision.PayloadAbsent || revision.Deleting {
			continue
		}

		data, err := history.LoadRevisionData(ctx, revision, release.LoadRevisionDataOptions{Resources: true})
		if err != nil {
			return nil, fmt.Errorf("load historical resources of revision %d: %w", revision.Version, err)
		}

		specs, err := revisionDataResourceSpecs(ctx, data, namespace)
		if err != nil {
			return nil, fmt.Errorf("convert historical resources: %w", err)
		}

		for _, resource := range specs {
			if seen[resource.ID()] {
				continue
			}

			seen[resource.ID()] = true
			result = append(result, resource)
		}
	}

	return result, nil
}

func planHasMultipartCleanup(ctx context.Context, history *release.History, namespace string, target helmrel.Accessor, installPlan *plan.Plan) (bool, error) {
	deleteIDs := map[string]bool{}
	for _, operation := range installPlan.Operations() {
		if operation.Type == plan.OperationTypeDelete {
			deleteIDs[operation.Config.(*plan.OperationConfigDelete).ResourceMeta.ID()] = true
		}
	}

	if len(deleteIDs) == 0 {
		return false, nil
	}

	targetSpecs, err := release.ReleaseToResourceSpecs(ctx, target, namespace)
	if err != nil {
		return false, fmt.Errorf("read cleanup target resources: %w", err)
	}

	for _, resource := range targetSpecs {
		delete(deleteIDs, resource.ID())
	}

	if len(deleteIDs) == 0 {
		return false, nil
	}

	for _, revision := range history.Revisions() {
		if !revision.Multipart || revision.PayloadAbsent || revision.Deleting {
			continue
		}

		data, err := history.LoadRevisionData(ctx, revision, release.LoadRevisionDataOptions{Resources: true})
		if err != nil {
			return false, fmt.Errorf("load historical cleanup resources: %w", err)
		}

		specs, err := revisionDataResourceSpecs(ctx, data, namespace)
		if err != nil {
			return false, err
		}

		for _, resource := range specs {
			if deleteIDs[resource.ID()] {
				return true, nil
			}
		}
	}

	return false, nil
}

func loadPreviousPublishedRelease(ctx context.Context, history *release.History, revisions []release.Revision) (helmrel.Accessor, bool, error) {
	for index := len(revisions) - 1; index >= 0; index-- {
		revision := revisions[index]
		if revision.PayloadAbsent || revision.Deleting {
			continue
		}

		rel, err := history.Release(ctx, revision.Version)
		if errors.Is(err, release.ErrRevisionUnpublished) {
			revisions[index].PayloadAbsent = true

			log.Default.Warn(ctx, "Skipped revision %d of release %q without its own published payload", revision.Version, revision.Name)

			continue
		}

		if err != nil {
			return nil, false, fmt.Errorf("load previous release: %w", err)
		}

		return rel, true, nil
	}

	return nil, false, nil
}

func loadUninstallRevision(ctx context.Context, history *release.History, revisions []release.Revision) (helmrel.Accessor, *release.RevisionData, bool, error) {
	for index := len(revisions) - 1; index >= 0; index-- {
		revision := revisions[index]
		if revision.PayloadAbsent || revision.Deleting {
			continue
		}

		if revision.Multipart {
			data, err := history.LoadRevisionData(ctx, revision, release.LoadRevisionDataOptions{Resources: true})
			if err != nil {
				return nil, nil, false, fmt.Errorf("load uninstall data: %w", err)
			}

			return nil, data, true, nil
		}

		rel, err := history.Release(ctx, revision.Version)
		if errors.Is(err, release.ErrRevisionUnpublished) {
			revisions[index].PayloadAbsent = true
			continue
		}

		if err != nil {
			return nil, nil, false, fmt.Errorf("load uninstall release: %w", err)
		}

		return rel, nil, true, nil
	}

	return nil, nil, false, nil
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

func revisionDataResourceSpecs(ctx context.Context, data *release.RevisionData, namespace string) ([]*spec.ResourceSpec, error) {
	if !data.Loaded.Resources || data.Resources == nil {
		return nil, errors.New("resources group is required")
	}

	rls := &helmrelease.Release{
		Name:             data.Revision.Name,
		Namespace:        data.Revision.Namespace,
		Version:          data.Revision.Version,
		Info:             &helmrelease.Info{},
		Manifest:         data.Resources.Manifest,
		UnstoredManifest: data.Resources.UnstoredManifest,
		Hooks:            data.Resources.Hooks,
		ApplyMethod:      data.Resources.ApplyMethod,
	}

	accessor, err := helmrel.NewAccessor(rls)
	if err != nil {
		return nil, fmt.Errorf("access resource projection: %w", err)
	}

	specs, err := release.ReleaseToResourceSpecs(ctx, accessor, namespace)
	if err != nil {
		return nil, fmt.Errorf("convert resource projection: %w", err)
	}

	return specs, nil
}
