package release

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	apivalidation "k8s.io/apimachinery/pkg/api/validation"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stesting "k8s.io/client-go/testing"

	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

func TestDeleteMultipartObjectChecksMetadataOnlyAfterTimeout(t *testing.T) {
	const key = "multipart-state"
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			timeout := apierrors.NewTimeoutError("delete response lost", 1)
			resource := schema.GroupResource{Resource: string(kind) + "s"}
			serverTimeout := apierrors.NewServerTimeout(resource, "delete", 1)

			for _, test := range []struct {
				name         string
				deleteErr    error
				removed      bool
				getErr       error
				wantGetCount int
			}{
				{name: "not found", deleteErr: apierrors.NewNotFound(resource, key), removed: true},
				{name: "deleted after timeout", deleteErr: timeout, removed: true, wantGetCount: 1},
				{name: "still present after timeout", deleteErr: timeout, wantGetCount: 1},
				{name: "deleted after server timeout", deleteErr: serverTimeout, removed: true, wantGetCount: 1},
				{name: "metadata read failed after timeout", deleteErr: serverTimeout, getErr: assert.AnError, wantGetCount: 1},
			} {
				t.Run(test.name, func(t *testing.T) {
					ctx := t.Context()
					s := newTestMultipartStorage(t, kind)
					obj := &storedObject{Namespace: testNamespace, Key: key}
					require.NoError(t, s.backend.create(ctx, obj))

					s.client.PrependReactor("delete", s.backend.gvr().Resource, func(k8stesting.Action) (bool, runtime.Object, error) {
						if test.removed {
							require.NoError(t, s.client.Tracker().Delete(s.backend.gvr(), testNamespace, key))
						}

						return true, nil, test.deleteErr
					})

					if test.getErr != nil {
						s.metadataClient.PrependReactor("get", s.backend.gvr().Resource, func(k8stesting.Action) (bool, runtime.Object, error) {
							return true, nil, test.getErr
						})
					}

					err := s.backend.deleteMultipartObject(ctx, obj)
					if test.removed {
						require.NoError(t, err)
					} else {
						require.ErrorIs(t, err, test.deleteErr)
					}

					assert.Equal(t, test.wantGetCount, countActions(s.metadataClient.Actions(), "get"))
				})
			}
		})
	}
}

func TestMultipartWriteDoesNotReuseDeletingPart(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			part := &storedObject{Namespace: testNamespace, Key: "nelm.release.v1.app.v1.config.part-0", DataKey: multipartChunkKey, Body: []byte("compressed config")}
			existing := *part
			require.NoError(t, s.backend.create(ctx, &existing))

			obj, err := s.client.Tracker().Get(s.backend.gvr(), existing.Namespace, existing.Key)
			require.NoError(t, err)
			meta, err := apimeta.Accessor(obj)
			require.NoError(t, err)

			now := metav1.Now()
			meta.SetDeletionTimestamp(&now)
			meta.SetFinalizers([]string{"example.com/hold"})
			require.NoError(t, s.client.Tracker().Update(s.backend.gvr(), obj, existing.Namespace))

			require.ErrorIs(t, s.backend.writeMultipartObject(ctx, part, true), ErrReleaseExists)
		})
	}
}

func TestMultipartStorageObjectNames(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 7)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

			obj, state, err := s.backend.readMultipartState(ctx, revisionFromRelease(rel))
			require.NoError(t, err)
			assert.Equal(t, "nelm.release.v1.multipart.v7", obj.Key)
			assertNoMultipartGeneration(t, obj)

			for group, descriptor := range state.Groups {
				for i := range descriptor.PartCount {
					key := "nelm.release.v1.multipart.v7." + group + ".part-" + strconv.Itoa(i)
					part, err := s.backend.get(ctx, rel.Namespace, key)
					require.NoError(t, err, key)
					assertNoMultipartGeneration(t, part)
				}
			}
		})
	}
}

