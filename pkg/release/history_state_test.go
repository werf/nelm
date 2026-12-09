package release

import (
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

func TestHistoryStatusUpdateChangesOnlyTargetStatus(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, multipart := range []bool{false, true} {
			t.Run(string(kind)+"/"+lo.Ternary(multipart, "multipart", "ordinary"), func(t *testing.T) {
				ctx := t.Context()
				s := newTestMultipartStorage(t, kind)
				rel := newTestLifecycleRelease(t, multipart)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

				revision := Revision{Name: rel.Name, Namespace: testNamespace, Version: 1}
				head, err := s.backend.get(ctx, testNamespace, storageKey(rel.Name, 1))
				require.NoError(t, err)

				parts := multipartTestPartIdentities(ctx, t, s.backend, rel.Name, 1)
				before := storedTestReleaseInfo(t, head, multipart)
				summary, err := s.storage.LoadRevisionSummary(ctx, revision)
				require.NoError(t, err)

				h, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
				require.NoError(t, err)
				s.client.ClearActions()
				s.metadataClient.ClearActions()

				require.NoError(t, h.UpdateReleaseState(ctx, revision, helmreleasecommon.StatusSuperseded, UpdateReleaseStateOptions{KeepDeployedTimestamps: true}))

				assert.Equal(t, []string{head.Key}, testGetNames(s.client.Actions()), "one read of the head and none of the parts")
				assert.Empty(t, s.metadataClient.Actions())
				assert.Equal(t, 1, countActions(s.client.Actions(), "update"))

				updated, err := s.backend.get(ctx, testNamespace, head.Key)
				require.NoError(t, err)

				want := before
				want.Status = helmreleasecommon.StatusSuperseded
				assert.Equal(t, want, storedTestReleaseInfo(t, updated, multipart))
				assert.Equal(t, helmreleasecommon.StatusSuperseded.String(), updated.Labels[storageLabelStatus])
				assert.Equal(t, parts, multipartTestPartIdentities(ctx, t, s.backend, rel.Name, 1))

				updatedSummary, err := s.storage.LoadRevisionSummary(ctx, revision)
				require.NoError(t, err)
				assert.Equal(t, summary.Annotations, updatedSummary.Annotations)

				data, err := h.LoadRevision(ctx, revision, LoadRevisionOptions{Resources: true, Archive: true})
				require.NoError(t, err)
				assert.Equal(t, rel.Info.Notes, data.Resources.Notes)
				assert.Equal(t, rel.Info.Resources, data.ArchiveResources)
			})
		}
	}
}

func TestHistoryStatusUpdateDeployedTimestamps(t *testing.T) {
	planned := &ReleaseLifecycle{
		FirstDeployed: time.Date(2024, 2, 3, 4, 5, 6, 0, time.UTC),
		LastDeployed:  time.Date(2024, 3, 4, 5, 6, 7, 0, time.UTC),
		Description:   "planned",
	}

	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, multipart := range []bool{false, true} {
			for _, tc := range []struct {
				name      string
				keep      bool
				lifecycle *ReleaseLifecycle
			}{
				{name: "keep stored", keep: true},
				{name: "refresh stored"},
				{name: "keep planned", keep: true, lifecycle: planned},
				{name: "refresh planned", lifecycle: planned},
			} {
				t.Run(string(kind)+"/"+lo.Ternary(multipart, "multipart", "ordinary")+"/"+tc.name, func(t *testing.T) {
					ctx := t.Context()
					s := newTestMultipartStorage(t, kind)
					rel := newTestLifecycleRelease(t, multipart)
					require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

					h, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
					require.NoError(t, err)

					revision := Revision{Name: rel.Name, Namespace: testNamespace, Version: 1}
					started := time.Now()
					err = h.UpdateReleaseState(ctx, revision, helmreleasecommon.StatusSuperseded, UpdateReleaseStateOptions{KeepDeployedTimestamps: tc.keep, Lifecycle: tc.lifecycle})
					finished := time.Now()

					require.NoError(t, err)

					data, err := h.LoadRevision(ctx, revision, LoadRevisionOptions{})
					require.NoError(t, err)

					want := revisionStateFromRelease(rel)
					if tc.lifecycle != nil {
						want = RevisionState{FirstDeployed: tc.lifecycle.FirstDeployed, LastDeployed: tc.lifecycle.LastDeployed, Deleted: tc.lifecycle.Deleted, Description: tc.lifecycle.Description}
					}

					want.Status = helmreleasecommon.StatusSuperseded
					if !tc.keep {
						assert.WithinRange(t, data.State.FirstDeployed, started, finished)
						want.FirstDeployed, want.LastDeployed = data.State.FirstDeployed, data.State.FirstDeployed
					}

					assert.Equal(t, want, data.State)
				})
			}
		}
	}
}

func TestOrdinaryHistoryStatusUpdateTakesStatusFromTarget(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			rel := newTestLifecycleRelease(t, false)
			full := multipartTestAccessor(t, rel)
			h, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
			require.NoError(t, err)
			require.NoError(t, h.CreateRelease(ctx, full))

			head, err := s.backend.get(ctx, testNamespace, storageKey(rel.Name, 1))
			require.NoError(t, err)

			before := storedTestReleaseInfo(t, head, false)

			s.client.ClearActions()

			require.NoError(t, h.UpdateReleaseState(ctx, revisionFromRelease(rel), helmreleasecommon.StatusFailed, UpdateReleaseStateOptions{FullRelease: full, KeepDeployedTimestamps: true}))
			assert.Zero(t, countActions(s.client.Actions(), "get"), "the observed full release is reused")
			assert.Equal(t, helmreleasecommon.StatusDeployed.String(), full.Status(), "the caller's release is not modified")

			updated, err := s.backend.get(ctx, testNamespace, head.Key)
			require.NoError(t, err)

			want := before
			want.Status = helmreleasecommon.StatusFailed
			assert.Equal(t, helmreleasecommon.StatusFailed.String(), updated.Labels[storageLabelStatus])
			assert.Equal(t, want, storedTestReleaseInfo(t, updated, false))
		})
	}
}
