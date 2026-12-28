package spec

import (
	"context"
	"fmt"
	"maps"

	helmchart "github.com/werf/nelm/v2/pkg/helm/pkg/chart"
	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	"github.com/werf/nelm/v2/pkg/werfdata"
)

type ResolvePatchesOptions struct {
	DefaultPatchesDisable bool
	Patches               Patches
	PatchesFiles          []string
}

type ResolveDiffPatchesOptions struct {
	DefaultPatchesDisable bool
	Patches               Patches
	PatchesFiles          []string
}

// ResolveDiffPatches compiles only the diff rules, for rollback and install from a chart render
// result: nothing is rendered there, so render rules have nothing to apply to and their jq
// variables would have no values.
func ResolveDiffPatches(ctx context.Context, chart helmchart.Accessor, opts ResolveDiffPatchesOptions) ([]*CompiledPatch, error) {
	patches, err := collectPatches(chart, opts.DefaultPatchesDisable, opts.PatchesFiles, opts.Patches)
	if err != nil {
		return nil, fmt.Errorf("collect patches: %w", err)
	}

	diffPatches, err := CompilePatches(patches.Diff)
	if err != nil {
		return nil, fmt.Errorf("compile diff patches: %w", err)
	}

	return diffPatches, nil
}

// ResolvePatches collects the patches of the chart and of opts and compiles them. Chart-shipped
// rules are scoped to their own chart subtree, rules from patches files and programmatically
// supplied ones are not. All kinds are compiled right away, so an invalid rule fails before
// anything is applied. renderedValues is the top-level context the chart was rendered with, which
// render patches get as jq variables; it is required whenever there are render rules to compile,
// so a caller that has nothing rendered uses ResolveDiffPatches instead.
func ResolvePatches(ctx context.Context, chart helmchart.Accessor, renderedValues map[string]interface{}, opts ResolvePatchesOptions) (CompiledPatches, error) {
	patches, err := collectPatches(chart, opts.DefaultPatchesDisable, opts.PatchesFiles, opts.Patches)
	if err != nil {
		return CompiledPatches{}, fmt.Errorf("collect patches: %w", err)
	}

	diffPatches, err := CompilePatches(patches.Diff)
	if err != nil {
		return CompiledPatches{}, fmt.Errorf("compile diff patches: %w", err)
	}

	if len(patches.Render) == 0 {
		return CompiledPatches{Diff: diffPatches}, nil
	}

	if renderedValues == nil {
		return CompiledPatches{}, fmt.Errorf("rendered values are required to compile render patches, use ResolveDiffPatches where nothing is rendered")
	}

	renderContext, err := renderContextFor(chart, renderedValues)
	if err != nil {
		return CompiledPatches{}, fmt.Errorf("build render context: %w", err)
	}

	renderPatches, err := CompileRenderPatches(patches.Render, renderContext)
	if err != nil {
		return CompiledPatches{}, fmt.Errorf("compile render patches: %w", err)
	}

	return CompiledPatches{Diff: diffPatches, Render: renderPatches}, nil
}

// renderContextFor splits the rendered top-level context, which holds what chart
// templates saw, into the parts render patches get as jq variables, with a
// per-subchart entry so a subchart's rules resolve against their own chart.
func renderContextFor(chart helmchart.Accessor, renderedValues map[string]interface{}) (RenderContext, error) {
	subcharts, err := subchartContexts(chart, renderedValues["Values"])
	if err != nil {
		return RenderContext{}, fmt.Errorf("build subchart contexts: %w", err)
	}

	rootChart := renderedValues["Chart"]
	if chart != nil {
		rootChart = chartMetadata(chart)
	}

	return RenderContext{
		Values:       renderedValues["Values"],
		Release:      renderedValues["Release"],
		Chart:        rootChart,
		Capabilities: renderedValues["Capabilities"],
		Subcharts:    subcharts,
	}, nil
}

// subchartContexts walks the chart tree so a rule shipped by a subchart sees the
// values and metadata its own templates saw: its section of the parent values,
// which already carries the globals merged in, and its own chart metadata.
func subchartContexts(chart helmchart.Accessor, values interface{}) (map[string]SubchartContext, error) {
	contexts := map[string]SubchartContext{}

	if chart == nil {
		return contexts, nil
	}

	for _, dep := range chart.Dependencies() {
		depAccessor, err := helmchart.NewAccessor(dep)
		if err != nil {
			return nil, fmt.Errorf("access subchart of %q: %w", chart.ChartFullPath(), err)
		}

		depValues := subchartValues(values, depAccessor.Name())

		contexts[depAccessor.ChartFullPath()] = SubchartContext{
			Chart:  chartMetadata(depAccessor),
			Values: depValues,
		}

		depContexts, err := subchartContexts(depAccessor, depValues)
		if err != nil {
			return nil, fmt.Errorf("build contexts of subcharts of %q: %w", depAccessor.ChartFullPath(), err)
		}

		maps.Copy(contexts, depContexts)
	}

	return contexts, nil
}

// chartMetadata mirrors what the render engine puts in .Chart: the chart's own
// metadata plus IsRoot, which the metadata itself does not carry.
func chartMetadata(chart helmchart.Accessor) map[string]interface{} {
	metadata := chart.MetadataAsMap()
	if metadata == nil {
		metadata = map[string]interface{}{}
	}

	metadata["IsRoot"] = chart.IsRoot()

	return metadata
}

// Publish-time patches from the chart's .werf-data go between the chart-shipped ones and the
// caller's patches files, and the publish-time switch that disables the default patches disables
// the chart-shipped ones too.
func collectPatches(chart helmchart.Accessor, defaultDisable bool, patchesFiles []string, legacyPatches Patches) (Patches, error) {
	werfData, err := werfdata.FromChart(chart)
	if err != nil {
		return Patches{}, fmt.Errorf("get chart %s: %w", werfdata.DirName, err)
	}

	var patches Patches

	if !defaultDisable && !werfData.Metadata.DefaultPatchesDisable {
		chartPatches, err := CollectChartPatches(chart)
		if err != nil {
			return Patches{}, fmt.Errorf("collect chart patches: %w", err)
		}

		patches.Diff = append(patches.Diff, chartPatches.Diff...)
		patches.Render = append(patches.Render, chartPatches.Render...)
	}

	publishPatchesFiles, err := werfData.PatchesFiles()
	if err != nil {
		return Patches{}, fmt.Errorf("get %s patches files: %w", werfdata.DirName, err)
	}

	for i, data := range publishPatchesFiles {
		publishPatches, err := ParsePatchesData(data)
		if err != nil {
			return Patches{}, fmt.Errorf("patches file %s/%s: %w", werfdata.DirName, werfData.Metadata.Patches[i], err)
		}

		patches.Diff = append(patches.Diff, publishPatches.Diff...)
		patches.Render = append(patches.Render, publishPatches.Render...)
	}

	filePatches, err := LoadPatchesFiles(patchesFiles)
	if err != nil {
		return Patches{}, fmt.Errorf("load patches files: %w", err)
	}

	patches.Diff = append(patches.Diff, filePatches.Diff...)
	patches.Render = append(patches.Render, filePatches.Render...)

	patches.Diff = append(patches.Diff, legacyPatches.Diff...)
	patches.Render = append(patches.Render, legacyPatches.Render...)

	return patches, nil
}

func subchartValues(values interface{}, subchartName string) interface{} {
	switch v := values.(type) {
	case map[string]interface{}:
		return v[subchartName]
	case chartcommon.Values:
		return v[subchartName]
	default:
		return nil
	}
}
