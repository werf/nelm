package werfdata

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/samber/lo"

	helmchart "github.com/werf/nelm/v2/pkg/helm/pkg/chart"
	"github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
)

const (
	legacyExtraAnnotationsFileName = "extra_annotations.json"
	legacyExtraLabelsFileName      = "extra_labels.json"
)

// FromChartWithLegacyMetadata is FromChart for applying the chart's annotations and labels: a chart
// without .werf-data published in the legacy bundle format gets the ones of its
// extra_annotations.json and extra_labels.json, as legacy bundles were applied with them. Only
// install, plan, render and lint read them, so a stored release's files never block rollback or
// uninstall.
func FromChartWithLegacyMetadata(chart helmchart.Accessor) (*Data, error) {
	if chart == nil || len(chart.WerfDataFiles()) > 0 {
		return FromChart(chart)
	}

	data := &Data{}
	if _, err := MigrateLegacyMetadata(chart.Files(), data); err != nil {
		return nil, fmt.Errorf("read legacy annotations and labels of chart %q: %w", chart.Name(), err)
	}

	return data, nil
}

// FromChart returns the parsed .werf-data of the chart, empty if it has none. Stored releases
// never have .werf-data, so rollback and uninstall get an empty one.
func FromChart(chart helmchart.Accessor) (*Data, error) {
	if chart == nil || len(chart.WerfDataFiles()) == 0 {
		return &Data{}, nil
	}

	data, err := Parse(chart.WerfDataFiles())
	if err != nil {
		return nil, fmt.Errorf("parse %s of chart %q: %w", DirName, chart.Name(), err)
	}

	return data, nil
}

// MigrateLegacyMetadata moves the extra_annotations.json and extra_labels.json of a chart published
// in the legacy bundle format into the metadata of data, classifying the annotations like deploying
// a legacy bundle did. It returns the other files.
func MigrateLegacyMetadata(files []*common.File, data *Data) ([]*common.File, error) {
	var result []*common.File
	for _, f := range files {
		switch f.Name {
		case legacyExtraAnnotationsFileName:
			annotations := map[string]string{}
			if err := json.Unmarshal(f.Data, &annotations); err != nil {
				return nil, fmt.Errorf("parse %s: %w", f.Name, err)
			}

			extraAnnotations := map[string]string{}

			serviceAnnotations := map[string]string{}
			for key, value := range annotations {
				if strings.HasPrefix(key, "project.werf.io/") || strings.Contains(key, "ci.werf.io/") || key == "werf.io/release-channel" {
					serviceAnnotations[key] = value
				} else {
					extraAnnotations[key] = value
				}
			}

			data.Metadata.ExtraAnnotations = lo.Assign(extraAnnotations, data.Metadata.ExtraAnnotations)
			data.Metadata.ExtraRuntimeAnnotations = lo.Assign(serviceAnnotations, data.Metadata.ExtraRuntimeAnnotations)
			data.Metadata.ReleaseInfoAnnotations = lo.Assign(serviceAnnotations, data.Metadata.ReleaseInfoAnnotations)
		case legacyExtraLabelsFileName:
			labels := map[string]string{}
			if err := json.Unmarshal(f.Data, &labels); err != nil {
				return nil, fmt.Errorf("parse %s: %w", f.Name, err)
			}

			data.Metadata.ExtraLabels = lo.Assign(labels, data.Metadata.ExtraLabels)
		default:
			result = append(result, f)
		}
	}

	return result, nil
}
