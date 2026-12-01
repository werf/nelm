package release

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stesting "k8s.io/client-go/testing"

	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

func TestOrdinaryMetadataUpdatePreservesProvenance(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
			obj, err := newStoredObject(testNamespace, rls, storageLabelCreatedAt)
			require.NoError(t, err)
			delete(obj.Annotations, storageAnnotationReleaseVersion)
			require.NoError(t, s.backend.create(ctx, obj))

			state := revisionStateFromRelease(rls)
			state.Status = helmreleasecommon.StatusSuperseded
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}, state, UpdateRevisionStateOptions{}))
			head, err := s.backend.get(ctx, testNamespace, obj.Key)
			require.NoError(t, err)
			assert.NotContains(t, head.Annotations, storageAnnotationReleaseVersion)
			assert.Equal(t, "superseded", head.Labels[storageLabelStatus])
		})
	}
}

func TestOrdinaryStateUpdatePromotesWithoutReclassifying(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			payload := rls.Config["large"].(string)
			rls.Config["large"] = payload[:900000]
			ordinary, err := newStoredObject(testNamespace, rls, storageLabelCreatedAt)
			require.NoError(t, err)
			require.Less(t, len(ordinary.Body), multipartObjectLimit)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			rls.Info.Description = payload[900000:1150000]
			grown, err := newStoredObject(testNamespace, rls, storageLabelModifiedAt)
			require.NoError(t, err)
			require.Greater(t, len(grown.Body), multipartObjectLimit)
			s.client.ClearActions()

			revision := Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, revision, revisionStateFromRelease(rls), UpdateRevisionStateOptions{}))

			stateReads := 0
			for _, action := range s.client.Actions() {
				if action.GetVerb() == "get" && action.(k8stesting.GetAction).GetName() == multipartStateName(rls.Name, 1) {
					stateReads++
				}
			}

			assert.Zero(t, stateReads)

			data, err := s.storage.LoadRevision(ctx, revision, LoadRevisionOptions{Config: true})
			require.NoError(t, err)
			assert.True(t, data.Multipart)
			assert.Equal(t, rls.Info.Description, data.State.Description)
			assert.Equal(t, rls.Config, data.Config)
		})
	}
}

func TestOrdinaryStateUpdateReusesReadObjects(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
			rls.Manifest = "saved manifest"
			rls.Config = map[string]any{"saved": "value"}
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			s.client.ClearActions()

			state := revisionStateFromRelease(rls)
			state.Status = helmreleasecommon.StatusFailed
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}, state, UpdateRevisionStateOptions{}))

			var stateReads, headReads int
			for _, action := range s.client.Actions() {
				if action.GetVerb() != "get" {
					continue
				}

				switch action.(k8stesting.GetAction).GetName() {
				case multipartStateName(rls.Name, 1):
					stateReads++
				case storageKey(rls.Name, 1):
					headReads++
				default:
					t.Fatalf("unexpected body read: %v", action)
				}
			}

			assert.Zero(t, stateReads)
			assert.Equal(t, 1, headReads)
			assert.Equal(t, 1, countActions(s.client.Actions(), "update"))
			full, err := getTestRelease(ctx, s.storage, rls.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, helmreleasecommon.StatusFailed.String(), full.Status())
			assert.Equal(t, rls.Manifest, full.Manifest())
			assert.Equal(t, rls.Config, full.Config())
		})
	}
}

