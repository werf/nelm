package release

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stesting "k8s.io/client-go/testing"

	helmchart "github.com/werf/nelm/v2/pkg/helm/pkg/chart"
	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	chartv2 "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func TestMultipartAuthoritativeSelectorAndSummary(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindConfigMap)
	rls := multipartTestRelease(t, 1)
	rls.Labels = map[string]string{"team": "a"}
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
	head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
	require.NoError(t, err)

	head.Labels["team"], head.Labels["status"] = "wrong", "uninstalling"
	require.NoError(t, s.backend.update(ctx, head))

	ordinary := newTestReleaseWithStatus(rls.Name, 2, helmreleasecommon.StatusDeployed)
	ordinary.Labels = map[string]string{"team": "b", multipartRoleLabel: "part"}
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, ordinary)))
	require.NoError(t, s.storage.Update(ctx, multipartTestAccessor(t, ordinary)))
	s.client.ClearActions()
	latest, err := s.storage.LatestRevisions(ctx, LatestRevisionsOptions{LabelSelector: "team=a,status=deployed"})
	require.NoError(t, err)
	require.Len(t, latest, 1)
	assert.Equal(t, 1, latest[0].Version)

	summaries, err := s.storage.ListRevisionSummaries(ctx, rls.Name, ListRevisionSummariesOptions{})
	require.NoError(t, err)
	require.Len(t, summaries, 2)

	for _, action := range s.client.Actions() {
		if action.GetVerb() == "get" {
			assert.NotContains(t, action.(k8stesting.GetAction).GetName(), ".part-")
		}
	}
}

func TestMultipartDeletionCheckpointsSurviveRestart(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, point := range []string{"target", "deleted", "advance"} {
			t.Run(string(kind)+"/"+point, func(t *testing.T) {
				ctx := context.Background()
				s := newTestMultipartStorage(t, kind)
				rls := multipartTestRelease(t, 1)
				require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))

				var intercepted bool
				s.client.PrependReactor("*", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
					if action.GetVerb() == "delete" && point != "advance" {
						deletion := action.(k8stesting.DeleteAction)
						if deletion.GetName() == multipartStateName(rls.Name, 1) {
							return false, nil, nil
						}

						if point == "deleted" && !intercepted {
							require.NoError(t, s.client.Tracker().Delete(s.backend.gvr(), testNamespace, deletion.GetName()))

							intercepted = true
						}

						return true, nil, apierrors.NewTimeoutError("crash at deletion checkpoint", 1)
					}

					if action.GetVerb() == "update" && (point == "advance" || point == "deleted") {
						obj := multipartActionObject(t, kind, action)
						if obj.DataKey != multipartStateKey {
							return false, nil, nil
						}

						var stored multipartState
						require.NoError(t, json.Unmarshal(obj.Body, &stored))

						if stored.Deletion != nil && stored.Deletion.Target == nil && stored.Deletion.Cursor != "" {
							return true, nil, apierrors.NewTimeoutError("cursor checkpoint outcome unknown", 1)
						}
					}

					return false, nil, nil
				})
				err := s.storage.Delete(ctx, rls.Name, 1)
				require.Error(t, err)

				s.client.ReactionChain = s.client.ReactionChain[1:]
				restart := newReleaseStorage(testNamespace, newKubeStorageBackend(kind, s.client, s.metadataClient), 0)
				require.NoError(t, restart.Delete(ctx, rls.Name, 1))
				_, err = s.backend.get(ctx, testNamespace, multipartStateName(rls.Name, 1))
				require.ErrorIs(t, err, ErrReleaseNotFound)
			})
		}
	}
}

