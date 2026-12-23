package release

import (
	"fmt"
	"maps"
	"time"

	"github.com/samber/lo"

	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

type Revision struct {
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
}

func NewRevisionFromAccessor(rel helmrel.Accessor) Revision {
	var annotations map[string]string
	if rel.Annotations()[storageAnnotationReleaseVersion] == storageAnnotationReleaseVersionV1 {
		annotations = maps.Clone(rel.Annotations())
	}

	return Revision{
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

// RevisionSummary has either Summary or a row-specific error in DecodeErr.
type RevisionSummary struct {
	DecodeErr error
	Revision  Revision
	Summary   *ReleaseSummary
}

type ReleaseSummaryChart struct {
	AppVersion string `json:"appVersion"`
	Name       string `json:"name"`
	Version    string `json:"version"`
}

// DeployedRevisions expects revisions sorted by ascending Version.
func DeployedRevisions(revisions []Revision) []Revision {
	revisions = lo.Filter(revisions, func(revision Revision, _ int) bool { return !revision.Deleting })
	_, lastUninstalledIndex, lastUninstalledFound := lo.FindLastIndexOf(revisions, func(r Revision) bool {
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

	return lo.Filter(revisionsSinceUninstalled, func(r Revision, _ int) bool {
		return r.Status == helmreleasecommon.StatusDeployed.String() ||
			r.Status == helmreleasecommon.StatusSuperseded.String()
	})
}

func deletingRevisionError(r Revision) error {
	key := r.deletingObject
	if key == "" {
		key = storageKey(r.Name, r.Version)
	}

	return fmt.Errorf("%w: release %s/%s revision %d, storage object %q", ErrRevisionDeleting, r.Namespace, r.Name, r.Version, key)
}