func TestMultipartRevisionKeepsPartsAcrossStateUpdates(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)

			created := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, created)))

			promoted := multipartTestRelease(t, 2)
			payload := promoted.Config["large"].(string)
			promoted.Config["large"] = payload[:900000]
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, promoted)))
			promoted.Info.Description = payload[900000:1150000]
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, Revision{Name: promoted.Name, Namespace: testNamespace, Version: 2}, revisionStateFromRelease(promoted), updateRevisionStateOptions{}))

			for _, rls := range []*helmrelease.Release{created, promoted} {
				written := multipartTestPartIdentities(ctx, t, s.backend, rls.Name, rls.Version)

				_, published, err := s.backend.readMultipartState(ctx, revisionFromRelease(rls))
				require.NoError(t, err)

				var partCount int
				for _, descriptor := range published.Groups {
					partCount += descriptor.PartCount
				}

				require.NotZero(t, partCount)
				require.Len(t, written, partCount)

				state := revisionStateFromRelease(rls)
				state.Status = helmreleasecommon.StatusSuperseded
				require.NoError(t, updateTestRevisionState(ctx, t, s.storage, Revision{Name: rls.Name, Namespace: testNamespace, Version: rls.Version}, state, updateRevisionStateOptions{}))
				require.NoError(t, s.storage.UpdateLabels(ctx, rls.Name, rls.Version, map[string]string{"owner-marker": "set"}))

				assert.Equal(t, written, multipartTestPartIdentities(ctx, t, s.backend, rls.Name, rls.Version))
			}
		})
	}
}

func TestMultipartStateRejectsDelayedStatusWrite(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			revision := Revision{Name: rel.Name, Namespace: testNamespace, Version: 1}

			var delayed *storedObject
			s.client.PrependReactor("update", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
				delayed = multipartActionObject(t, kind, action)

				return true, nil, apierrors.NewTimeoutError("status write is still pending", 1)
			})
			err := updateTestRevisionState(ctx, t, s.storage, revision, RevisionState{Status: helmreleasecommon.StatusSuperseded}, updateRevisionStateOptions{})
			require.True(t, apierrors.IsTimeout(err), "%v", err)

			s.client.ReactionChain = s.client.ReactionChain[1:]

			require.Equal(t, multipartStateName(rel.Name, 1), delayed.Key)

			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, revision, RevisionState{Status: helmreleasecommon.StatusFailed}, updateRevisionStateOptions{}))
			require.True(t, apierrors.IsConflict(s.backend.update(ctx, delayed)))

			data, err := s.storage.LoadRevision(ctx, revision, LoadRevisionOptions{})
			require.NoError(t, err)
			assert.Equal(t, helmreleasecommon.StatusFailed, data.State.Status)
		})
	}
}

func TestMultipartStubMetadataAfterInterruptedSync(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			head, err := s.backend.get(ctx, testNamespace, storageKey(rel.Name, 1))
			require.NoError(t, err)

			head.Labels["external"] = "yes"
			head.Annotations["audit.example/id"] = "keep"
			head.kubeMeta.Finalizers = []string{"external.example/hold"}
			head.kubeMeta.OwnerReferences = []metav1.OwnerReference{{Name: "owner", UID: "owner-id"}}
			require.NoError(t, s.backend.update(ctx, head))
			s.client.PrependReactor("update", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
				if multipartActionObject(t, kind, action).Key == head.Key {
					return true, nil, assert.AnError
				}

				return false, nil, nil
			})

			state := revisionStateFromRelease(rel)
			state.Status = helmreleasecommon.StatusFailed
			require.Error(t, updateTestRevisionState(ctx, t, s.storage, revisionFromRelease(rel), state, updateRevisionStateOptions{}))
			s.client.ReactionChain = s.client.ReactionChain[1:]
			state.Status = helmreleasecommon.StatusSuperseded
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, revisionFromRelease(rel), state, updateRevisionStateOptions{}))
			got, err := s.backend.get(ctx, testNamespace, head.Key)
			require.NoError(t, err)
			assert.Equal(t, "superseded", got.Labels[storageLabelStatus])
			assert.NotContains(t, got.Labels, "external")
			assert.NotContains(t, got.Annotations, "audit.example/id")
			assert.Equal(t, head.kubeMeta.Finalizers, got.kubeMeta.Finalizers)
			assert.Equal(t, head.kubeMeta.OwnerReferences, got.kubeMeta.OwnerReferences)
		})
	}
}