func TestMultipartDeletionHeadVersionRefresh(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, change := range []string{"finalized", "reservation", "checkpoint timeout", "repeated RV", "new UID", "real manifest", "wrong identity", "missing namespace", "missing info", "wrong origin", "unreadable", "unknown phase", "part"} {
			t.Run(string(kind)+"/"+change, func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)
				rls := multipartTestRelease(t, 1)
				require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))

				key := storageKey(rls.Name, 1)
				if change == "part" {
					_, state, err := s.backend.readMultipartState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1})
					require.NoError(t, err)

					key = multipartPartName(state, "archive", state.Groups["archive"].Generation, 0)
				}

				s.client.PrependReactor("delete", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
					if action.(k8stesting.DeleteAction).GetName() == key {
						return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: s.backend.gvr().Resource}, key, errors.New("crash after target checkpoint"))
					}

					return false, nil, nil
				})
				require.Error(t, s.storage.Delete(ctx, rls.Name, 1))
				s.client.ReactionChain = s.client.ReactionChain[1:]
				target, err := s.backend.get(ctx, testNamespace, key)
				require.NoError(t, err)

				if change == "new UID" {
					require.NoError(t, s.backend.delete(ctx, testNamespace, key))

					target.UID, target.ResourceVersion = "", ""
					require.NoError(t, s.backend.create(ctx, target))
				} else {
					if change != "part" {
						decoded, err := decodeStoredObject(target)
						require.NoError(t, err)

						switch change {
						case "reservation":
							decoded.Chart.Metadata.Annotations[multipartHeadPhaseAnnotation] = multipartHeadPhasePreparing
						case "wrong identity":
							decoded.Version++
						case "missing namespace":
							decoded.Namespace = ""
						case "missing info":
							decoded.Info = nil
						case "real manifest":
							decoded.Manifest = rls.Manifest
						case "wrong origin":
							decoded.Chart.Metadata.Annotations[multipartOriginAnnotation] = `{"name":"other","namespace":"test-ns","revision":1}`
						case "unknown phase":
							decoded.Chart.Metadata.Annotations[multipartHeadPhaseAnnotation] = "unknown"
						}

						target.Body, err = encodeRelease(decoded)
						require.NoError(t, err)

						if change == "unreadable" {
							target.Body = []byte("unreadable")
						}
					}

					require.NoError(t, s.backend.update(ctx, target))
				}

				if change == "checkpoint timeout" {
					s.client.PrependReactor("update", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
						object := multipartActionObject(t, kind, action)
						if object.DataKey == multipartStateKey {
							return true, nil, apierrors.NewTimeoutError("checkpoint outcome unknown", 1)
						}

						return false, nil, nil
					})
				}

				if change == "repeated RV" {
					changed := false
					s.client.PrependReactor("delete", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
						deletion := action.(k8stesting.DeleteAction)
						if deletion.GetName() == key && !changed && *deletion.GetDeleteOptions().Preconditions.ResourceVersion == target.ResourceVersion {
							object, err := s.client.Tracker().Get(s.backend.gvr(), testNamespace, key)
							require.NoError(t, err)

							switch head := object.(type) {
							case *corev1.Secret:
								head.ResourceVersion = "late-second-update"
							case *corev1.ConfigMap:
								head.ResourceVersion = "late-second-update"
							}

							require.NoError(t, s.client.Tracker().Update(s.backend.gvr(), object, testNamespace))

							changed = true
						}

						return false, nil, nil
					})
				}

				s.client.ClearActions()
				restarted := newReleaseStorage(testNamespace, newKubeStorageBackend(kind, s.client, s.metadataClient), 0)

				err = restarted.Delete(ctx, rls.Name, 1)
				if change == "checkpoint timeout" {
					require.ErrorContains(t, err, "checkpoint")

					deletes := 0
					for _, action := range s.client.Actions() {
						if action.GetVerb() == "delete" {
							deletes++
						}
					}

					assert.Equal(t, 1, deletes, "unknown checkpoint must not authorize another DELETE")

					s.client.ReactionChain = s.client.ReactionChain[1:]
					restarted = newReleaseStorage(testNamespace, newKubeStorageBackend(kind, s.client, s.metadataClient), 0)
					err = restarted.Delete(ctx, rls.Name, 1)
				}

				if change == "finalized" || change == "reservation" || change == "checkpoint timeout" || change == "repeated RV" {
					require.NoError(t, err)
					_, err = s.backend.get(ctx, testNamespace, multipartStateName(rls.Name, 1))
					require.ErrorIs(t, err, ErrReleaseNotFound)

					return
				}

				require.Error(t, err)
				retained, err := s.backend.get(ctx, testNamespace, key)
				require.NoError(t, err)
				assert.Equal(t, target.UID, retained.UID)

				_, err = s.backend.get(ctx, testNamespace, multipartStateName(rls.Name, 1))
				require.NoError(t, err)
			})
		}
	}
}

func TestMultipartDeletionNeverAdoptsReplacementAcrossRestart(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, checkpoint := range []string{"target", "cursor"} {
			t.Run(string(kind)+"/"+checkpoint, func(t *testing.T) {
				ctx := context.Background()
				s := newTestMultipartStorage(t, kind)
				rls := multipartTestRelease(t, 1)
				require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
				revision := Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}
				obj, state, err := s.backend.readMultipartState(ctx, revision)
				require.NoError(t, err)

				state.Deleting, state.Deletion = true, &multipartDeletion{StateUID: obj.UID}
				obj, err = s.backend.changeMultipartState(ctx, obj, state)
				require.NoError(t, err)
				candidates, err := s.backend.multipartDeletionCandidates(ctx, testNamespace, state)
				require.NoError(t, err)

				original := candidates[0]
				replacement, err := s.backend.get(ctx, testNamespace, original.Key)
				require.NoError(t, err)

				if checkpoint == "target" {
					state.Deletion.Target = &multipartDeleteTarget{
						Name:            original.Key,
						UID:             original.UID,
						ResourceVersion: original.ResourceVersion,
					}
				} else {
					state.Deletion.Cursor = original.Key
				}

				_, err = s.backend.changeMultipartState(ctx, obj, state)
				require.NoError(t, err)
				require.NoError(t, s.backend.deleteMultipartObject(ctx, original))

				replacement.UID, replacement.ResourceVersion = "", ""
				require.NoError(t, s.backend.create(ctx, replacement))
				restart := newReleaseStorage(testNamespace, newKubeStorageBackend(kind, s.client, s.metadataClient), 0)
				require.Error(t, restart.Delete(ctx, rls.Name, 1))
				observed, err := s.backend.get(ctx, testNamespace, replacement.Key)
				require.NoError(t, err)
				assert.Equal(t, replacement.UID, observed.UID)

				_, err = s.backend.get(ctx, testNamespace, multipartStateName(rls.Name, 1))
				require.NoError(t, err)
			})
		}
	}
}

func TestMultipartFinalStateDeleteTimeoutCanResume(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := context.Background()
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
			s.client.PrependReactor("delete", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
				if action.(k8stesting.DeleteAction).GetName() == multipartStateName(rls.Name, 1) {
					return true, nil, apierrors.NewTimeoutError("final state deletion outcome unknown", 1)
				}

				return false, nil, nil
			})
			require.Error(t, s.storage.Delete(ctx, rls.Name, 1))
			obj, state, err := s.backend.readMultipartState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1})
			require.NoError(t, err)
			assert.True(t, state.Deleting)
			assert.Nil(t, state.Deletion.Target)
			assert.Equal(t, storageKey(rls.Name, 1), state.Deletion.Cursor)

			s.client.ReactionChain = s.client.ReactionChain[1:]
			restartBackend := newKubeStorageBackend(kind, s.client, s.metadataClient)
			restart := newReleaseStorage(testNamespace, restartBackend, 0)
			require.NoError(t, restart.Delete(ctx, rls.Name, 1))

			replacement := *obj
			replacement.UID, replacement.ResourceVersion = "", ""
			require.NoError(t, s.backend.create(ctx, &replacement))
			require.Error(t, restartBackend.deleteMultipartObject(ctx, obj))
			observed, err := s.backend.get(ctx, testNamespace, obj.Key)
			require.NoError(t, err)
			assert.Equal(t, replacement.UID, observed.UID)
			require.Error(t, restart.Delete(ctx, rls.Name, 1))
		})
	}
}

