package spec

import (
	"context"
	"fmt"
)

func ParseChartPatchesData(ctx context.Context, data []byte, chartScope string) (Patches, error) {
	if err := ctx.Err(); err != nil {
		return Patches{}, fmt.Errorf("read chart patches: %w", err)
	}

	patches, err := parsePatchesFile(data)
	if err != nil {
		return Patches{}, fmt.Errorf("parse chart patches: %w", err)
	}

	for index := range patches.Diff {
		patches.Diff[index].chartScope = chartScope
	}

	for index := range patches.PlanDisplay {
		patches.PlanDisplay[index].chartScope = chartScope
	}

	for index := range patches.Render {
		patches.Render[index].chartScope = chartScope
	}

	return patches, nil
}
