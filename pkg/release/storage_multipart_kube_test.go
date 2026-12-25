package release

import (
	"context"
	"maps"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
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
			assert.NotEmpty(t, multipartPlaceholderAttempt(obj))
			assert.NotContains(t, obj.Labels, multipartRoleLabel)
		} else {
			assert.NotEmpty(t, obj.UID)
			assert.NotEmpty(t, obj.ResourceVersion)
			assert.NotContains(t, obj.Labels, multipartPlaceholderLabel)
			assert.Equal(t, multipartHeadRole, obj.Labels[multipartRoleLabel])

			state, err := decodeMultipartState(obj)
			require.NoError(t, err)
			assert.Equal(t, rel.Info.Status, state.Info.Status)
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
			h, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{})
			require.NoError(t, err)
			require.Empty(t, historyRevisions(t, h))
			require.NoError(t, h.CreateRelease(ctx, NewReleaseFromAccessor(multipartTestAccessor(t, rel))))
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

func TestMultipartHeadMetadataAfterInterruptedUpdate(t *testing.T) {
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

			state := revisionStateFromInfo(rel.Info)
			state.Status = helmreleasecommon.StatusFailed
			require.Error(t, updateTestRevisionState(ctx, t, s.storage, revisionFromRelease(rel), state))
			s.client.ReactionChain = s.client.ReactionChain[1:]
			state.Status = helmreleasecommon.StatusSuperseded
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, revisionFromRelease(rel), state))
			got, err := s.backend.get(ctx, testNamespace, head.Key)
			require.NoError(t, err)
			assert.Equal(t, "superseded", got.Labels[storageLabelStatus])
			assert.Equal(t, "yes", got.Labels["external"])
			assert.Equal(t, "keep", got.Annotations["audit.example/id"])
			assert.Equal(t, head.kubeMeta.Finalizers, got.kubeMeta.Finalizers)
			assert.Equal(t, head.kubeMeta.OwnerReferences, got.kubeMeta.OwnerReferences)
		})
	}
}

func TestMultipartHeadRejectsDelayedStatusWrite(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			revision := Metadata{Name: rel.Name, Namespace: testNamespace, Version: 1}

			var delayed *storedObject
			s.client.PrependReactor("update", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
				delayed = multipartActionObject(t, kind, action)

				return true, nil, apierrors.NewTimeoutError("status write is still pending", 1)
			})
			err := updateTestRevisionState(ctx, t, s.storage, revision, revisionState{Status: helmreleasecommon.StatusSuperseded})
			require.True(t, apierrors.IsTimeout(err), "%v", err)

			s.client.ReactionChain = s.client.ReactionChain[1:]

			require.Equal(t, storageKey(rel.Name, 1), delayed.Key)

			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, revision, revisionState{Status: helmreleasecommon.StatusFailed}))
			require.True(t, apierrors.IsConflict(s.backend.update(ctx, delayed)))

			data, err := s.storage.LoadRevision(ctx, revision, LoadRevisionOptions{})
			require.NoError(t, err)
			assert.Equal(t, helmreleasecommon.StatusFailed.String(), data.Metadata.Status)
		})
	}
}

func TestMultipartOversizedHeadIsNotPublished(t *testing.T) {
	ctx := t.Context()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)

	rls := multipartTestRelease(t, 1)
	rls.Info.Description = rls.Config["large"].(string)[:multipartObjectLimit]

	require.ErrorContains(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)), "exceeding the")
	assert.Zero(t, countActions(s.client.Actions(), "create"))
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

func TestMultipartPromotionAndDeletionPreserveUnrelatedObject(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			predecessor, write := prepareTestMultipartPromotion(ctx, t, s)
			app := &storedObject{
				Namespace: testNamespace,
				Key:       "app-settings",
				Labels:    map[string]string{storageLabelOwner: multipartOwner, storageLabelName: write.state.Name, storageLabelVersion: "1"},
			}
			require.NoError(t, s.backend.create(ctx, app))

			_, err := s.backend.publishMultipart(ctx, write, predecessor)
			require.NoError(t, err)
			require.NoError(t, deleteTestRevision(ctx, t, s.storage, write.state.Name, 1))
			_, err = s.backend.get(ctx, testNamespace, app.Key)
			require.NoError(t, err)
		})
	}
}