func TestMultipartFormatBoundary(t *testing.T) {
	ctx := context.Background()
	payload := make([]byte, 850000)
	_, err := rand.NewChaCha8([32]byte{55}).Read(payload)
	require.NoError(t, err)

	rls := newTestReleaseWithStatus("boundary", 1, helmreleasecommon.StatusDeployed)

	lower, upper := 0, len(payload)
	for lower+1 < upper {
		middle := (lower + upper) / 2
		rls.Config = map[string]any{"payload": base64.StdEncoding.EncodeToString(payload[:middle])}
		encoded, err := newStoredObject(testNamespace, rls, storageLabelCreatedAt)
		require.NoError(t, err)

		if len(encoded.Body) <= multipartObjectLimit {
			lower = middle
		} else {
			upper = middle
		}
	}

	rls.Config = map[string]any{"payload": base64.StdEncoding.EncodeToString(payload[:lower])}
	exact, err := newStoredObject(testNamespace, rls, storageLabelCreatedAt)
	require.NoError(t, err)
	require.Len(t, exact.Body, multipartObjectLimit)

	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls.Version = 1
			rls.Config = map[string]any{"payload": base64.StdEncoding.EncodeToString(payload[:lower])}
			require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
			head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
			require.NoError(t, err)
			assert.Len(t, head.Body, multipartObjectLimit)

			_, _, err = s.backend.readMultipartState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1})
			require.ErrorIs(t, err, ErrReleaseNotFound)

			rls.Version = 2
			rls.Config = map[string]any{"payload": base64.StdEncoding.EncodeToString(payload[:min(lower+16, len(payload))])}
			encoded, err := newStoredObject(testNamespace, rls, storageLabelCreatedAt)
			require.NoError(t, err)
			require.Greater(t, len(encoded.Body), multipartObjectLimit)
			require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
			_, _, err = s.backend.readMultipartState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 2})
			require.NoError(t, err)
			original, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
			require.NoError(t, err)
			assert.Equal(t, head.Body, original.Body)
		})
	}
}

func TestMultipartGCRequiresCompleteMetadataScan(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
	s.client.ClearActions()
	s.metadataClient.PrependReactor("list", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("second metadata page unavailable")
	})
	_, err := s.storage.RecoverRelease(ctx, rls.Name, RecoverReleaseOptions{})
	require.Error(t, err)
	assert.Empty(t, s.client.Actions())
}

func TestMultipartHeadReservationClassification(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
			head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
			require.NoError(t, err)
			reservation, err := newMultipartHeadReservation(head)
			require.NoError(t, err)

			reservation.UID, reservation.ResourceVersion = head.UID, head.ResourceVersion
			require.NoError(t, s.backend.update(ctx, reservation))
			s.client.ClearActions()
			loaded, err := s.storage.GetRelease(ctx, rls.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, rls.Config, loaded.Config())

			for _, action := range s.client.Actions() {
				assert.NotContains(t, []string{"create", "update", "delete"}, action.GetVerb())
			}

			_, err = s.storage.RecoverRelease(ctx, rls.Name, RecoverReleaseOptions{})
			require.NoError(t, err)
			finalized, err := s.backend.get(ctx, testNamespace, head.Key)
			require.NoError(t, err)
			decoded, err := decodeStoredObject(finalized)
			require.NoError(t, err)
			origin, err := multipartStubOrigin(decoded)
			require.NoError(t, err)
			assert.False(t, origin.Reservation)

			reservation.UID, reservation.ResourceVersion = finalized.UID, finalized.ResourceVersion
			require.NoError(t, s.backend.update(ctx, reservation))
			require.NoError(t, s.backend.delete(ctx, testNamespace, multipartStateName(rls.Name, 1)))
			summaries, err := s.storage.ListRevisionSummaries(ctx, rls.Name, ListRevisionSummariesOptions{})
			require.NoError(t, err)
			require.Len(t, summaries, 1)
			assert.True(t, summaries[0].Revision.PayloadAbsent)
			assert.Equal(t, "head-reservation", summaries[0].Revision.StoragePhase)

			_, err = s.storage.GetRelease(ctx, rls.Name, 1)
			require.ErrorIs(t, err, ErrRevisionUnpublished)
			copied, err := decodeStoredObject(reservation)
			require.NoError(t, err)

			copied.Version = 2
			copyObject, err := newStoredObject(testNamespace, copied, storageLabelCreatedAt)
			require.NoError(t, err)
			require.NoError(t, s.backend.create(ctx, copyObject))
			maximum, err := s.storage.RecoverRelease(ctx, rls.Name, RecoverReleaseOptions{})
			require.NoError(t, err)
			assert.Equal(t, 2, maximum)

			_, err = s.backend.get(ctx, testNamespace, head.Key)
			require.ErrorIs(t, err, ErrReleaseNotFound)
			parts, err := s.backend.multipartMetadata(ctx, testNamespace, rls.Name)
			require.NoError(t, err)
			assert.NotEmpty(t, parts, "absence of state must not authorize orphan part deletion")
		})
	}
}

