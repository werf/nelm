package plan

import (
	"context"
	"fmt"

	"github.com/werf/nelm/v2/pkg/common"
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
	Revision release.Revision `json:"revision"`
	Release  *release.Release `json:"release"`

	Must                   ReleaseType `json:"must"`
	MustFailOnFailedDeploy bool        `json:"mustFailOnFailedDeploy"`
}

// Build ReleaseInfos from Releases that we got from the cluster. Here we actually decide on what to
// do with each release revision. Compute here as much as you can: Release shouldn't be used for
// decision making (its just a JSON representation of a Helm release) and BuildPlan is complex
// enough already.
func BuildReleaseInfos(ctx context.Context, deployType common.DeployType, prevReleases []*release.Release, newRel *release.Release) ([]*ReleaseInfo, error) {
	var infos []*ReleaseInfo
	switch deployType {
	case common.DeployTypeInitial, common.DeployTypeInstall:
		infos = append(infos, &ReleaseInfo{
			Must:                   ReleaseTypeInstall,
			MustFailOnFailedDeploy: true,
			Release:                newRel,
			Revision:               releaseRevision(newRel),
		})
	case common.DeployTypeUpgrade:
		infos = append(infos, &ReleaseInfo{
			Must:                   ReleaseTypeUpgrade,
			MustFailOnFailedDeploy: true,
			Release:                newRel,
			Revision:               releaseRevision(newRel),
		})
	case common.DeployTypeRollback:
		infos = append(infos, &ReleaseInfo{
			Must:                   ReleaseTypeRollback,
			MustFailOnFailedDeploy: true,
			Release:                newRel,
			Revision:               releaseRevision(newRel),
		})
	default:
		panic("unexpected deploy type")
	}

	for _, rel := range prevReleases {
		var must ReleaseType
		switch status := rel.Status(); {
		case status == helmreleasecommon.StatusDeployed:
			must = ReleaseTypeSupersede
		case status.IsPending():
			must = ReleaseTypeFail
		default:
			continue
		}

		infos = append(infos, &ReleaseInfo{
			Must:     must,
			Release:  rel,
			Revision: releaseRevision(rel),
		})
	}

	return infos, nil
}

// BuildUninstallReleaseInfos requires the release only for the last revision, whose status
// is updated during uninstall. Older revisions are deleted by name and version.
func BuildUninstallReleaseInfos(ctx context.Context, revisions []release.Revision, lastRel *release.Release) ([]*ReleaseInfo, error) {
	if len(revisions) == 0 {
		return nil, nil
	}

	if lastRel == nil {
		return nil, fmt.Errorf("uninstall release is required")
	}

	lastRevision := revisions[len(revisions)-1]
	if lastRel.Version() != lastRevision.Version {
		return nil, fmt.Errorf("uninstall release revision %d does not match the last revision %d", lastRel.Version(), lastRevision.Version)
	}

	if lastRel.Name() != lastRevision.Name || lastRel.Namespace() != lastRevision.Namespace {
		return nil, fmt.Errorf("uninstall release identity does not match history")
	}

	infos := make([]*ReleaseInfo, 0, len(revisions))

	for _, revision := range revisions[:len(revisions)-1] {
		infos = append(infos, &ReleaseInfo{
			Must:     ReleaseTypeDelete,
			Revision: revision,
		})
	}

	infos = append(infos, &ReleaseInfo{
		Must:                   ReleaseTypeUninstall,
		MustFailOnFailedDeploy: true,
		Release:                lastRel,
		Revision:               lastRevision,
	})

	return infos, nil
}

// releaseRevision is the metadata of a revision, read without the storage.
func releaseRevision(rel *release.Release) release.Revision {
	return release.Revision{
		Name:      rel.Name(),
		Namespace: rel.Namespace(),
		Status:    rel.Status().String(),
		Version:   rel.Version(),
	}
}