func TestMultipartPromotionBlocksOnForeignExtraPart(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			predecessor, write := prepareTestMultipartPromotion(ctx, t, s)

			extra := *write.parts[0]
			extra.Key = multipartPartName(write.state, "resources", write.state.Groups["resources"].PartCount)
			extra.Labels = maps.Clone(extra.Labels)
			extra.Labels[multipartGroupLabel] = "resources"
			require.NoError(t, s.backend.create(ctx, &extra))
			s.client.ClearActions()

			_, err := s.backend.publishMultipart(ctx, write, predecessor)
			require.ErrorIs(t, err, ErrReleaseExists)
			require.ErrorContains(t, err, extra.Key)
			assert.Zero(t, countActions(s.client.Actions(), "create"), "nothing may be written next to unknown data")
			assert.Zero(t, countActions(s.client.Actions(), "update"))
			assert.Zero(t, countActions(s.client.Actions(), "delete"))

			_, err = s.backend.get(ctx, testNamespace, extra.Key)
			require.NoError(t, err)
		})
	}
}

func TestMultipartPromotionPartFailureKeepsWrittenParts(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			ordinary := newTestReleaseWithStatus(rel.Name, 1, helmreleasecommon.StatusDeployed)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, ordinary)))

			partWrites := 0
			s.client.PrependReactor("create", s.backend.gvr().Resource, func(a k8stesting.Action) (bool, runtime.Object, error) {
				if multipartActionObject(t, kind, a).DataKey == multipartChunkKey {
					partWrites++
					if partWrites == 2 {
						return true, nil, assert.AnError
					}
				}

				return false, nil, nil
			})
			err := writeTestOrdinaryRelease(ctx, t, s.storage, rel)
			require.ErrorIs(t, err, assert.AnError)
			require.ErrorContains(t, err, `release "multipart" revision 1`)
			require.ErrorContains(t, err, "retry with the same release payload")

			s.client.ReactionChain = s.client.ReactionChain[1:]

			written := multipartTestPartIdentities(ctx, t, s.backend, rel.Name, rel.Version)
			require.Len(t, written, 1)

			got, err := getTestRelease(ctx, s.storage, rel.Name, 1)
			require.NoError(t, err)
			require.Equal(t, ordinary.Manifest, got.Manifest())

			require.NoError(t, writeTestOrdinaryRelease(ctx, t, s.storage, rel))

			published := multipartTestPartIdentities(ctx, t, s.backend, rel.Name, rel.Version)
			for key, identity := range written {
				assert.Equal(t, identity, published[key], "the persisted part must be reused")
			}

			got, err = getTestRelease(ctx, s.storage, rel.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, rel.Config, got.Config())
			assert.Zero(t, countActions(s.client.Actions(), "delete"))
		})
	}
}

func TestMultipartPromotionRejectsDifferentPart(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			predecessor, write := prepareTestMultipartPromotion(ctx, t, s)

			foreign := *write.parts[1]
			foreign.Body = []byte("another attempt")
			require.NoError(t, s.backend.create(ctx, &foreign))

			_, err := s.backend.publishMultipart(ctx, write, predecessor)
			require.ErrorIs(t, err, ErrReleaseExists)
			require.ErrorContains(t, err, foreign.Key)

			head, err := s.backend.get(ctx, testNamespace, predecessor.Key)
			require.NoError(t, err)
			assert.Equal(t, predecessor.ResourceVersion, head.ResourceVersion, "the ordinary head must not be replaced")

			kept, err := s.backend.get(ctx, testNamespace, foreign.Key)
			require.NoError(t, err)
			assert.Equal(t, foreign.Body, kept.Body)
			assert.Zero(t, countActions(s.client.Actions(), "delete"))
		})
	}
}

func TestMultipartPromotionResumesIdenticalParts(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			predecessor, write := prepareTestMultipartPromotion(ctx, t, s)

			existing := *write.parts[0]
			require.NoError(t, s.backend.create(ctx, &existing))

			head, err := s.backend.publishMultipart(ctx, write, predecessor)
			require.NoError(t, err)
			assert.Equal(t, predecessor.UID, head.UID)
			assert.Equal(t, write.state, mustDecodeMultipartState(t, head))

			reused, err := s.backend.get(ctx, testNamespace, existing.Key)
			require.NoError(t, err)
			assert.Equal(t, existing.ResourceVersion, reused.ResourceVersion)
		})
	}
}