func TestMultipartHeadUnknownReservationMarkerIsConservative(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
	head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
	require.NoError(t, err)
	decoded, err := decodeStoredObject(head)
	require.NoError(t, err)

	decoded.Chart.Metadata.Annotations[multipartHeadPhaseAnnotation] = "unknown"
	head.Body, err = encodeRelease(decoded)
	require.NoError(t, err)
	require.NoError(t, s.backend.update(ctx, head))
	s.client.ClearActions()
	_, err = s.storage.RecoverRelease(ctx, rls.Name, RecoverReleaseOptions{})
	require.ErrorIs(t, err, ErrReleaseUndecodable)

	for _, action := range s.client.Actions() {
		assert.NotContains(t, []string{"create", "update", "delete"}, action.GetVerb())
	}

	loaded, err := s.storage.GetRelease(ctx, rls.Name, 1)
	require.NoError(t, err)
	assert.Equal(t, rls.Config, loaded.Config())
}

func TestMultipartLabelsCannotResurrectDeletingHead(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
	revision := Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}
	obj, state, err := s.backend.readMultipartState(ctx, revision)
	require.NoError(t, err)

	state.Deleting, state.Deletion = true, &multipartDeletion{StateUID: obj.UID, Cursor: storageKey(rls.Name, 1)}
	_, err = s.backend.changeMultipartState(ctx, obj, state)
	require.NoError(t, err)
	require.NoError(t, s.backend.delete(ctx, testNamespace, storageKey(rls.Name, 1)))
	s.client.ClearActions()
	require.ErrorIs(t, s.storage.UpdateLabels(ctx, rls.Name, 1, map[string]string{"user": "new"}), ErrRevisionDeleting)

	for _, action := range s.client.Actions() {
		assert.NotContains(t, []string{"create", "update"}, action.GetVerb())
	}
}

func TestMultipartMetadataPartialCompletionAndRepair(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
	s.client.PrependReactor("update", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		obj := multipartActionObject(t, kubeStorageKindSecret, action)
		if obj.DataKey == kubeStorageDataKey {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, obj.Key, errors.New("injected"))
		}

		return false, nil, nil
	})
	require.ErrorContains(t, s.storage.UpdateLabels(ctx, rls.Name, 1, map[string]string{"team": "new"}), "was saved")
	data, err := s.storage.LoadRevisionData(ctx, Revision{
		Name:      rls.Name,
		Namespace: testNamespace,
		Version:   1,
	}, LoadRevisionDataOptions{})
	require.NoError(t, err)
	assert.Equal(t, "new", data.Labels["team"])

	s.client.ReactionChain = s.client.ReactionChain[1:]
	_, err = s.storage.RecoverRelease(ctx, rls.Name, RecoverReleaseOptions{})
	require.NoError(t, err)
	head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
	require.NoError(t, err)
	assert.Equal(t, "new", head.Labels["team"])
}

func TestMultipartMissingPublishedPartNeverFallsBack(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusDeployed)
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
	predecessor, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
	require.NoError(t, err)
	rls = multipartTestRelease(t, 1)
	require.NoError(t, s.storage.Update(ctx, multipartTestAccessor(t, rls)))
	head, err := s.backend.get(ctx, testNamespace, predecessor.Key)
	require.NoError(t, err)

	predecessor.UID, predecessor.ResourceVersion = head.UID, head.ResourceVersion
	require.NoError(t, s.backend.update(ctx, predecessor))
	_, state, err := s.backend.readMultipartState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1})
	require.NoError(t, err)

	descriptor := state.Groups["config"]
	require.NoError(t, s.backend.delete(ctx, testNamespace, multipartPartName(state, "config", descriptor.Generation, 0)))
	_, err = s.storage.GetRelease(ctx, rls.Name, 1)
	require.ErrorIs(t, err, ErrReleaseUndecodable)
}

func TestMultipartMutationDiagnosesHistoricalLostState(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := context.Background()
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			rls.Info.Status = helmreleasecommon.StatusSuperseded
			require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
			require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 2, helmreleasecommon.StatusDeployed))))
			require.NoError(t, s.backend.delete(ctx, testNamespace, multipartStateName(rls.Name, 1)))
			s.client.ClearActions()
			require.ErrorIs(t, s.storage.Create(ctx, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 3, helmreleasecommon.StatusDeployed))), ErrReleaseUndecodable)

			for _, action := range s.client.Actions() {
				assert.NotContains(t, []string{"create", "update", "delete"}, action.GetVerb())
			}
		})
	}
}

func TestMultipartOriginAnnotationAloneDoesNotAuthorizeOverwrite(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
	head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
	require.NoError(t, err)
	trueRelease, err := decodeStoredObject(head)
	require.NoError(t, err)

	trueRelease.Manifest = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: real-new-release\n"
	trueRelease.Config = map[string]any{"real": true}
	replacement, err := newStoredObject(testNamespace, trueRelease, storageLabelModifiedAt)
	require.NoError(t, err)

	replacement.UID, replacement.ResourceVersion = head.UID, head.ResourceVersion
	require.NoError(t, s.backend.update(ctx, replacement))
	_, err = s.storage.RecoverRelease(ctx, rls.Name, RecoverReleaseOptions{})
	require.ErrorContains(t, err, "conflicting real Helm release")
	observed, err := s.backend.get(ctx, testNamespace, head.Key)
	require.NoError(t, err)
	assert.Equal(t, replacement.Body, observed.Body)
}

func TestMultipartOversizedHeadIsRejectedBeforeReservation(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			rls.Info.Description = rls.Config["large"].(string)[:multipartObjectLimit-2000]
			err := s.storage.Create(ctx, multipartTestAccessor(t, rls))
			require.ErrorContains(t, err, "exceeding")
			require.ErrorContains(t, err, storageKey(rls.Name, 1))

			for _, action := range s.client.Actions() {
				assert.NotContains(t, []string{"create", "update", "delete"}, action.GetVerb())
			}
		})
	}
}

