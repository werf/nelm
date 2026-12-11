package action

import (
	"context"
	"fmt"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/release"
)

func TestLoadDeployedAndPendingReleases_KeepsOnlyDeployedAndPendingStatuses(t *testing.T) {
	ctx := context.Background()

	storage := &fakeRevisionLoader{
		revisions: []release.Revision{
			newTestDeployedRevision("myrelease", 1, helmreleasestatus.StatusSuperseded),
			newTestDeployedRevision("myrelease", 2, helmreleasestatus.StatusPendingInstall),
			newTestDeployedRevision("myrelease", 3, helmreleasestatus.StatusFailed),
			newTestDeployedRevision("myrelease", 4, helmreleasestatus.StatusPendingUpgrade),
			newTestDeployedRevision("myrelease", 5, helmreleasestatus.StatusUninstalled),
			newTestDeployedRevision("myrelease", 6, helmreleasestatus.StatusPendingRollback),
			newTestDeployedRevision("myrelease", 7, helmreleasestatus.StatusDeployed),
		},
	}

	rels, err := loadDeployedAndPendingReleases(ctx, storage, nil, previousReleaseOptions{})
	require.NoError(t, err)

	assert.Equal(t, []int{2, 4, 6, 7}, lo.Map(rels, func(r *release.LazyRelease, _ int) int { return r.Version() }))
}

func TestLoadDeployedAndPendingReleases_PropagatesOtherErrors(t *testing.T) {
	ctx := context.Background()

	storage := &fakeRevisionLoader{
		getErr: assert.AnError,
		revisions: []release.Revision{
			newTestDeployedRevision("myrelease", 1, helmreleasestatus.StatusDeployed),
		},
	}

	_, err := loadDeployedAndPendingReleases(ctx, storage, nil, previousReleaseOptions{})
	require.Error(t, err)
	assert.ErrorIs(t, err, assert.AnError)
}

func TestLoadDeployedAndPendingReleases_PropagatesRevisionsError(t *testing.T) {
	ctx := context.Background()

	storage := &fakeRevisionLoader{
		revisionsErr: assert.AnError,
		revisions: []release.Revision{
			newTestDeployedRevision("myrelease", 1, helmreleasestatus.StatusDeployed),
		},
	}

	_, err := loadDeployedAndPendingReleases(ctx, storage, nil, previousReleaseOptions{})
	require.ErrorIs(t, err, assert.AnError)
	assert.Empty(t, storage.gets)
}

func TestLoadDeployedAndPendingReleases_SkipsPrunedRevision(t *testing.T) {
	ctx := context.Background()

	storage := &fakeRevisionLoader{
		prunedSet: map[int]bool{1: true},
		revisions: []release.Revision{
			newTestDeployedRevision("myrelease", 1, helmreleasestatus.StatusDeployed),
			newTestDeployedRevision("myrelease", 2, helmreleasestatus.StatusDeployed),
		},
	}

	rels, err := loadDeployedAndPendingReleases(ctx, storage, nil, previousReleaseOptions{skipPruned: true})
	require.NoError(t, err)

	require.Len(t, rels, 1)
	assert.Equal(t, 2, rels[0].Version())

	_, err = loadDeployedAndPendingReleases(ctx, storage, nil, previousReleaseOptions{})
	require.ErrorIs(t, err, release.ErrReleaseNotFound, "the strict loader does not tolerate a vanished revision")
}

func TestLoadDeployedAndPendingReleases_SkipsUnreadablePendingRevision(t *testing.T) {
	ctx := context.Background()

	storage := &fakeRevisionLoader{
		prunedSet: map[int]bool{2: true},
		revisions: []release.Revision{
			newTestDeployedRevision("myrelease", 1, helmreleasestatus.StatusDeployed),
			newTestDeployedRevision("myrelease", 2, helmreleasestatus.StatusPendingUpgrade),
			newTestDeployedRevision("myrelease", 3, helmreleasestatus.StatusPendingUpgrade),
		},
		undecodableSet: map[int]bool{3: true},
	}

	rels, err := loadDeployedAndPendingReleases(ctx, storage, nil, previousReleaseOptions{})
	require.NoError(t, err, "a stuck pending revision that cannot be read must not block the deploy")
	assert.Equal(t, []int{1}, lo.Map(rels, func(r *release.LazyRelease, _ int) int { return r.Version() }))

	rels, err = loadDeployedAndPendingReleases(ctx, storage, nil, previousReleaseOptions{skipPruned: true})
	require.NoError(t, err)
	assert.Equal(t, []int{1}, lo.Map(rels, func(r *release.LazyRelease, _ int) int { return r.Version() }))
}

func TestLoadDeployedAndPendingReleases_UndecodableRevisionIsAnError(t *testing.T) {
	ctx := context.Background()

	storage := &fakeRevisionLoader{
		revisions: []release.Revision{
			newTestDeployedRevision("myrelease", 1, helmreleasestatus.StatusDeployed),
			newTestDeployedRevision("myrelease", 2, helmreleasestatus.StatusDeployed),
		},
		undecodableSet: map[int]bool{1: true},
	}

	_, err := loadDeployedAndPendingReleases(ctx, storage, nil, previousReleaseOptions{})
	require.ErrorIs(t, err, release.ErrReleaseUndecodable, "a deployed revision that cannot be read must fail, not be silently left deployed")

	_, err = loadDeployedAndPendingReleases(ctx, storage, nil, previousReleaseOptions{skipPruned: true})
	require.ErrorIs(t, err, release.ErrReleaseUndecodable, "the pruned-tolerant loader skips only revisions that no longer exist")
}

func newTestDeployedRevision(name string, version int, status helmreleasestatus.Status) release.Revision {
	return release.Revision{
		Name:      name,
		Namespace: "mynamespace",
		Status:    status.String(),
		Version:   version,
	}
}

func newTestReleaseForAction(name string, version int, status helmreleasestatus.Status) (*release.LazyRelease, error) {
	acc, err := helmrel.NewAccessor(&helmrelease.Release{
		Name:      name,
		Namespace: "mynamespace",
		Version:   version,
		Info:      &helmrelease.Info{Status: status},
	})
	if err != nil {
		return nil, fmt.Errorf("new release accessor: %w", err)
	}

	return release.NewLazyRelease(acc), nil
}
