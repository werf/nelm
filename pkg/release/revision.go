package release

import (
	"fmt"
	"maps"
	"time"

	"github.com/samber/lo"

	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

type Metadata struct {
	Deleting bool `json:"deleting,omitempty"`
	// Annotations is nil when they must be read from the body: a release held in memory has no
	// storage annotations, and a release stored by Helm keeps them only in its body.
	Annotations map[string]string `json:"annotations,omitempty"`
	// Labels are the storage labels of the revision. A release held in memory has the labels
	// it was built with.
	Labels    map[string]string `json:"-"`
	Name      string            `json:"name"`
	Namespace string            `json:"namespace"`
	Status    string            `json:"status"`
	Version   int               `json:"version"`

	deletingObject string
	// objectUID identifies the storage object the revision was selected from. It is empty for a
	// release held in memory and for storage drivers without object identity. It is not serialized,
	// so a release restored from JSON, as in a plan artifact, has none either.
	objectUID string
}

func NewMetadataFromAccessor(rel helmrel.Accessor) Metadata {
	var annotations map[string]string
	if rel.Annotations()[storageAnnotationReleaseVersion] == storageAnnotationReleaseVersionV1 {
		annotations = maps.Clone(rel.Annotations())
	}

	return Metadata{
		Annotations: annotations,
		Labels:      maps.Clone(rel.Labels()),
		Name:        rel.Name(),
		Namespace:   rel.Namespace(),
		Status:      rel.Status(),
		Version:     rel.Version(),
	}
}

// ReleaseSummary is the part of a release body that listings show.
type ReleaseSummary struct {
	Annotations map[string]string
	// Chart is nil without chart metadata.
	Chart      *ReleaseSummaryChart
	DeployedAt time.Time
}

// MetadataWithSummary is a metadata row with the details of its body. ChartName is empty without
// chart metadata. Annotations are filled from the body when the storage object carries none; without
// DecodeErr, nil means the release has none. With DecodeErr the summary fields are empty; the row is
// still returned.
type MetadataWithSummary struct {
	Metadata

	AppVersion   string
	ChartName    string
	ChartVersion string
	DecodeErr    error
	DeployedAt   time.Time
}

type ReleaseSummaryChart struct {
	AppVersion string `json:"appVersion"`
	Name       string `json:"name"`
	Version    string `json:"version"`
}

// DeployedRevisions expects revisions sorted by ascending Version.
func DeployedRevisions(revisions []Metadata) []Metadata {
	revisions = lo.Filter(revisions, func(revision Metadata, _ int) bool { return !revision.Deleting })
	_, lastUninstalledIndex, lastUninstalledFound := lo.FindLastIndexOf(revisions, func(r Metadata) bool {
		return r.Status == helmreleasecommon.StatusUninstalled.String() ||
			r.Status == helmreleasecommon.StatusUninstalling.String()
	})

	revisionsSinceUninstalled := revisions
	if lastUninstalledFound {
		if lastUninstalledIndex == len(revisions)-1 {
			return nil
		}

		revisionsSinceUninstalled = revisions[lastUninstalledIndex+1:]
	}

	return lo.Filter(revisionsSinceUninstalled, func(r Metadata, _ int) bool {
		return r.Status == helmreleasecommon.StatusDeployed.String() ||
			r.Status == helmreleasecommon.StatusSuperseded.String()
	})
}

// ReleaseToMetadata returns the storage metadata of the revision with the status of the release,
// read without the storage. The maps of the result are copies.
func ReleaseToMetadata(rel *Release) Metadata {
	metadata := rel.body.metadata

	if rel.body.loader != nil && rel.body.data != nil {
		// A release stored by Helm keeps its annotations only in its body.
		metadata.Annotations = nil
		if annotations := rel.body.data.Metadata.Annotations; annotations[storageAnnotationReleaseVersion] == storageAnnotationReleaseVersionV1 {
			metadata.Annotations = annotations
		}
	}

	metadata.Annotations = maps.Clone(metadata.Annotations)
	metadata.Labels = maps.Clone(metadata.Labels)
	metadata.Status = rel.Status().String()

	return metadata
}

// checkRevisionObject rejects a storage object that replaced the one the revision was selected from:
// the number of a removed revision can be taken again.
func checkRevisionObject(revision Metadata, obj *storedObject) error {
	if revision.objectUID != "" && obj.UID != "" && revision.objectUID != obj.UID {
		return fmt.Errorf("%w: revision %d of release %q was replaced since it was selected", ErrReleaseNotFound, revision.Version, revision.Name)
	}

	return nil
}

func deletingRevisionError(r Metadata) error {
	key := r.deletingObject
	if key == "" {
		key = storageKey(r.Name, r.Version)
	}

	return fmt.Errorf("%w: release %s/%s revision %d, storage object %q", ErrRevisionDeleting, r.Namespace, r.Name, r.Version, key)
}

// metadataWithSummary attaches the decoded body summary to a metadata row. The annotations of the
// body fill the row when the storage object carries none.
func metadataWithSummary(revision Metadata, summary *ReleaseSummary) MetadataWithSummary {
	row := MetadataWithSummary{
		Metadata:   revision,
		DeployedAt: summary.DeployedAt,
	}

	if row.Annotations == nil {
		row.Annotations = summary.Annotations
	}

	if summary.Chart != nil {
		row.AppVersion, row.ChartName, row.ChartVersion = summary.Chart.AppVersion, summary.Chart.Name, summary.Chart.Version
	}

	return row
}