func TestReservationAdmissionMetadataSurvivesPublication(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			s.client.PrependReactor("create", s.backend.gvr().Resource, func(a k8stesting.Action) (bool, runtime.Object, error) {
				metadata, err := apimeta.Accessor(a.(k8stesting.CreateAction).GetObject())
				require.NoError(t, err)

				if metadata.GetLabels()[multipartRoleLabel] == "state" {
					annotations := metadata.GetAnnotations()
					annotations["example.org/audit-id"] = "create-only"
					metadata.SetAnnotations(annotations)
					metadata.GetLabels()["example.org/policy"] = "admitted"
				}

				return false, nil, nil
			})

			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			obj, _, err := s.backend.readMultipartState(ctx, revisionFromRelease(rls))
			require.NoError(t, err)
			assert.Equal(t, "create-only", obj.Annotations["example.org/audit-id"])
			assert.Equal(t, "admitted", obj.Labels["example.org/policy"])
		})
	}
}

func TestMultipartPreparingPromotionKeepsPredecessorMetadata(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	s.storage.historyLimit = 1
	ordinary := newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusDeployed)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, ordinary)))
	s.client.PrependReactor("create", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		obj := multipartActionObject(t, kubeStorageKindSecret, action)
		if obj.DataKey == multipartChunkKey {
			return true, nil, apierrors.NewTimeoutError("part outcome unknown", 1)
		}

		return false, nil, nil
	})

	changed := multipartTestRelease(t, 1)
	changed.Info.Status = helmreleasecommon.StatusFailed
	require.Error(t, writeTestOrdinaryRelease(ctx, t, s.storage, changed))
	s.client.ReactionChain = s.client.ReactionChain[1:]
	s.client.ClearActions()
	revisions, err := s.storage.Revisions(ctx, ordinary.Name)
	require.NoError(t, err)
	require.Len(t, revisions, 1)
	assert.Equal(t, "deployed", revisions[0].Status)
	assert.Empty(t, s.client.Actions(), "promotion metadata must not load either body")
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(ordinary.Name, 2, helmreleasecommon.StatusPendingUpgrade))))
	previous, err := getTestRelease(ctx, s.storage, ordinary.Name, 1)
	require.NoError(t, err, "the last deployed predecessor must survive pruning")
	assert.Equal(t, "deployed", previous.Status())
}

func TestMultipartUnfinishedPromotionAllowsOrdinaryUpdate(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	ordinary := newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusDeployed)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, ordinary)))
	s.client.PrependReactor("update", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if multipartActionObject(t, kubeStorageKindSecret, action).Key == storageKey(ordinary.Name, 1) {
			return true, nil, apierrors.NewTimeoutError("publication outcome unknown", 1)
		}

		return false, nil, nil
	})
	require.Error(t, writeTestOrdinaryRelease(ctx, t, s.storage, multipartTestRelease(t, 1)))
	s.client.ReactionChain = s.client.ReactionChain[1:]
	require.NoError(t, updateTestRevisionState(ctx, t, s.storage, revisionFromRelease(ordinary), RevisionState{Status: helmreleasecommon.StatusSuperseded}, updateRevisionStateOptions{}))
	old, err := getTestRelease(ctx, s.storage, ordinary.Name, 1)
	require.NoError(t, err)
	assert.Equal(t, "superseded", old.Status())
	assert.Equal(t, ordinary.Manifest, old.Manifest())
}

func TestMultipartOversizedStateIsNotPublished(t *testing.T) {
	ctx := t.Context()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)

	rls := multipartTestRelease(t, 1)
	rls.Info.Description = strings.Repeat("x", multipartObjectLimit)

	require.ErrorContains(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)), "exceeding the")
	assert.Zero(t, countActions(s.client.Actions(), "create"))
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

					match := failure == "reservation" && action.GetVerb() == "create" && object.DataKey == kubeStorageDataKey
					if failure == "part" && object.DataKey == multipartChunkKey {
						partWrites++
						match = partWrites > 1
					}

					match = match || failure == "publication" && action.GetVerb() == "create" && object.DataKey == multipartStateKey

					match = match || failure == "stub" && action.GetVerb() == "update" && object.DataKey == kubeStorageDataKey
					if match {
						return true, nil, apierrors.NewTimeoutError("injected lost response", 1)
					}

					return false, nil, nil
				})
				err := createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls))
				require.Error(t, err)

				s.client.ReactionChain = s.client.ReactionChain[1:]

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

				if failure == "stub" {
					require.NoError(t, stateErr)
					require.NotEmpty(t, state.Groups)
				} else {
					require.ErrorIs(t, stateErr, ErrReleaseNotFound)
				}

				_, err = getTestRelease(ctx, s.storage, rls.Name, 1)
				require.ErrorIs(t, err, ErrReleaseNotFound)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
				got, err := getTestRelease(ctx, s.storage, rls.Name, 1)
				require.NoError(t, err)
				assert.Equal(t, rls.Config, got.Config())
			})
		}
	}
}

