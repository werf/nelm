package release

import (
	"errors"
	"fmt"
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	k8stesting "k8s.io/client-go/testing"

	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

func TestReleaseStorage_StateUpdateRefreshesKubeModifiedAt(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, format := range []string{"ordinary", "multipart"} {
			t.Run(string(kind)+"/"+format, func(t *testing.T) {
				ctx := t.Context()
				s := newTestMultipartStorage(t, kind)

				rls := newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
				if format == "multipart" {
					rls = multipartTestRelease(t, 1)
				}

				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
				key := storageKey(rls.Name, 1)
				rewriteTestHeadLabels(t, s, key, func(labels map[string]string) { labels[storageLabelModifiedAt] = "100" })

				state := revisionStateFromRelease(rls)
				state.Status = helmreleasecommon.StatusFailed
				require.NoError(t, updateTestRevisionState(ctx, t, s.storage, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}, state, updateRevisionStateOptions{}))

				head, err := s.backend.get(ctx, testNamespace, key)
				require.NoError(t, err)
				assert.NotEmpty(t, head.Labels[storageLabelModifiedAt])
				assert.NotEqual(t, "100", head.Labels[storageLabelModifiedAt])
			})
		}
	}
}

func TestReleaseStorage_UpdateLabelsPatchesOnlyKubeHeadLabels(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, format := range []string{"ordinary", "inherited", "multipart"} {
			for _, modifiedAt := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%s/modifiedAt=%t", kind, format, modifiedAt), func(t *testing.T) {
					ctx := t.Context()
					s := newTestMultipartStorage(t, kind)

					rls := newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
					if format == "multipart" {
						rls = multipartTestRelease(t, 1)
					}

					rls.Labels = map[string]string{"team": "old", "keep": "yes"}
					rls.Info.Annotations = map[string]string{"external": "preserve"}

					if format == "inherited" {
						obj := newTestStoredObject(t, rls)
						obj.Labels[multipartRoleLabel] = multipartHeadRole
						delete(obj.Annotations, storageAnnotationReleaseVersion)
						require.NoError(t, s.backend.create(ctx, obj))
					} else {
						require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
					}

					key := storageKey(rls.Name, 1)
					rewriteTestHeadLabels(t, s, key, func(labels map[string]string) {
						if modifiedAt {
							labels[storageLabelModifiedAt] = "100"
						} else {
							delete(labels, storageLabelModifiedAt)
						}
					})

					before, err := s.backend.get(ctx, testNamespace, key)
					require.NoError(t, err)

					parts := multipartTestPartIdentities(ctx, t, s.backend, rls.Name, 1)
					assert.Equal(t, format == "multipart", len(parts) > 0)
					s.client.ClearActions()
					s.metadataClient.ClearActions()

					require.NoError(t, s.storage.UpdateLabels(ctx, rls.Name, 1, map[string]string{
						"team":                 "new",
						"added":                "yes",
						storageLabelCreatedAt:  "1",
						storageLabelModifiedAt: "1",
						storageLabelName:       "other",
						storageLabelOwner:      "other",
						storageLabelStatus:     "failed",
						storageLabelVersion:    "2",
					}))

					require.Len(t, s.client.Actions(), 1)
					get := s.client.Actions()[0]
					require.Equal(t, "get", get.GetVerb())
					assert.Equal(t, key, get.(k8stesting.GetAction).GetName())

					actions := s.metadataClient.Actions()
					if format == "inherited" {
						require.Len(t, actions, 2)
						require.Equal(t, "list", actions[0].GetVerb())
						actions = actions[1:]
					}

					require.Len(t, actions, 1)
					require.Equal(t, "patch", actions[0].GetVerb())
					patch := actions[0].(k8stesting.PatchAction)
					assert.Equal(t, key, patch.GetName())
					assert.Equal(t, types.MergePatchType, patch.GetPatchType())
					assert.JSONEq(t, fmt.Sprintf(`{"metadata":{"resourceVersion":%q,"labels":{"team":"new","added":"yes"}}}`, before.ResourceVersion), string(patch.GetPatch()))

					after, err := s.backend.get(ctx, testNamespace, key)
					require.NoError(t, err)

					wantLabels := maps.Clone(before.Labels)
					wantLabels["team"], wantLabels["added"] = "new", "yes"
					assert.Equal(t, wantLabels, after.Labels)
					assert.Equal(t, before.Body, after.Body)
					assert.Equal(t, before.Annotations, after.Annotations)
					assert.Equal(t, parts, multipartTestPartIdentities(ctx, t, s.backend, rls.Name, 1))
				})
			}
		}
	}
}