func TestMultipartOversizedStateAndReservedLabelsAreNotPublished(t *testing.T) {
	for _, oversized := range []bool{false, true} {
		t.Run(fmt.Sprint(oversized), func(t *testing.T) {
			ctx := context.Background()
			s := newTestMultipartStorage(t, kubeStorageKindSecret)

			rls := multipartTestRelease(t, 1)
			if oversized {
				rls.Info.Description = strings.Repeat("x", multipartObjectLimit)
			} else {
				rls.Labels = map[string]string{multipartRoleLabel: "user"}
			}

			require.Error(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))

			for _, action := range s.client.Actions() {
				assert.NotEqual(t, "create", action.GetVerb())
			}
		})
	}
}

func TestMultipartPatchesMatchOrdinaryCodec(t *testing.T) {
	for _, fixture := range []string{"root", "dependencies", "runtime files", "lookalike files", "parent", "missing", "empty", "nil chart"} {
		t.Run(fixture, func(t *testing.T) {
			ctx := context.Background()
			s := newTestMultipartStorage(t, kubeStorageKindSecret)
			rls := multipartTestRelease(t, 1)
			rootPatch := &chartcommon.File{Name: "patches.yaml", Data: []byte("diffPatches:\n- patch: '.data.value += \"R\"'\n")}

			rls.Chart.Files = []*chartcommon.File{rootPatch}
			switch fixture {
			case "dependencies":
				rls.Chart.AddDependency(&chartv2.Chart{
					Metadata: &chartv2.Metadata{Name: "sub"},
					Files: []*chartcommon.File{
						{
							Name: "patches.yaml",
							Data: []byte("diffPatches:\n- patch: '.data.value += \"S\"'\n"),
						},
					},
				})
			case "runtime files":
				rls.Chart.WerfDataFiles = []*chartcommon.File{
					{
						Name: ".werf-data/metadata.yaml",
						Data: []byte("apiVersion: v2\ndefaultPatchesDisable: true\npatches:\n- patches/p.yaml\n"),
					},
					{
						Name: ".werf-data/patches/p.yaml",
						Data: []byte("diffPatches:\n- patch: '.data.value += \"P\"'\n"),
					},
				}
				rls.Chart.RuntimeFiles = []*chartcommon.File{{Name: "patches.yaml", Data: []byte("invalid runtime patch data")}}
			case "lookalike files":
				rls.Chart.Files = append(rls.Chart.Files, &chartcommon.File{
					Name: ".werf-data/metadata.yaml",
					Data: []byte("invalid arbitrary archive data"),
				})
			case "parent":
				parent := &chartv2.Chart{Metadata: &chartv2.Metadata{Name: "runtime-parent"}}
				parent.AddDependency(rls.Chart)
			case "missing":
				rls.Chart.Files = nil
			case "empty":
				rootPatch.Data = []byte{}
			case "nil chart":
				rls.Chart = nil
			}

			encoded, err := encodeRelease(rls)
			require.NoError(t, err)
			ordinary, err := decodeRelease(encoded)
			require.NoError(t, err)
			require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
			revision := Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}
			data, err := s.storage.LoadRevisionData(ctx, revision, LoadRevisionDataOptions{Resources: true})
			require.NoError(t, err)

			for _, disabled := range []bool{false, true} {
				var expectedRules, actualRules []spec.Patch
				if !disabled && ordinary.Chart != nil {
					accessor, err := helmchart.NewAccessor(ordinary.Chart)
					require.NoError(t, err)
					patches, err := spec.CollectChartPatches(accessor)
					require.NoError(t, err)

					expectedRules = patches.Diff
				}

				if !disabled {
					for _, file := range data.Resources.Patches {
						patches, err := spec.ParseChartPatchesData(ctx, file.Data, file.ChartScope)
						require.NoError(t, err)

						actualRules = append(actualRules, patches.Diff...)
					}
				}

				expected, err := spec.CompilePatches(expectedRules)
				require.NoError(t, err)
				actual, err := spec.CompilePatches(actualRules)
				require.NoError(t, err)

				for _, filePath := range []string{"chart/templates/a.yaml", "chart/charts/sub/templates/a.yaml", "unrelated/templates/a.yaml"} {
					obj := &unstructured.Unstructured{
						Object: map[string]any{
							"apiVersion": "v1",
							"kind":       "ConfigMap",
							"metadata":   map[string]any{"name": "a"},
							"data":       map[string]any{"value": ""},
						},
					}
					meta := spec.NewResourceMetaFromUnstructured(obj, testNamespace, filePath)
					want, err := spec.ApplyPatches(ctx, expected, meta, testNamespace, obj.DeepCopy(), spec.ApplyPatchesOptions{})
					require.NoError(t, err)
					got, err := spec.ApplyPatches(ctx, actual, meta, testNamespace, obj.DeepCopy(), spec.ApplyPatchesOptions{})
					require.NoError(t, err)
					assert.Equal(t, want, got)
				}
			}

			_, before, err := s.backend.readMultipartState(ctx, revision)
			require.NoError(t, err)
			full, err := s.storage.LoadRevision(ctx, revision)
			require.NoError(t, err)

			if fixture != "nil chart" {
				assert.Empty(t, full.Chart().(*chartv2.Chart).Dependencies())
				assert.Empty(t, full.Chart().(*chartv2.Chart).WerfDataFiles)
			}

			require.NoError(t, s.storage.Update(ctx, full))
			_, after, err := s.backend.readMultipartState(ctx, revision)
			require.NoError(t, err)
			assert.Equal(t, before.Groups, after.Groups)
		})
	}
}