func TestMultipartPromotionRetryAfterLostCommit(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			ordinary := newTestReleaseWithStatus(rel.Name, 1, helmreleasecommon.StatusDeployed)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, ordinary)))

			var delayed *storedObject
			s.client.PrependReactor("update", s.backend.gvr().Resource, func(a k8stesting.Action) (bool, runtime.Object, error) {
				delayed = multipartActionObject(t, kind, a)

				return true, nil, apierrors.NewTimeoutError("promotion pending", 1)
			})
			err := writeTestOrdinaryRelease(ctx, t, s.storage, rel)
			require.True(t, apierrors.IsTimeout(err), "%v", err)
			require.ErrorContains(t, err, `release "multipart" revision 1`)
			require.ErrorContains(t, err, "retry with the same release payload")
			require.NotNil(t, delayed)

			s.client.ReactionChain = s.client.ReactionChain[1:]

			other := multipartTestRelease(t, 1)
			other.Config["attempt"] = "other"
			require.ErrorIs(t, writeTestOrdinaryRelease(ctx, t, s.storage, other), ErrReleaseExists)
			got, err := getTestRelease(ctx, s.storage, rel.Name, 1)
			require.NoError(t, err)
			require.Equal(t, ordinary.Manifest, got.Manifest(), "conflicting parts must not promote the head")
			assert.Zero(t, countActions(s.client.Actions(), "delete"), "parts a delayed promotion may reference must stay")

			written := multipartTestPartIdentities(ctx, t, s.backend, rel.Name, rel.Version)
			require.NoError(t, writeTestOrdinaryRelease(ctx, t, s.storage, rel))
			assert.Equal(t, written, multipartTestPartIdentities(ctx, t, s.backend, rel.Name, rel.Version), "a retry must reuse identical parts")

			err = s.backend.update(ctx, delayed)
			require.True(t, apierrors.IsConflict(err), "stale promotion update returned %v", err)
			got, err = getTestRelease(ctx, s.storage, rel.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, rel.Config, got.Config())
		})
	}
}

func TestMultipartPromotionRetryAfterPartFailure(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			rel := statusGrowthTestRelease(t, testNamespace, "multipart")
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			state := revisionStateFromInfo(rel.Info)
			state.Status = helmreleasecommon.StatusSuperseded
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
			require.Error(t, updateTestRevisionState(ctx, t, s.storage, revisionFromRelease(rel), state))
			s.client.ReactionChain = s.client.ReactionChain[1:]
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, revisionFromRelease(rel), state))
			got, err := getTestRelease(ctx, s.storage, rel.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, rel.Config, got.Config())
			obj, published, err := s.backend.readMultipartState(ctx, revisionFromRelease(rel))
			require.NoError(t, err)
			assert.Equal(t, state.Description, published.Info.Description)

			parts, err := s.backend.multipartMetadata(ctx, rel.Namespace, rel.Name, rel.Version)
			require.NoError(t, err)
			require.NotEmpty(t, parts)
			assertNoMultipartGeneration(t, obj)

			for _, part := range parts {
				assert.Equal(t, "part", part.Labels[multipartRoleLabel], part.Key)
				assertNoMultipartGeneration(t, part)
			}
		})
	}
}

func TestMultipartPublicationFailures(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, failure := range []string{"reservation", "part", "promotion"} {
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

					match = match || failure == "promotion" && action.GetVerb() == "update" && object.DataKey == kubeStorageDataKey
					if match {
						return true, nil, apierrors.NewTimeoutError("injected lost response", 1)
					}

					return false, nil, nil
				})
				err := createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls))
				require.Error(t, err)

				s.client.ReactionChain = s.client.ReactionChain[1:]

				revision := Metadata{Name: rls.Name, Namespace: testNamespace, Version: 1}

				_, _, stateErr := s.backend.readMultipartState(ctx, revision)
				if failure == "reservation" {
					require.ErrorIs(t, stateErr, ErrReleaseNotFound)

					for _, action := range s.client.Actions() {
						if action.GetVerb() == "create" {
							assert.NotEqual(t, multipartChunkKey, multipartActionObject(t, kind, action).DataKey)
						}
					}

					return
				}

				require.ErrorIs(t, stateErr, ErrReleaseNotFound)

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

func TestMultipartPublishReplacesOrdinaryHeadByCAS(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			ordinary := newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusDeployed)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, ordinary)))
			predecessor, err := s.backend.getObjectMetadata(ctx, testNamespace, storageKey(ordinary.Name, 1))
			require.NoError(t, err)

			rls := multipartTestRelease(t, 1)
			obj, err := newStoredObject(testNamespace, rls, storageLabelCreatedAt)
			require.NoError(t, err)
			write, err := s.backend.prepareMultipart(rls, obj)
			require.NoError(t, err)

			concurrent, err := s.backend.get(ctx, testNamespace, predecessor.Key)
			require.NoError(t, err)

			concurrent.Labels["concurrent"] = "write"
			require.NoError(t, s.backend.update(ctx, concurrent))

			_, err = s.backend.publishMultipart(ctx, write, predecessor)
			require.True(t, apierrors.IsConflict(err), "%v", err)
			got, err := getTestRelease(ctx, s.storage, ordinary.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, ordinary.Manifest, got.Manifest())

			head, err := s.backend.publishMultipart(ctx, write, concurrent)
			require.NoError(t, err)
			assert.Equal(t, concurrent.UID, head.UID)
			assert.Equal(t, write.state, mustDecodeMultipartState(t, head))
			assert.Zero(t, countActions(s.client.Actions(), "delete"))
		})
	}
}