func TestReleaseStorage_UpdateLabelsRejectsUnpatchableKubeHead(t *testing.T) {
	for _, test := range []struct {
		name    string
		setup   func(t *testing.T, s *testKubeStorage) (name string, version int)
		labels  map[string]string
		err     error
		message string
		onlyGet bool
	}{
		{name: "missing revision", setup: func(t *testing.T, s *testKubeStorage) (string, int) {
			return "app", 1
		}, err: ErrReleaseNotFound, onlyGet: true},
		{name: "missing release data", setup: func(t *testing.T, s *testKubeStorage) (string, int) {
			obj := newTestStoredObject(t, newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed))
			obj.DataKey = "other"
			require.NoError(t, s.backend.create(t.Context(), obj))

			return "app", 1
		}, err: ErrReleaseUndecodable, onlyGet: true},
		{name: "copied multipart head", setup: func(t *testing.T, s *testKubeStorage) (string, int) {
			require.NoError(t, createTestRevision(t.Context(), t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, 1))))
			putTestCopiedMultipartHead(t, s, "multipart", 1, 2)

			return "multipart", 2
		}, err: ErrReleaseUndecodable},
		{name: "copied ordinary body", setup: func(t *testing.T, s *testKubeStorage) (string, int) {
			obj := newTestStoredObject(t, newTestReleaseWithStatus("app", 2, helmreleasecommon.StatusDeployed))
			editTestHeadBody(t, obj, func(body map[string]any) { body["version"] = 1 })
			require.NoError(t, s.backend.create(t.Context(), obj))

			return "app", 2
		}, err: ErrReleaseUndecodable},
		{name: "undecodable head", setup: func(t *testing.T, s *testKubeStorage) (string, int) {
			require.NoError(t, s.backend.create(t.Context(), newUndecodableTestStoredObject(t, testNamespace, "app", 1, helmreleasecommon.StatusDeployed)))

			return "app", 1
		}, err: ErrReleaseUndecodable},
		{name: "ordinary head marked as multipart with parts", setup: func(t *testing.T, s *testKubeStorage) (string, int) {
			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(t.Context(), t, s.storage, multipartTestAccessor(t, rls)))
			head, err := s.backend.get(t.Context(), testNamespace, storageKey(rls.Name, 1))
			require.NoError(t, err)

			replacement, err := newStoredObject(testNamespace, newTestReleaseWithStatus(rls.Name, 1, helmreleasecommon.StatusDeployed), storageLabelModifiedAt)
			require.NoError(t, err)

			replacement.Labels[multipartRoleLabel] = multipartHeadRole
			replacement.UID, replacement.ResourceVersion = head.UID, head.ResourceVersion
			require.NoError(t, s.backend.update(t.Context(), replacement))

			return rls.Name, 1
		}, err: ErrReleaseUndecodable},
		{name: "foreign owner", setup: func(t *testing.T, s *testKubeStorage) (string, int) {
			obj := newTestStoredObject(t, newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed))
			obj.Labels[storageLabelOwner] = "someone-else"
			require.NoError(t, s.backend.create(t.Context(), obj))

			return "app", 1
		}, err: ErrReleaseUndecodable},
		{name: "invalid label value", labels: map[string]string{"team": "not a label value"}, message: "Invalid value"},
		{name: "reserved role label", labels: map[string]string{multipartRoleLabel: multipartHeadRole}, message: "conflicts with multipart storage metadata"},
		{name: "reserved group label", labels: map[string]string{multipartGroupLabel: "config"}, message: "conflicts with multipart storage metadata"},
		{name: "reserved placeholder label", labels: map[string]string{multipartPlaceholderLabel: "1.attempt"}, message: "conflicts with multipart storage metadata"},
	} {
		for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
			t.Run(string(kind)+"/"+test.name, func(t *testing.T) {
				ctx := t.Context()
				s := newTestMultipartStorage(t, kind)

				name, version := "app", 1
				if test.setup == nil {
					require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(name, version, helmreleasecommon.StatusDeployed))))
				} else {
					name, version = test.setup(t, s)
				}

				s.client.ClearActions()
				s.metadataClient.ClearActions()

				labels := test.labels
				if labels == nil {
					labels = map[string]string{"team": "new"}
				}

				err := s.storage.UpdateLabels(ctx, name, version, labels)
				require.Error(t, err)

				if test.err != nil {
					require.ErrorIs(t, err, test.err)
				}

				if test.message != "" {
					require.ErrorContains(t, err, test.message)
				}

				if test.onlyGet {
					assert.Len(t, s.client.Actions(), 1)
					assert.Equal(t, 1, countActions(s.client.Actions(), "get"))
				}

				assert.Zero(t, countActions(s.metadataClient.Actions(), "patch"))
				assert.Zero(t, countActions(s.client.Actions(), "create")+countActions(s.client.Actions(), "update")+countActions(s.client.Actions(), "delete"))
			})
		}
	}
}

func TestReleaseStorage_UpdateLabelsReturnsPatchConflict(t *testing.T) {
	ctx := t.Context()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed))))
	s.metadataClient.PrependReactor("patch", s.backend.gvr().Resource, func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewConflict(s.backend.gvr().GroupResource(), storageKey("app", 1), errors.New("injected"))
	})
	s.client.ClearActions()
	s.metadataClient.ClearActions()

	err := s.storage.UpdateLabels(ctx, "app", 1, map[string]string{"team": "new"})
	require.Error(t, err)
	assert.True(t, apierrors.IsConflict(err), err)
	assert.Equal(t, 1, countActions(s.metadataClient.Actions(), "patch"), "a conflicting patch is not retried")
	assert.Zero(t, countActions(s.client.Actions(), "update"))
}
