package action

import (
	"context"
	"fmt"

	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func resolveSavedDiffPatches(ctx context.Context, rel *release.Release, defaultDisable bool, files []string, legacy spec.Patches) (spec.CompiledPatches, error) {
	var rules []spec.Patch

	savedPatches, err := rel.Patches(ctx)
	if err != nil {
		return spec.CompiledPatches{}, fmt.Errorf("get saved patches: %w", err)
	}

	chartScope := ""
	if summary, err := rel.ChartSummary(ctx); err != nil {
		return spec.CompiledPatches{}, fmt.Errorf("get chart of saved patches: %w", err)
	} else if summary != nil {
		chartScope = summary.Name
	}

	if !defaultDisable && savedPatches != nil {
		patches, err := spec.ParseChartPatchesData(ctx, savedPatches, chartScope)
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
