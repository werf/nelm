package release

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

func TestDeployedRevisions(t *testing.T) {
	deployed := helmreleasecommon.StatusDeployed.String()
	superseded := helmreleasecommon.StatusSuperseded.String()
	failed := helmreleasecommon.StatusFailed.String()
	uninstalled := helmreleasecommon.StatusUninstalled.String()
	uninstalling := helmreleasecommon.StatusUninstalling.String()

	rev := func(version int, status string) Metadata {
		return Metadata{Name: "myrelease", Namespace: "test-ns", Version: version, Status: status}
	}

	tests := []struct {
		name     string
		input    []Metadata
		expected []int
	}{
		{
			name:     "empty",
			input:    nil,
			expected: nil,
		},
		{
			name:     "only failed",
			input:    []Metadata{rev(1, failed), rev(2, failed)},
			expected: nil,
		},
		{
			name:     "deployed and superseded mixed with failed",
			input:    []Metadata{rev(1, superseded), rev(2, failed), rev(3, deployed)},
			expected: []int{1, 3},
		},
		{
			name:     "uninstalled in the middle drops everything before it",
			input:    []Metadata{rev(1, superseded), rev(2, uninstalled), rev(3, deployed)},
			expected: []int{3},
		},
		{
			name:     "uninstalled last yields nothing",
			input:    []Metadata{rev(1, deployed), rev(2, uninstalled)},
			expected: nil,
		},
		{
			name:     "uninstalling last yields nothing",
			input:    []Metadata{rev(1, deployed), rev(2, uninstalling)},
			expected: nil,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			result := DeployedRevisions(test.input)

			versions := make([]int, 0, len(result))
			for _, r := range result {
				versions = append(versions, r.Version)
			}

			if len(test.expected) == 0 {
				assert.Empty(t, versions)

				return
			}

			assert.Equal(t, test.expected, versions)
		})
	}
}

func TestMetadataWithSummary(t *testing.T) {
	bodyAnnotations := map[string]string{"source": "body"}
	deployedAt := time.Date(2026, 12, 25, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		name     string
		revision Metadata
		summary  *ReleaseSummary
		expected MetadataWithSummary
	}{
		{
			name:     "annotations of the storage object win over the body",
			revision: Metadata{Name: "app", Namespace: "ns", Version: 2, Annotations: map[string]string{"source": "metadata"}},
			summary:  &ReleaseSummary{Annotations: bodyAnnotations, Chart: &ReleaseSummaryChart{AppVersion: "1.0", Name: "app", Version: "2.0"}, DeployedAt: deployedAt},
			expected: MetadataWithSummary{
				Metadata:     Metadata{Name: "app", Namespace: "ns", Version: 2, Annotations: map[string]string{"source": "metadata"}},
				AppVersion:   "1.0",
				ChartName:    "app",
				ChartVersion: "2.0",
				DeployedAt:   deployedAt,
			},
		},
		{
			name:     "annotations of the body fill a row without storage annotations",
			revision: Metadata{Name: "app", Namespace: "ns", Version: 2},
			summary:  &ReleaseSummary{Annotations: bodyAnnotations, DeployedAt: deployedAt},
			expected: MetadataWithSummary{
				Metadata:   Metadata{Name: "app", Namespace: "ns", Version: 2, Annotations: bodyAnnotations},
				DeployedAt: deployedAt,
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.expected, metadataWithSummary(test.revision, test.summary))
		})
	}
}