func TestMultipartPreparingMetadataCannotReplaceOrdinaryPayload(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	ordinary := newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusDeployed)
	ordinary.Manifest = "ordinary payload"
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, ordinary)))
	s.client.PrependReactor("create", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		object := multipartActionObject(t, kubeStorageKindSecret, action)
		if strings.Contains(object.Key, ".config.") {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, object.Key, errors.New("injected"))
		}

		return false, nil, nil
	})
	require.Error(t, s.storage.Update(ctx, multipartTestAccessor(t, multipartTestRelease(t, 1))))
	s.client.ReactionChain = s.client.ReactionChain[1:]
	require.NoError(t, s.storage.UpdateLabels(ctx, ordinary.Name, 1, map[string]string{"user": "new"}))
	head, err := s.backend.get(ctx, testNamespace, storageKey(ordinary.Name, 1))
	require.NoError(t, err)
	decoded, err := decodeStoredObject(head)
	require.NoError(t, err)
	assert.Equal(t, ordinary.Manifest, decoded.Manifest)
	assert.Equal(t, "new", decoded.Labels["user"])
}

func TestMultipartPreparingRecoveryAndLatePublication(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)

	var interrupted bool
	s.client.PrependReactor("create", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		object := storedObjectFromKubeSecret(action.(k8stesting.CreateAction).GetObject().(*corev1.Secret))
		if strings.Contains(object.Key, ".config.") && !interrupted {
			interrupted = true

			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, object.Key, errors.New("injected"))
		}

		return false, nil, nil
	})
	require.Error(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
	revision := Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}
	base, state, err := s.backend.readMultipartState(ctx, revision)
	require.NoError(t, err)
	assert.Equal(t, multipartPhasePreparing, state.Phase)
	assert.Empty(t, state.Groups)

	maximum, err := s.storage.RecoverRelease(ctx, rls.Name, RecoverReleaseOptions{})
	require.NoError(t, err)
	assert.Equal(t, 1, maximum)

	_, aborted, err := s.backend.readMultipartState(ctx, revision)
	require.NoError(t, err)
	assert.Equal(t, multipartPhaseAborted, aborted.Phase)
	assert.Equal(t, helmreleasecommon.StatusFailed, aborted.Info.Status)

	_, err = s.storage.LoadRevision(ctx, revision)
	require.ErrorIs(t, err, ErrRevisionUnpublished)
	parts, err := s.backend.snapshotMultipartParts(ctx, aborted, testNamespace)
	require.NoError(t, err)
	assert.Empty(t, parts)

	base.Body = []byte(`{"late":"request"}`)
	require.Error(t, s.backend.update(ctx, base))
}

func TestMultipartPromotionDiscardPreservesOrdinaryAcrossRestart(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := context.Background()
			s := newTestMultipartStorage(t, kind)
			ordinary := newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusDeployed)
			require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, ordinary)))
			predecessor, err := s.backend.get(ctx, testNamespace, storageKey(ordinary.Name, 1))
			require.NoError(t, err)
			s.client.PrependReactor("create", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
				object := multipartActionObject(t, kind, action)
				if strings.Contains(object.Key, ".config.") {
					return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: s.backend.gvr().Resource}, object.Key, errors.New("injected"))
				}

				return false, nil, nil
			})
			require.Error(t, s.storage.Update(ctx, multipartTestAccessor(t, multipartTestRelease(t, 1))))
			s.client.ReactionChain = s.client.ReactionChain[1:]
			s.client.PrependReactor("delete", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, apierrors.NewTimeoutError("crash during promotion discard", 1)
			})
			_, err = s.storage.RecoverRelease(ctx, ordinary.Name, RecoverReleaseOptions{})
			require.Error(t, err)
			_, state, err := s.backend.readMultipartState(ctx, Revision{
				Name:      ordinary.Name,
				Namespace: testNamespace,
				Version:   1,
			})
			require.NoError(t, err)
			assert.True(t, state.PromotionCancelled)
			assert.False(t, state.Deleting)

			s.client.ReactionChain = s.client.ReactionChain[1:]
			restart := newReleaseStorage(testNamespace, newKubeStorageBackend(kind, s.client, s.metadataClient), 0)
			_, err = restart.RecoverRelease(ctx, ordinary.Name, RecoverReleaseOptions{})
			require.NoError(t, err)
			head, err := s.backend.get(ctx, testNamespace, predecessor.Key)
			require.NoError(t, err)
			assert.Equal(t, predecessor.Body, head.Body)
			assert.Equal(t, predecessor.UID, head.UID)

			_, _, err = s.backend.readMultipartState(ctx, Revision{Name: ordinary.Name, Namespace: testNamespace, Version: 1})
			require.ErrorIs(t, err, ErrReleaseNotFound)
		})
	}
}

