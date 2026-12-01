package action

import (
	"context"
	"errors"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/release"
)

var _ release.ReleaseStorager = (*countingStorager)(nil)

type countingStorager struct {
	release.ReleaseStorager

	gets      []int
	revisions []release.Revision
}

func (s *countingStorager) Create(ctx context.Context, rls helmrel.Accessor, opts ...release.ReleaseStorageHistoryOptions) error {
	return nil
}

func (s *countingStorager) Delete(ctx context.Context, name string, version int, opts ...release.ReleaseStorageHistoryOptions) error {
	return nil
}

func (s *countingStorager) LoadRevision(ctx context.Context, revision release.Revision, opts release.LoadRevisionOptions) (*release.RevisionData, error) {
	s.gets = append(s.gets, revision.Version)

	return &release.RevisionData{Revision: revision, Published: true, Loaded: opts, Resources: &release.RevisionResources{}, State: release.RevisionState{Status: helmreleasestatus.Status(revision.Status)}}, nil
}

func (s *countingStorager) LatestRevisions(ctx context.Context, opts release.LatestRevisionsOptions) ([]release.Revision, error) {
	return nil, nil
}

func (s *countingStorager) ListLatestSummaries(ctx context.Context, opts release.ListLatestSummariesOptions) ([]release.RevisionSummary, error) {
	return nil, nil
}

func (s *countingStorager) ListRevisionSummaries(ctx context.Context, name string, opts release.ListRevisionSummariesOptions) ([]release.RevisionSummary, error) {
	return nil, nil
}

func (s *countingStorager) LoadRevisionSummary(ctx context.Context, revision release.Revision) (*release.ReleaseSummary, error) {
	return nil, errors.ErrUnsupported
}

func (s *countingStorager) Revisions(ctx context.Context, name string, opts ...release.ReleaseStorageHistoryOptions) ([]release.Revision, error) {
	return s.revisions, nil
}

func (s *countingStorager) Update(ctx context.Context, rls helmrel.Accessor) error {
	return nil
}

func (s *countingStorager) UpdateLabels(ctx context.Context, name string, version int, labels map[string]string) error {
	return nil
}

func TestLoadDeployedAndPendingReleases_FetchesWhatIsNotPreloaded(t *testing.T) {
	revisions := []release.Revision{
		newTestDeployedRevision("myrelease", 1, helmreleasestatus.StatusDeployed),
		newTestDeployedRevision("myrelease", 2, helmreleasestatus.StatusDeployed),
	}

	prevRelease, err := newTestReleaseAccessorForAction("myrelease", 2, helmreleasestatus.StatusDeployed)
	require.NoError(t, err)

	storage := &countingStorager{}
	rels, err := loadDeployedAndPendingReleases(context.Background(), newTestHistory(t, storage, revisions), []helmrel.Accessor{prevRelease}, previousReleaseOptions{})
	require.NoError(t, err)

	require.Len(t, rels, 2)
	assert.Equal(t, []int{1}, storage.gets, "only the revision that was not preloaded is fetched")
	assert.Same(t, prevRelease, rels[1])
}

func TestLoadDeployedAndPendingReleases_IgnoresNilAndIrrelevantPreloaded(t *testing.T) {
	revisions := []release.Revision{
		newTestDeployedRevision("myrelease", 5, helmreleasestatus.StatusDeployed),
	}

	unrelated, err := newTestReleaseAccessorForAction("myrelease", 9, helmreleasestatus.StatusDeployed)
	require.NoError(t, err)

	storage := &countingStorager{}
	rels, err := loadDeployedAndPendingReleases(context.Background(), newTestHistory(t, storage, revisions), []helmrel.Accessor{nil, unrelated}, previousReleaseOptions{})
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
			coldStorage := &countingStorager{}
			cold, err := loadDeployedAndPendingReleases(context.Background(), newTestHistory(t, coldStorage, revisions), nil, previousReleaseOptions{})
			require.NoError(t, err)

			lastRevision, _ := lo.Last(revisions)
			prevRelease, err := newTestReleaseAccessorForAction("myrelease", lastRevision.Version, helmreleasestatus.Status(lastRevision.Status))
			require.NoError(t, err)

			warmStorage := &countingStorager{}
			warm, err := loadDeployedAndPendingReleases(context.Background(), newTestHistory(t, warmStorage, revisions), []helmrel.Accessor{prevRelease}, previousReleaseOptions{})
			require.NoError(t, err)

			assert.Equal(t,
				lo.Map(cold, func(r helmrel.Accessor, _ int) int { return r.Version() }),
				lo.Map(warm, func(r helmrel.Accessor, _ int) int { return r.Version() }),
				"preloading must not change which revisions are returned")
		})
	}
}

func TestLoadDeployedAndPendingReleases_ReusesPreloadedBodyInsteadOfFetching(t *testing.T) {
	revisions := []release.Revision{
		newTestDeployedRevision("myrelease", 1, helmreleasestatus.StatusSuperseded),
		newTestDeployedRevision("myrelease", 2, helmreleasestatus.StatusDeployed),
	}

	prevRelease, err := newTestReleaseAccessorForAction("myrelease", 2, helmreleasestatus.StatusDeployed)
	require.NoError(t, err)

	storage := &countingStorager{}
	rels, err := loadDeployedAndPendingReleases(context.Background(), newTestHistory(t, storage, revisions), []helmrel.Accessor{prevRelease}, previousReleaseOptions{})
	require.NoError(t, err)

	require.Len(t, rels, 1)
	assert.Same(t, prevRelease, rels[0], "the already-loaded accessor must be reused")
	assert.Empty(t, storage.gets, "no revision should be fetched when its body is preloaded")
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

func newTestHistory(t *testing.T, storage *countingStorager, revisions []release.Revision) *release.History {
	t.Helper()

	storage.revisions = revisions

	history, err := release.BuildHistory(context.Background(), "myrelease", storage)
	require.NoError(t, err)

	return history
}