func TestOrdinaryHistoryDoesNotReusePayloadRewrittenOnUpdate(t *testing.T) {
	ctx := t.Context()
	s := newTestMultipartStorage(t, kubeStorageKindConfigMap)
	rel := newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
	rel.Manifest = "original"
	full := multipartTestAccessor(t, rel)
	history, err := BuildHistory(ctx, rel.Name, s.storage)
	require.NoError(t, err)
	require.NoError(t, history.CreateRelease(ctx, full))
	revision := history.Revisions()[0]

	s.client.PrependReactor("update", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
		object := action.(k8stesting.UpdateAction).GetObject().(*corev1.ConfigMap)
		admitted, err := decodeRelease([]byte(object.Data[kubeStorageDataKey]))
		require.NoError(t, err)

		admitted.Manifest = "server rewrite"
		body, err := encodeRelease(admitted)
		require.NoError(t, err)

		object.Data[kubeStorageDataKey] = string(body)

		return false, nil, nil
	})

	opts := UpdateReleaseStateOptions{FullRelease: full}
	require.NoError(t, history.UpdateReleaseState(ctx, revision, RevisionState{Status: helmreleasecommon.StatusFailed}, opts))

	s.client.ReactionChain = s.client.ReactionChain[1:]
	_, err = history.LoadRevision(ctx, revision, LoadRevisionOptions{})
	require.NoError(t, err)
	require.NoError(t, history.UpdateReleaseState(ctx, revision, RevisionState{Status: helmreleasecommon.StatusSuperseded}, opts))
	stored, err := getTestRelease(ctx, s.storage, rel.Name, 1)
	require.NoError(t, err)
	assert.Equal(t, "server rewrite", stored.Manifest())
}

func TestRevisionMetadataPublicationPartialCompletion(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, operation := range []string{"state", "labels"} {
			t.Run(string(kind)+"/"+operation, func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)
				rls := multipartTestRelease(t, 1)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
				revision := Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}
				before, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
				require.NoError(t, err)

				mutate := func() error {
					switch operation {
					case "state":
						state := revisionStateFromRelease(rls)
						state.Status = helmreleasecommon.StatusFailed

						return updateTestRevisionState(ctx, t, s.storage, revision, state, UpdateRevisionStateOptions{})
					case "labels":
						return s.storage.UpdateLabels(ctx, rls.Name, 1, map[string]string{"team": "new"})
					default:
						panic(operation)
					}
				}

				s.client.PrependReactor("update", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
					obj := multipartActionObject(t, kind, action)
					if obj.DataKey == kubeStorageDataKey {
						return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: s.backend.gvr().Resource}, obj.Key, errors.New("injected"))
					}

					return false, nil, nil
				})
				s.client.ClearActions()
				require.ErrorContains(t, mutate(), "was saved")

				for _, action := range s.client.Actions() {
					if action.GetVerb() == "get" {
						assert.NotContains(t, action.(k8stesting.GetAction).GetName(), ".part-")
					}
				}

				data, err := s.storage.LoadRevision(ctx, revision, LoadRevisionOptions{})
				require.NoError(t, err)

				switch operation {
				case "state":
					assert.Equal(t, helmreleasecommon.StatusFailed, data.State.Status)
				case "labels":
					assert.Equal(t, "new", data.Labels["team"])
				}

				head, err := s.backend.get(ctx, testNamespace, before.Key)
				require.NoError(t, err)
				assert.Equal(t, before.Body, head.Body)
				assert.Equal(t, before.Labels, head.Labels)
				assert.Equal(t, before.Annotations, head.Annotations)

				s.client.ReactionChain = s.client.ReactionChain[1:]

				require.NoError(t, mutate())

				head, err = s.backend.get(ctx, testNamespace, before.Key)
				require.NoError(t, err)

				switch operation {
				case "state":
					decoded, err := decodeStoredObject(head)
					require.NoError(t, err)
					assert.Equal(t, helmreleasecommon.StatusFailed, decoded.Info.Status)
				case "labels":
					assert.Equal(t, "new", head.Labels["team"])
				}
			})
		}
	}
}

func TestRevisionMetadataRejectsNamespaceMismatch(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
	s.client.ClearActions()

	revision := Revision{Name: rls.Name, Namespace: "another-namespace", Version: 1}
	state := revisionStateFromRelease(rls)
	state.Status = helmreleasecommon.StatusFailed
	require.Error(t, updateTestRevisionState(ctx, t, s.storage, revision, state, UpdateRevisionStateOptions{}))
	assert.Empty(t, s.client.Actions())
}