func TestMultipartCreateCommitsPreparedHead(t *testing.T) {
	s := newTestMultipartStorage(t, kubeStorageKindConfigMap)
	rel := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(t.Context(), t, s.storage, multipartTestAccessor(t, rel)))

	var verbs []string
	for _, action := range s.client.Actions() {
		if action.GetVerb() != "create" && action.GetVerb() != "update" {
			continue
		}

		obj := multipartActionObject(t, kubeStorageKindConfigMap, action)
		if obj.Key != storageKey(rel.Name, 1) {
			continue
		}

		stored, err := decodeStoredObject(obj)
		require.NoError(t, err)
		assert.Equal(t, multipartManifest, stored.Manifest)

		if action.GetVerb() == "create" {
			assert.True(t, stored.Info.Status.IsPending())
			assert.Empty(t, obj.Labels[multipartStateUIDLabel])
		} else {
			assert.NotEmpty(t, obj.UID)
			assert.NotEmpty(t, obj.ResourceVersion)
			assert.NotEmpty(t, obj.Labels[multipartStateUIDLabel])
		}

		verbs = append(verbs, action.GetVerb())
	}

	assert.Equal(t, []string{"create", "update"}, verbs)
}

func TestMultipartDelayedPlaceholder(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)

			var delayed *storedObject
			s.client.PrependReactor("create", s.backend.gvr().Resource, func(a k8stesting.Action) (bool, runtime.Object, error) {
				delayed = multipartActionObject(t, kind, a)

				return true, nil, apierrors.NewTimeoutError("placeholder pending", 1)
			})
			require.Error(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			s.client.ReactionChain = s.client.ReactionChain[1:]
			require.NoError(t, s.storage.FinalizeUninstall(ctx, rel.Name))
			require.NoError(t, s.backend.create(ctx, delayed))
			h, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
			require.NoError(t, err)
			require.Empty(t, historyRevisions(t, h))
			_, err = h.HandleFailedHelmOperations(ctx, HandleFailedHelmOperationsOptions{})
			require.NoError(t, err)
			require.NoError(t, h.CreateRelease(ctx, multipartTestAccessor(t, rel)))
			got, err := getTestRelease(ctx, s.storage, rel.Name, 1)
			require.NoError(t, err)
			require.Equal(t, rel.Config, got.Config())
		})
	}
}

func TestMultipartDelayedPublicationAfterCleanup(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)

			var delayed *storedObject
			s.client.PrependReactor("update", s.backend.gvr().Resource, func(a k8stesting.Action) (bool, runtime.Object, error) {
				obj := multipartActionObject(t, kind, a)
				if obj.Key == storageKey(rel.Name, 1) {
					delayed = obj

					return true, nil, apierrors.NewTimeoutError("commit pending", 1)
				}

				return false, nil, nil
			})
			require.Error(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			require.NotNil(t, delayed)

			s.client.ReactionChain = s.client.ReactionChain[1:]
			require.NoError(t, s.storage.FinalizeUninstall(ctx, rel.Name))
			require.Error(t, s.backend.update(ctx, delayed))
			_, err := getTestRelease(ctx, s.storage, rel.Name, 1)
			require.ErrorIs(t, err, ErrReleaseNotFound)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			require.True(t, apierrors.IsConflict(s.backend.update(ctx, delayed)))
		})
	}
}

