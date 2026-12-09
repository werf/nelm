package plan

import (
	"context"
	"fmt"

	"github.com/werf/nelm/v2/pkg/common"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/release"
)

const (
	// No-op
	ReleaseTypeNone ReleaseType = "none"
	// First release revision is to be installed
	ReleaseTypeInstall ReleaseType = "install"
	// New release revision is to be installed as an upgrade over the previous one
	ReleaseTypeUpgrade ReleaseType = "upgrade"
	// New release revision is to be installed, based on one of the previous revisions
	ReleaseTypeRollback ReleaseType = "rollback"
	// One of the previous revisions is to be superseded by a successful release
	ReleaseTypeSupersede ReleaseType = "supersede"
	// One of the previous revisions, left pending by an interrupted deploy, is to be marked failed by
	// a successful release
	ReleaseTypeFail ReleaseType = "fail"
	// Release is to be uninstalled as a whole, with its resources
	ReleaseTypeUninstall ReleaseType = "uninstall"
	// Release revision is to be dropped/deleted (its resources are untouched)
	ReleaseTypeDelete ReleaseType = "delete"
)

type ReleaseType string

// Data class, which stores all info to make a decision on what to do with the release revision
// in the plan.
type ReleaseInfo struct {
	Revision release.Revision          `json:"revision"`
	Release  *release.VersionedRelease `json:"release"`

	Must                   ReleaseType `json:"must"`
	MustFailOnFailedDeploy bool        `json:"mustFailOnFailedDeploy"`
}

// Build ReleaseInfos from Releases that we got from the cluster. Here we actually decide on what to
// do with each release revision. Compute here as much as you can: Release shouldn't be used for
// decision making (its just a JSON representation of a Helm release) and BuildPlan is complex
// enough already.
func BuildReleaseInfos(ctx context.Context, deployType common.DeployType, prevReleases []helmrel.Accessor, newRel helmrel.Accessor) ([]*ReleaseInfo, error) {
	var infos []*ReleaseInfo
	switch deployType {
	case common.DeployTypeInitial, common.DeployTypeInstall:
		infos = append(infos, &ReleaseInfo{
			Must:                   ReleaseTypeInstall,
			MustFailOnFailedDeploy: true,
			Release:                &release.VersionedRelease{Accessor: newRel},
			Revision:               release.NewRevisionFromAccessor(newRel),
		})
	case common.DeployTypeUpgrade:
		infos = append(infos, &ReleaseInfo{
			Must:                   ReleaseTypeUpgrade,
			MustFailOnFailedDeploy: true,
			Release:                &release.VersionedRelease{Accessor: newRel},
			Revision:               release.NewRevisionFromAccessor(newRel),
		})
	case common.DeployTypeRollback:
		infos = append(infos, &ReleaseInfo{
			Must:                   ReleaseTypeRollback,
			MustFailOnFailedDeploy: true,
			Release:                &release.VersionedRelease{Accessor: newRel},
			Revision:               release.NewRevisionFromAccessor(newRel),
		})
	default:
		panic("unexpected deploy type")
	}

	for _, rel := range prevReleases {
		var must ReleaseType
		switch status := helmreleasecommon.Status(rel.Status()); {
		case status == helmreleasecommon.StatusDeployed:
			must = ReleaseTypeSupersede
		case status.IsPending():
			must = ReleaseTypeFail
		default:
			continue
		}

		infos = append(infos, &ReleaseInfo{
			Must:     must,
			Release:  &release.VersionedRelease{Accessor: rel},
			Revision: release.NewRevisionFromAccessor(rel),
		})
	}

	return infos, nil
}

// Build ReleaseInfos for an uninstall. Only the last published revision needs a release, since it is
// the only one whose status is rewritten; other revisions are dropped by name and version alone. For a
// multipart revision the release may be a projection of the loaded groups.
func BuildUninstallReleaseInfos(ctx context.Context, revisions []release.Revision, data *release.RevisionData) ([]*ReleaseInfo, error) {
	if len(revisions) == 0 {
		return nil, nil
	}

	if data == nil || !data.Published {
		return nil, fmt.Errorf("published uninstall data is required")
	}

	lastRel, err := release.RevisionAccessor(ctx, data)
	if err != nil {
		return nil, fmt.Errorf("build release for uninstall: %w", err)
	}

	infos := make([]*ReleaseInfo, 0, len(revisions))

	found := false
	for _, revision := range revisions {
		if revision.Version != data.Revision.Version {
			infos = append(infos, &ReleaseInfo{
				Must:     ReleaseTypeDelete,
				Revision: revision,
			})

			continue
		}

		if revision.Name != data.Revision.Name || revision.Namespace != data.Revision.Namespace {
			return nil, fmt.Errorf("uninstall data identity does not match history")
		}

		infos = append(infos, &ReleaseInfo{
			Must:                   ReleaseTypeUninstall,
			MustFailOnFailedDeploy: true,
			Release:                &release.VersionedRelease{Accessor: lastRel},
			Revision:               revision,
		})

		found = true
	}

	if !found {
		return nil, fmt.Errorf("uninstall data revision %d is absent from history", data.Revision.Version)
	}

	return infos, nil
}