func TestMultipartPublicationFailures(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, failure := range []string{"reservation", "part", "publication", "stub"} {
			t.Run(string(kind)+"/"+failure, func(t *testing.T) {
				ctx := context.Background()
				s := newTestMultipartStorage(t, kind)
				rls := multipartTestRelease(t, 1)
				partWrites := 0
				s.client.PrependReactor("*", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
					if action.GetVerb() != "create" && action.GetVerb() != "update" {
						return false, nil, nil
					}

					object := multipartActionObject(t, kind, action)

					match := failure == "reservation" && action.GetVerb() == "create" && object.DataKey == multipartStateKey
					if failure == "part" && object.DataKey == multipartChunkKey {
						partWrites++
						match = partWrites > 1
					}

					match = match || failure == "publication" && action.GetVerb() == "update" && object.DataKey == multipartStateKey

					match = match || failure == "stub" && action.GetVerb() == "create" && object.DataKey == kubeStorageDataKey
					if match {
						return true, nil, apierrors.NewTimeoutError("injected lost response", 1)
					}

					return false, nil, nil
				})
				err := s.storage.Create(ctx, multipartTestAccessor(t, rls))
				require.Error(t, err)

				revision := Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}

				_, state, stateErr := s.backend.readMultipartState(ctx, revision)
				if failure == "reservation" {
					require.ErrorIs(t, stateErr, ErrReleaseNotFound)

					for _, action := range s.client.Actions() {
						if action.GetVerb() == "create" {
							assert.NotEqual(t, multipartChunkKey, multipartActionObject(t, kind, action).DataKey)
						}
					}

					return
				}

				require.NoError(t, stateErr)

				if failure == "publication" || failure == "part" {
					assert.Equal(t, multipartPhasePreparing, state.Phase)
					assert.Empty(t, state.Groups)

					s.client.ReactionChain = s.client.ReactionChain[1:]
					_, err := s.storage.RecoverRelease(ctx, rls.Name, RecoverReleaseOptions{})
					require.NoError(t, err)
					parts, err := s.backend.snapshotMultipartParts(ctx, state, testNamespace)
					require.NoError(t, err)
					assert.Empty(t, parts)
				} else {
					assert.Equal(t, multipartPhasePublished, state.Phase)

					rel, err := s.storage.GetRelease(ctx, rls.Name, 1)
					require.NoError(t, err)
					assert.Equal(t, rls.Config, rel.Config())
				}
			})
		}
	}
}

func TestMultipartReaderRepeatsWholeProjectionAfterGC(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
	revision := Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}
	oldObject, oldState, err := s.backend.readMultipartState(ctx, revision)
	require.NoError(t, err)

	rls.Config = map[string]any{"new": true}
	require.NoError(t, s.storage.Update(ctx, multipartTestAccessor(t, rls)))
	require.NoError(t, s.backend.collectMultipartGarbage(ctx, revision))

	var returnedOld bool

	resourceReads := 0
	s.client.PrependReactor("get", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		name := action.(k8stesting.GetAction).GetName()
		if name == oldObject.Key && !returnedOld {
			returnedOld = true

			return true, newKubeSecret(oldObject), nil
		}

		if name == multipartPartName(oldState, "resources", oldState.Groups["resources"].Generation, 0) {
			resourceReads++
		}

		return false, nil, nil
	})
	projection, err := s.storage.LoadRevisionData(ctx, revision, LoadRevisionDataOptions{Resources: true, Config: true})
	require.NoError(t, err)
	assert.Equal(t, rls.Config, projection.Config)
	assert.Equal(t, rls.Manifest, projection.Resources.Manifest)
	assert.Equal(t, 2, resourceReads, "retry must discard and reload the entire requested projection")
}

func TestMultipartRequestedGroupsCheckIntegrityWithoutLoadingOthers(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, corruption := range []string{"body", "owner", "missing"} {
			t.Run(string(kind)+"/"+corruption, func(t *testing.T) {
				ctx := context.Background()
				s := newTestMultipartStorage(t, kind)
				rls := multipartTestRelease(t, 1)
				require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
				revision := Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}
				_, state, err := s.backend.readMultipartState(ctx, revision)
				require.NoError(t, err)

				key := multipartPartName(state, "config", state.Groups["config"].Generation, 0)
				part, err := s.backend.get(ctx, testNamespace, key)
				require.NoError(t, err)

				switch corruption {
				case "missing":
					require.NoError(t, s.backend.delete(ctx, testNamespace, key))
				case "owner":
					part.Labels[storageLabelName] = "another-release"
					require.NoError(t, s.backend.update(ctx, part))
				case "body":
					part.Body[len(part.Body)-1] ^= 1
					require.NoError(t, s.backend.update(ctx, part))
				}

				_, err = s.storage.LoadRevisionData(ctx, revision, LoadRevisionDataOptions{Config: true})
				require.ErrorIs(t, err, ErrReleaseUndecodable)
				data, err := s.storage.LoadRevisionData(ctx, revision, LoadRevisionDataOptions{Resources: true})
				require.NoError(t, err)
				assert.Equal(t, rls.Manifest, data.Resources.Manifest)
			})
		}
	}
}

func TestMultipartRoundTripAndProjection(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := context.Background()
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			rls.Info.Annotations = map[string]string{"user": "annotation"}
			rls.Labels = map[string]string{"user": "label"}
			rls.Info.Notes = "notes"
			rls.Info.Resources = map[string][]runtime.Object{
				"ConfigMap": {
					&unstructured.Unstructured{
						Object: map[string]any{
							"apiVersion": "v1",
							"kind":       "ConfigMap",
							"metadata":   map[string]any{"name": "app"},
						},
					},
				},
			}
			rls.Chart.Files = []*chartcommon.File{{Name: "patches.yaml", Data: []byte("diffPatches: []\n")}}
			require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
			full, err := s.storage.GetRelease(ctx, rls.Name, 1)
			require.NoError(t, err)
			decoded, err := ReleaserToV1Release(full.Releaser())
			require.NoError(t, err)
			assert.Equal(t, rls.Config, decoded.Config)
			assert.Equal(t, rls.Manifest, decoded.Manifest)
			assert.Equal(t, rls.Chart, decoded.Chart)
			assert.Equal(t, rls.Info.Resources, decoded.Info.Resources)
			assert.Equal(t, rls.Info.Notes, decoded.Info.Notes)
			assert.Equal(t, "annotation", decoded.Info.Annotations["user"])
			assert.Equal(t, "label", decoded.Labels["user"])
			s.client.ClearActions()
			data, err := s.storage.LoadRevisionData(ctx, Revision{
				Name:      rls.Name,
				Namespace: testNamespace,
				Version:   1,
			}, LoadRevisionDataOptions{Resources: true})
			require.NoError(t, err)
			assert.True(t, data.Loaded.Resources)
			assert.False(t, data.Loaded.Config)
			assert.Nil(t, data.Config)
			require.Len(t, data.Resources.Patches, 1)
			assert.Equal(t, "chart", data.Resources.Patches[0].ChartScope)

			for _, action := range s.client.Actions() {
				if action.GetVerb() == "get" {
					name := action.(k8stesting.GetAction).GetName()
					assert.False(t, strings.Contains(name, ".config.") || strings.Contains(name, ".defaults.") || strings.Contains(name, ".archive."), name)
				}
			}

			revisions, err := s.storage.Revisions(ctx, rls.Name)
			require.NoError(t, err)
			require.Len(t, revisions, 1)
			assert.True(t, revisions[0].Multipart)
		})
	}
}

