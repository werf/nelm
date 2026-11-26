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
	HeadStatus    string `json:"-"`
	Multipart     bool   `json:"multipart,omitempty"`
	StoragePhase  string `json:"storagePhase,omitempty"`
	PayloadAbsent bool   `json:"payloadAbsent,omitempty"`
	Deleting      bool   `json:"deleting,omitempty"`
	// Annotations is nil when they must be read from the body.
	Annotations map[string]string `json:"annotations,omitempty"`
	Name        string            `json:"name"`
	Namespace   string            `json:"namespace"`
	Status      string            `json:"status"`
	Version     int               `json:"version"`
}

func NewRevisionFromAccessor(rel helmrel.Accessor) Revision {
	var annotations map[string]string
	if rel.Annotations()[storageAnnotationReleaseVersion] == storageAnnotationReleaseVersionV1 {
		annotations = maps.Clone(rel.Annotations())
	}

	return Revision{
		Annotations: annotations,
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

// RevisionSummary has either Summary or DecodeErr wrapping ErrReleaseUndecodable.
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
	revisions = lo.Filter(revisions, func(revision Revision, _ int) bool { return !revision.PayloadAbsent && !revision.Deleting })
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
	return fmt.Errorf("%w: release %s/%s revision %d, state object %q", ErrRevisionDeleting, r.Namespace, r.Name, r.Version, multipartStateName(r.Name, r.Version))
}
