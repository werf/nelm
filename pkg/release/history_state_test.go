package release

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	v2release "github.com/werf/nelm/v2/pkg/helm/intern/release/v2"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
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

				require.NoError(t, h.UpdateReleaseState(ctx, staleTestLifecycleAccessor(t, rel, helmreleasecommon.StatusSuperseded), UpdateReleaseStateOptions{UseStoredPayload: true, KeepDeployedTimestamps: true}))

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

				data, err := h.LoadRevision(ctx, revision, LoadRevisionOptions{Resources: true, Config: true, Archive: true})
				require.NoError(t, err)
				assert.Equal(t, rel.Manifest, data.Resources.Manifest)
				assert.Equal(t, rel.Config, data.Config)
				assert.Equal(t, rel.Info.Notes, data.Resources.Notes)
				assert.Equal(t, rel.Info.Resources, data.ArchiveResources)
			})
		}
	}
}

func TestHistoryStatusUpdateDeployedTimestamps(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, multipart := range []bool{false, true} {
			for _, keep := range []bool{true, false} {
				t.Run(string(kind)+"/"+lo.Ternary(multipart, "multipart", "ordinary")+"/"+lo.Ternary(keep, "keep", "refresh"), func(t *testing.T) {
					ctx := t.Context()
					s := newTestMultipartStorage(t, kind)
					rel := newTestLifecycleRelease(t, multipart)
					require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

					h, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
					require.NoError(t, err)

					started := time.Now()
					err = h.UpdateReleaseState(ctx, staleTestLifecycleAccessor(t, rel, helmreleasecommon.StatusSuperseded), UpdateReleaseStateOptions{UseStoredPayload: true, KeepDeployedTimestamps: keep})
					finished := time.Now()

					require.NoError(t, err)

					data, err := h.LoadRevision(ctx, revisionFromRelease(rel), LoadRevisionOptions{})
					require.NoError(t, err)

					want := revisionStateFromRelease(rel)

					want.Status = helmreleasecommon.StatusSuperseded
					if !keep {
						assert.WithinRange(t, data.State.FirstDeployed, started, finished)
						want.FirstDeployed, want.LastDeployed = data.State.FirstDeployed, data.State.FirstDeployed
					}

					assert.Equal(t, want, data.State)
				})
			}
		}
	}
}

func TestHistoryStatusUpdateRejectsInvalidAccessor(t *testing.T) {
	for _, tc := range []struct {
		name     string
		releaser helmrel.Releaser
	}{
		{name: "v1 without info", releaser: &helmrelease.Release{Name: "app", Namespace: testNamespace, Version: 1}},
		{name: "v2 without info", releaser: &v2release.Release{Name: "app", Namespace: testNamespace, Version: 1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kubeStorageKindSecret)
			require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, "app", 1, helmreleasecommon.StatusDeployed)))

			h, err := BuildHistory(ctx, "app", s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
			require.NoError(t, err)

			rel, err := helmrel.NewAccessor(tc.releaser)
			require.NoError(t, err)
			s.client.ClearActions()

			require.NotPanics(t, func() {
				err = h.UpdateReleaseState(ctx, rel, UpdateReleaseStateOptions{})
			})
			require.Error(t, err)
			assert.Zero(t, countActions(s.client.Actions(), "update"))
			assert.Equal(t, helmreleasecommon.StatusDeployed.String(), historyRevisions(t, h)[0].Status)
		})
	}
}

func TestOrdinaryHistoryStatusUpdateTakesStatusFromAccessor(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			rel := newTestLifecycleRelease(t, false)
			full := multipartTestAccessor(t, rel)
			h, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
			require.NoError(t, err)
			require.NoError(t, h.CreateRelease(ctx, full))
			require.Nil(t, h.snapshot.entry(rel.Version).helmHead.Body)

			head, err := s.backend.get(ctx, testNamespace, storageKey(rel.Name, 1))
			require.NoError(t, err)

			before := storedTestReleaseInfo(t, head, false)
			target, err := full.Copy()
			require.NoError(t, err)
			target.SetStatus(helmreleasecommon.StatusFailed)

			s.client.ClearActions()

			started := time.Now()

			require.NoError(t, h.UpdateReleaseState(ctx, target, UpdateReleaseStateOptions{}))

			finished := time.Now()

			assert.Zero(t, countActions(s.client.Actions(), "get"), "the created release is reused")

			updated, err := s.backend.get(ctx, testNamespace, head.Key)
			require.NoError(t, err)

			got := storedTestReleaseInfo(t, updated, false)
			assert.Equal(t, helmreleasecommon.StatusFailed.String(), updated.Labels[storageLabelStatus])
			assert.Equal(t, helmreleasecommon.StatusFailed, got.Status)
			assert.WithinRange(t, got.FirstDeployed, started, finished)
			assert.True(t, got.LastDeployed.Equal(target.DeployedAt()))
			assert.Equal(t, got.FirstDeployed, got.LastDeployed)
			assert.Equal(t, before.Description, got.Description)
			assert.Equal(t, before.Deleted, got.Deleted)

			s.client.ClearActions()
			target.SetStatus(helmreleasecommon.StatusDeployed)
			require.NoError(t, h.UpdateReleaseState(ctx, target, UpdateReleaseStateOptions{KeepDeployedTimestamps: true}))
			assert.Zero(t, countActions(s.client.Actions(), "get"), "the matching accessor is enough for the next update")
			require.Nil(t, h.snapshot.entry(rel.Version).helmHead.Body)
		})
	}
}

func TestOrdinaryStatusPreservesOpaqueStoredFields(t *testing.T) {
	ctx := t.Context()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rel := newTestLifecycleRelease(t, false)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

	raw := json.RawMessage(`{"exact":9007199254740993}`)
	key := storageKey(rel.Name, rel.Version)
	head, err := s.backend.get(ctx, testNamespace, key)
	require.NoError(t, err)
	editTestHeadBody(t, head, func(body map[string]any) {
		body["extension"] = raw
		info := body["info"].(map[string]any)
		info["extension"] = raw
		info["resources"] = map[string]any{"ConfigMap": []any{raw}}
	})
	require.NoError(t, s.backend.update(ctx, head))

	history, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{})
	require.NoError(t, err)
	require.NoError(t, history.UpdateReleaseState(ctx, staleTestLifecycleAccessor(t, rel, helmreleasecommon.StatusFailed), UpdateReleaseStateOptions{UseStoredPayload: true, KeepDeployedTimestamps: true}))

	head, err = s.backend.get(ctx, testNamespace, key)
	require.NoError(t, err)

	var got struct {
		Extension json.RawMessage
		Info      struct {
			Extension json.RawMessage
			Resources map[string][]json.RawMessage
			Status    string
		}
	}
	require.NoError(t, decodeReleaseBody(head.Body, &got))
	assert.Equal(t, raw, got.Extension)
	assert.Equal(t, raw, got.Info.Extension)
	assert.Equal(t, []json.RawMessage{raw}, got.Info.Resources["ConfigMap"])
	assert.Equal(t, "failed", got.Info.Status)
}
