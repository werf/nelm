package action

import (
	"context"
	"errors"
	"fmt"

	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/log"
	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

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

func loadUninstallRevision(ctx context.Context, history *release.History, revisions []release.Revision) (*release.RevisionData, bool, error) {
	for index := len(revisions) - 1; index >= 0; index-- {
		revision := revisions[index]

		data, err := history.LoadRevision(ctx, revision, release.LoadRevisionOptions{Resources: true})
		if errors.Is(err, release.ErrRevisionUnpublished) {
			log.Default.Warn(ctx, "Skipped revision %d of release %q without its own published payload", revision.Version, revision.Name)
			continue
		}

		if err != nil {
			return nil, false, fmt.Errorf("load uninstall data: %w", err)
		}

		return data, true, nil
	}

	return nil, false, nil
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