func TestMultipartPublishValidatesAdmittedHead(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for name, admit := range map[string]func(t *testing.T, obj *storedObject){
			"status label": func(t *testing.T, obj *storedObject) {
				obj.Labels[storageLabelStatus] = helmreleasecommon.StatusFailed.String()
			},
			"group index": func(t *testing.T, obj *storedObject) {
				editTestHeadBody(t, obj, func(body map[string]any) {
					editTestMultipartReleaseFile(t, body, func(file map[string]any) {
						group := file["groups"].(map[string]any)["resources"].(map[string]any)
						group["partCount"] = group["partCount"].(float64) + 1
					})
				})
			},
		} {
			t.Run(string(kind)+"/"+name, func(t *testing.T) {
				ctx := t.Context()
				s := newTestMultipartStorage(t, kind)
				rls := multipartTestRelease(t, 1)
				s.client.PrependReactor("update", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
					obj := multipartActionObject(t, kind, action)
					if obj.Labels[multipartRoleLabel] != multipartHeadRole {
						return false, nil, nil
					}

					admit(t, obj)

					switch submitted := action.(k8stesting.UpdateAction).GetObject().(type) {
					case *corev1.Secret:
						submitted.Labels, submitted.Data[kubeStorageDataKey] = obj.Labels, obj.Body
					case *corev1.ConfigMap:
						submitted.Labels, submitted.Data[kubeStorageDataKey] = obj.Labels, string(obj.Body)
					}

					return false, nil, nil
				})

				ordinary, err := newStoredObject(testNamespace, rls, storageLabelCreatedAt)
				require.NoError(t, err)
				write, err := s.backend.prepareMultipart(rls, ordinary)
				require.NoError(t, err)

				prepared := write.state

				_, err = s.backend.publishMultipart(ctx, write, nil)
				require.ErrorContains(t, err, "multipart head")
				assert.Same(t, prepared, write.state, "an unverified response must not replace the prepared state")
			})
		}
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
			history, err := BuildHistory(ctx, promoted.Name, s.storage, BuildHistoryOptions{})
			require.NoError(t, err)
			full := multipartTestAccessor(t, promoted)
			require.NoError(t, history.CreateRelease(ctx, NewReleaseFromAccessor(full)))

			promoted.Info.Description = payload[900000:1150000]

			require.NoError(t, history.UpdateReleaseState(ctx, NewReleaseFromAccessor(full), UpdateReleaseStateOptions{KeepDeployedTimestamps: true}))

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

				state := revisionStateFromInfo(rls.Info)
				state.Status = helmreleasecommon.StatusSuperseded
				require.NoError(t, updateTestRevisionState(ctx, t, s.storage, Metadata{Name: rls.Name, Namespace: testNamespace, Version: rls.Version}, state))
				require.NoError(t, s.storage.UpdateLabels(ctx, rls.Name, rls.Version, map[string]string{"owner-marker": "set"}))

				assert.Equal(t, written, multipartTestPartIdentities(ctx, t, s.backend, rls.Name, rls.Version))
			}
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
			assert.Equal(t, "sh.helm.release.v1.multipart.v7", obj.Key)
			assert.Equal(t, multipartHeadRole, obj.Labels[multipartRoleLabel])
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
	require.NoError(t, updateTestRevisionState(ctx, t, s.storage, revisionFromRelease(ordinary), revisionState{Status: helmreleasecommon.StatusSuperseded}))
	old, err := getTestRelease(ctx, s.storage, ordinary.Name, 1)
	require.NoError(t, err)
	assert.Equal(t, "superseded", old.Status())
	assert.Equal(t, ordinary.Manifest, old.Manifest())
}

func TestMultipartWriteDoesNotReuseDeletingPart(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			part := &storedObject{Namespace: testNamespace, Key: "nelm.release.v1.app.v1.resources.part-0", DataKey: multipartChunkKey, Body: []byte("compressed resources")}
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

func mustDecodeMultipartState(t *testing.T, obj *storedObject) *multipartState {
	t.Helper()

	state, err := decodeMultipartState(obj)
	require.NoError(t, err)

	return state
}

func prepareTestMultipartPromotion(ctx context.Context, t *testing.T, s *testKubeStorage) (*storedObject, *multipartWrite) {
	t.Helper()

	rls := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 1, helmreleasecommon.StatusDeployed))))
	predecessor, err := s.backend.getObjectMetadata(ctx, testNamespace, storageKey(rls.Name, 1))
	require.NoError(t, err)

	obj, err := newStoredObject(testNamespace, rls, storageLabelCreatedAt)
	require.NoError(t, err)
	write, err := s.backend.prepareMultipart(rls, obj)
	require.NoError(t, err)

	return predecessor, write
}