func TestMultipartStateUpdateAndUnchangedGroups(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := context.Background()
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
			revision := Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}
			_, before, err := s.backend.readMultipartState(ctx, revision)
			require.NoError(t, err)
			s.client.ClearActions()

			next := before.Info
			next.Status, next.Description, next.LastDeployed = helmreleasecommon.StatusFailed, "failure", time.Now().UTC().Truncate(time.Second)
			require.NoError(t, s.storage.UpdateRevisionState(ctx, revision, next))

			for _, action := range s.client.Actions() {
				if action.GetVerb() == "get" {
					assert.NotContains(t, action.(k8stesting.GetAction).GetName(), ".part-")
				}

				if action.GetVerb() == "create" {
					t.Fatal("state update created data")
				}
			}

			_, after, err := s.backend.readMultipartState(ctx, revision)
			require.NoError(t, err)
			assert.Equal(t, before.Groups, after.Groups)
			assert.Equal(t, next, after.Info)
			rls.Info.Status = helmreleasecommon.StatusFailed
			rls.Config = map[string]any{"small": "now"}
			require.NoError(t, s.storage.Update(ctx, multipartTestAccessor(t, rls)))
			_, after, err = s.backend.readMultipartState(ctx, revision)
			require.NoError(t, err)
			assert.Equal(t, before.Groups["resources"], after.Groups["resources"])
			assert.Equal(t, before.Groups["archive"], after.Groups["archive"])
			assert.NotEqual(t, before.Groups["config"].Generation, after.Groups["config"].Generation)
			require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 2, helmreleasecommon.StatusDeployed))))
			parts, err := s.backend.snapshotMultipartParts(ctx, after, testNamespace)
			require.NoError(t, err)

			count := 0
			for _, descriptor := range after.Groups {
				count += descriptor.PartCount
			}

			assert.Len(t, parts, count)
		})
	}
}

func TestMultipartSummaryDiagnosesLostStateAndCopiedStub(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)
	require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
	head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
	require.NoError(t, err)
	copied, err := decodeStoredObject(head)
	require.NoError(t, err)

	copied.Version = 2
	obj, err := newStoredObject(testNamespace, copied, storageLabelCreatedAt)
	require.NoError(t, err)
	require.NoError(t, s.backend.create(ctx, obj))
	summaries, err := s.storage.ListRevisionSummaries(ctx, rls.Name, ListRevisionSummariesOptions{})
	require.NoError(t, err)
	require.Len(t, summaries, 2)
	assert.True(t, summaries[1].Revision.PayloadAbsent)
	require.NoError(t, s.backend.delete(ctx, testNamespace, multipartStateName(rls.Name, 1)))
	_, err = s.storage.LoadRevisionSummary(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1})
	require.ErrorIs(t, err, ErrReleaseUndecodable)
}

func TestMultipartUnknownPublicationRetainsPartsUntilFence(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)

	var late *storedObject
	s.client.PrependReactor("update", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		obj := multipartActionObject(t, kubeStorageKindSecret, action)
		if obj.DataKey == multipartStateKey && late == nil {
			snapshot := *obj
			late = &snapshot
		}

		if obj.DataKey == multipartStateKey {
			return true, nil, apierrors.NewTimeoutError("outcome unknown", 1)
		}

		return false, nil, nil
	})
	require.Error(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
	require.NotNil(t, late)

	revision := Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}
	_, state, err := s.backend.readMultipartState(ctx, revision)
	require.NoError(t, err)
	parts, err := s.backend.snapshotMultipartParts(ctx, state, testNamespace)
	require.NoError(t, err)
	require.NotEmpty(t, parts)

	s.client.ReactionChain = s.client.ReactionChain[1:]
	_, err = s.storage.RecoverRelease(ctx, rls.Name, RecoverReleaseOptions{})
	require.NoError(t, err)
	require.Error(t, s.backend.update(ctx, late))
	parts, err = s.backend.snapshotMultipartParts(ctx, state, testNamespace)
	require.NoError(t, err)
	assert.Empty(t, parts)
	require.ErrorIs(t, s.storage.Create(ctx, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 1, helmreleasecommon.StatusDeployed))), ErrReleaseExists)
}

func TestMultipartUnpublishedAttemptRejectsFullUpdateAndProjection(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)
	ordinary, err := newStoredObject(testNamespace, rls, storageLabelCreatedAt)
	require.NoError(t, err)

	state := newMultipartState(rls)
	object, err := multipartStateObject(state, ordinary)
	require.NoError(t, err)
	require.NoError(t, s.backend.writeMultipartObject(ctx, object, true))
	s.client.ClearActions()
	require.ErrorIs(t, s.storage.UpdateLabels(ctx, rls.Name, 1, map[string]string{"user": "new"}), ErrRevisionUnpublished)
	require.ErrorIs(t, s.storage.Update(ctx, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 1, helmreleasecommon.StatusFailed))), ErrRevisionUnpublished)

	for _, action := range s.client.Actions() {
		assert.NotContains(t, []string{"create", "update"}, action.GetVerb())
	}
}
