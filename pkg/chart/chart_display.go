package chart

import (
	"context"
	"fmt"
	"sort"

	"github.com/samber/lo"

	"github.com/werf/nelm/v2/pkg/resource/spec"
	"github.com/werf/nelm/v2/pkg/werfdata"
)

type BuildDisplayResourceSpecsOptions struct {
	RuntimeAnnotations map[string]string
	RuntimeLabels      map[string]string
}

// BuildDisplayResourceSpecs returns copies of the resource specs of rendered with the runtime
// annotations and labels they are deployed with: the ones of its chart overridden per key by the
// ones of opts. The specs of rendered must be releasable already, as built by
// spec.BuildReleasableResourceSpecs, not the ones RenderChart returns.
func BuildDisplayResourceSpecs(ctx context.Context, rendered *RenderChartResult, releaseNamespace string, opts BuildDisplayResourceSpecsOptions) ([]*spec.ResourceSpec, error) {
	werfData, err := werfdata.FromChartWithLegacyMetadata(rendered.Chart)
	if err != nil {
		return nil, fmt.Errorf("get chart annotations: %w", err)
	}

	annotations := lo.Assign(werfData.Metadata.ExtraRuntimeAnnotations, opts.RuntimeAnnotations)

	var result []*spec.ResourceSpec
	for _, res := range rendered.ResourceSpecs {
		unstruct := res.Unstruct.DeepCopy()

		spec.SetAnnotationsAndLabels(unstruct, annotations, opts.RuntimeLabels)

		result = append(result, spec.NewResourceSpec(unstruct, releaseNamespace, spec.ResourceSpecOptions{
			FilePath: res.FilePath,
			StoreAs:  res.StoreAs,
		}))
	}

	sort.SliceStable(result, func(i, j int) bool {
		return spec.ResourceSpecSortHandler(result[i], result[j])
	})

	return result, nil
}
