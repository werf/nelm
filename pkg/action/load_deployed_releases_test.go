package action

import (
	"context"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/release"
)

func TestLoadDeployedAndPendingReleases_FetchesWhatIsNotPreloaded(t *testing.T) {
	revisions := []release.Revision{
		newTestDeployedRevision("myrelease", 1, helmreleasestatus.StatusDeployed),
		newTestDeployedRevision("myrelease", 2, helmreleasestatus.StatusDeployed),
	}

	prevRelease, err := newTestReleaseForAction("myrelease", 2, helmreleasestatus.StatusDeployed)
	require.NoError(t, err)

	storage := &fakeRevisionLoader{revisions: revisions}
	rels, err := loadDeployedAndPendingReleases(context.Background(), storage, []*release.LazyRelease{prevRelease}, previousReleaseOptions{})
	require.NoError(t, err)

	require.Len(t, rels, 2)
	assert.Equal(t, []int{1}, storage.gets, "only the revision that was not preloaded is fetched")
	assert.Same(t, prevRelease, rels[1])
}

func TestLoadDeployedAndPendingReleases_IgnoresNilAndIrrelevantPreloaded(t *testing.T) {
	revisions := []release.Revision{
		newTestDeployedRevision("myrelease", 5, helmreleasestatus.StatusDeployed),
	}

	unrelated, err := newTestReleaseForAction("myrelease", 9, helmreleasestatus.StatusDeployed)
	require.NoError(t, err)

	storage := &fakeRevisionLoader{revisions: revisions}
	rels, err := loadDeployedAndPendingReleases(context.Background(), storage, []*release.LazyRelease{nil, unrelated}, previousReleaseOptions{})
	require.NoError(t, err)

	require.Len(t, rels, 1)
	assert.Equal(t, 5, rels[0].Version())
	assert.Equal(t, []int{5}, storage.gets, "a nil or non-matching preloaded body must not satisfy a revision")
}

// Preloading is purely a fetch optimization: the set of revisions handed to BuildReleaseInfos must
// be byte-for-byte the same as when every body is fetched from storage.
func TestLoadDeployedAndPendingReleases_PreloadingDoesNotChangeTheSet(t *testing.T) {
	for name, revisions := range loadDeployedAndPendingReleasesTestCases() {
		t.Run(name, func(t *testing.T) {
			coldStorage := &fakeRevisionLoader{revisions: revisions}
			cold, err := loadDeployedAndPendingReleases(context.Background(), coldStorage, nil, previousReleaseOptions{})
			require.NoError(t, err)

			lastRevision, _ := lo.Last(revisions)
			prevRelease, err := newTestReleaseForAction("myrelease", lastRevision.Version, helmreleasestatus.Status(lastRevision.Status))
			require.NoError(t, err)

			warmStorage := &fakeRevisionLoader{revisions: revisions}
			warm, err := loadDeployedAndPendingReleases(context.Background(), warmStorage, []*release.LazyRelease{prevRelease}, previousReleaseOptions{})
			require.NoError(t, err)

			assert.Equal(t,
				lo.Map(cold, func(r *release.LazyRelease, _ int) int { return r.Version() }),
				lo.Map(warm, func(r *release.LazyRelease, _ int) int { return r.Version() }),
				"preloading must not change which revisions are returned")
		})
	}
}

func TestLoadDeployedAndPendingReleases_ReusesPreloadedBodyInsteadOfFetching(t *testing.T) {
	revisions := []release.Revision{
		newTestDeployedRevision("myrelease", 1, helmreleasestatus.StatusSuperseded),
		newTestDeployedRevision("myrelease", 2, helmreleasestatus.StatusDeployed),
	}

	prevRelease, err := newTestReleaseForAction("myrelease", 2, helmreleasestatus.StatusDeployed)
	require.NoError(t, err)

	storage := &fakeRevisionLoader{revisions: revisions}
	rels, err := loadDeployedAndPendingReleases(context.Background(), storage, []*release.LazyRelease{prevRelease}, previousReleaseOptions{})
	require.NoError(t, err)

	require.Len(t, rels, 1)
	assert.Same(t, prevRelease, rels[0], "the already-loaded accessor must be reused")
	assert.Empty(t, storage.gets, "no revision should be fetched when its body is preloaded")
}

func TestLoadDeployedAndPendingReleases_SkipsUnreadablePreloadedStuckRevision(t *testing.T) {
	revisions := []release.Revision{
		newTestDeployedRevision("myrelease", 1, helmreleasestatus.StatusDeployed),
		newTestDeployedRevision("myrelease", 2, helmreleasestatus.StatusPendingUpgrade),
	}

	storage := &fakeRevisionLoader{revisions: revisions, undecodableSet: map[int]bool{2: true}}
	stuck := release.NewLazyReleaseFromRevision(revisions[1], storage)

	rels, err := loadDeployedAndPendingReleases(context.Background(), storage, []*release.LazyRelease{stuck}, previousReleaseOptions{})
	require.NoError(t, err)

	assert.Equal(t, []int{1}, lo.Map(rels, func(r *release.LazyRelease, _ int) int { return r.Version() }), "a preloaded stuck revision that cannot be read is skipped like any other")
}

func loadDeployedAndPendingReleasesTestCases() map[string][]release.Revision {
	return map[string][]release.Revision{
		"steady state upgrade": {
			newTestDeployedRevision("myrelease", 1, helmreleasestatus.StatusSuperseded),
			newTestDeployedRevision("myrelease", 2, helmreleasestatus.StatusSuperseded),
			newTestDeployedRevision("myrelease", 3, helmreleasestatus.StatusDeployed),
		},
		"last revision superseded": {
			newTestDeployedRevision("myrelease", 1, helmreleasestatus.StatusDeployed),
			newTestDeployedRevision("myrelease", 2, helmreleasestatus.StatusSuperseded),
		},
		"last revision uninstalled": {
			newTestDeployedRevision("myrelease", 1, helmreleasestatus.StatusDeployed),
			newTestDeployedRevision("myrelease", 2, helmreleasestatus.StatusUninstalled),
		},
		"last revision failed": {
			newTestDeployedRevision("myrelease", 1, helmreleasestatus.StatusDeployed),
			newTestDeployedRevision("myrelease", 2, helmreleasestatus.StatusFailed),
		},
		"multiple deployed": {
			newTestDeployedRevision("myrelease", 1, helmreleasestatus.StatusDeployed),
			newTestDeployedRevision("myrelease", 2, helmreleasestatus.StatusDeployed),
		},
		"stuck pending revisions": {
			newTestDeployedRevision("myrelease", 1, helmreleasestatus.StatusDeployed),
			newTestDeployedRevision("myrelease", 2, helmreleasestatus.StatusPendingUpgrade),
			newTestDeployedRevision("myrelease", 3, helmreleasestatus.StatusPendingRollback),
		},
		"no deployed at all": {
			newTestDeployedRevision("myrelease", 1, helmreleasestatus.StatusFailed),
		},
		"empty history": {},
	}
}