func TestMultipartPromotionRetryAfterPartFailure(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			payload := rel.Config["large"].(string)
			rel.Config["large"] = payload[:900000]
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			state := revisionStateFromRelease(rel)
			state.Description = payload[900000:1150000]
			count := 0
			s.client.PrependReactor("create", s.backend.gvr().Resource, func(a k8stesting.Action) (bool, runtime.Object, error) {
				if multipartActionObject(t, kind, a).DataKey == multipartChunkKey {
					count++
					if count == 2 {
						return true, nil, assert.AnError
					}
				}

				return false, nil, nil
			})
			require.Error(t, updateTestRevisionState(ctx, t, s.storage, revisionFromRelease(rel), state, updateRevisionStateOptions{}))
			s.client.ReactionChain = s.client.ReactionChain[1:]
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, revisionFromRelease(rel), state, updateRevisionStateOptions{}))
			got, err := getTestRelease(ctx, s.storage, rel.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, rel.Config, got.Config())
			obj, published, err := s.backend.readMultipartState(ctx, revisionFromRelease(rel))
			require.NoError(t, err)
			assert.Equal(t, state.Description, published.Info.Description)

			parts, err := s.backend.snapshotMultipartParts(ctx, rel.Namespace, rel.Name, rel.Version, obj, nil)
			require.NoError(t, err)
			require.NotEmpty(t, parts)
			assertNoMultipartGeneration(t, obj)

			for _, part := range parts {
				assertNoMultipartGeneration(t, part)
			}
		})
	}
}

func TestMultipartPromotionRetryFencesPreviousCommit(t *testing.T) {
	const (
		noteKey  = "example.org/note"
		noteSize = apivalidation.TotalAnnotationSizeLimitB - len(noteKey+storageAnnotationReleaseVersion+storageAnnotationReleaseVersionV1)
	)

	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				s := newTestMultipartStorage(t, kind)
				rel := multipartTestRelease(t, 1)
				ordinary := newTestReleaseWithStatus(rel.Name, 1, helmreleasecommon.StatusDeployed)
				now := time.Now().Unix()
				ordinary.Labels = map[string]string{storageLabelModifiedAt: strconv.FormatInt(now, 10)}
				ordinary.Info.Annotations = map[string]string{noteKey: strings.Repeat("x", noteSize)}
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, ordinary)))

				before, err := s.backend.get(ctx, ordinary.Namespace, storageKey(ordinary.Name, ordinary.Version))
				require.NoError(t, err)

				var delayed *storedObject
				s.client.PrependReactor("update", s.backend.gvr().Resource, func(a k8stesting.Action) (bool, runtime.Object, error) {
					delayed = multipartActionObject(t, kind, a)
					return true, nil, apierrors.NewTimeoutError("promotion pending", 1)
				})
				require.Error(t, writeTestOrdinaryRelease(ctx, t, s.storage, rel))
				require.NotNil(t, delayed)

				s.client.ReactionChain = s.client.ReactionChain[1:]
				s.client.PrependReactor("create", s.backend.gvr().Resource, func(a k8stesting.Action) (bool, runtime.Object, error) {
					require.Equal(t, multipartChunkKey, multipartActionObject(t, kind, a).DataKey)
					return true, nil, assert.AnError
				})
				require.ErrorIs(t, writeTestOrdinaryRelease(ctx, t, s.storage, rel), assert.AnError)
				s.client.ReactionChain = s.client.ReactionChain[1:]

				objects, err := s.backend.multipartMetadata(ctx, rel.Namespace, rel.Name, rel.Version)
				require.NoError(t, err)
				require.Empty(t, objects)

				err = s.backend.update(ctx, delayed)
				require.True(t, apierrors.IsConflict(err), "stale promotion update returned %v", err)
				after, err := s.backend.get(ctx, before.Namespace, before.Key)
				require.NoError(t, err)
				assert.Equal(t, before.Annotations, after.Annotations)
				assert.Equal(t, strconv.FormatInt(now+1, 10), after.Labels[storageLabelModifiedAt])

				got, err := getTestRelease(ctx, s.storage, rel.Name, 1)
				require.NoError(t, err)
				require.Equal(t, ordinary.Manifest, got.Manifest())

				rel.Config["attempt"] = "retry"
				require.NoError(t, writeTestOrdinaryRelease(ctx, t, s.storage, rel))
				got, err = getTestRelease(ctx, s.storage, rel.Name, 1)
				require.NoError(t, err)
				require.Equal(t, "retry", got.Config()["attempt"])
			})
		})
	}
}
