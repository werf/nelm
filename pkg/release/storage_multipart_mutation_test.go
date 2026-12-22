package release

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stesting "k8s.io/client-go/testing"

	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

func TestDeleteOrdinaryRevisionWithInheritedHeadLabel(t *testing.T) {
	ctx := t.Context()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	obj := newTestStoredObject(t, newTestReleaseWithStatus("app", 2, helmreleasecommon.StatusDeployed))
	obj.Labels[multipartRoleLabel] = multipartHeadRole
	require.NoError(t, s.backend.create(ctx, obj))
	require.NoError(t, s.backend.deleteRevision(ctx, testNamespace, "app", 2, nil, nil))
	_, err := s.backend.get(ctx, testNamespace, obj.Key)
	require.ErrorIs(t, err, ErrReleaseNotFound)
}

func TestFinalizeUninstallPreservesUnprovenPlaceholder(t *testing.T) {
	for _, test := range []string{"foreign object", "tampered attempt"} {
		t.Run(test, func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kubeStorageKindSecret)
			s.client.PrependReactor("update", s.backend.gvr().Resource, func(k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: s.backend.gvr().Resource}, "head", errors.New("injected"))
			})
			require.Error(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, 1))))
			s.client.ReactionChain = s.client.ReactionChain[1:]

			switch test {
			case "foreign object":
				require.NoError(t, s.backend.create(ctx, &storedObject{
					Namespace: testNamespace, Key: "nelm.release.v1.multipart.v1", DataKey: "state.json", Body: []byte("{}"),
					Labels: map[string]string{storageLabelOwner: multipartOwner, storageLabelName: "multipart", storageLabelVersion: "1", multipartRoleLabel: "state"},
				}))
			case "tampered attempt":
				head, err := s.backend.get(ctx, testNamespace, storageKey("multipart", 1))
				require.NoError(t, err)

				head.Labels[multipartPlaceholderLabel] = "1.other"
				require.NoError(t, s.backend.update(ctx, head))
			}

			before := listTestMultipartMetadata(t, s, "multipart")
			s.client.ClearActions()

			require.ErrorContains(t, s.storage.FinalizeUninstall(ctx, "multipart"), "preserving")
			assert.Zero(t, countActions(s.client.Actions(), "delete"))
			after := listTestMultipartMetadata(t, s, "multipart")
			assert.Equal(t, before, after)

			_, err := s.backend.getObjectMetadata(ctx, testNamespace, storageKey("multipart", 1))
			require.NoError(t, err)
		})
	}
}

func TestFinalizeUninstallRemovesOnlyPlaceholders(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, 1))))
			headless := multipartTestPartIdentities(ctx, t, s.backend, "multipart", 1)
			require.NoError(t, s.backend.delete(ctx, testNamespace, storageKey("multipart", 1)))

			s.client.PrependReactor("update", s.backend.gvr().Resource, func(k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: s.backend.gvr().Resource}, "head", errors.New("injected"))
			})
			require.Error(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, 2))))
			s.client.ReactionChain = s.client.ReactionChain[1:]

			placeholder, err := s.backend.getObjectMetadata(ctx, testNamespace, storageKey("multipart", 2))
			require.NoError(t, err)
			require.NotEmpty(t, multipartPlaceholderAttempt(placeholder))
			require.NotEmpty(t, multipartTestPartIdentities(ctx, t, s.backend, "multipart", 2))

			require.NoError(t, s.storage.FinalizeUninstall(ctx, "multipart"))

			_, err = s.backend.getObjectMetadata(ctx, testNamespace, placeholder.Key)
			require.ErrorIs(t, err, ErrReleaseNotFound)
			assert.Empty(t, multipartTestPartIdentities(ctx, t, s.backend, "multipart", 2))
			assert.Equal(t, headless, multipartTestPartIdentities(ctx, t, s.backend, "multipart", 1), "finalization leaves parts without a head to the next creation")
		})
	}
}

func TestMultipartDeleteRemovesHeadBeforeItsParts(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()

			s := newTestMultipartStorage(t, kind)
			for version := 1; version <= 2; version++ {
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, version))))
			}

			parts := multipartTestPartIdentities(ctx, t, s.backend, "multipart", 1)
			require.NotEmpty(t, parts)
			kept := multipartTestPartIdentities(ctx, t, s.backend, "multipart", 2)
			s.client.ClearActions()

			require.NoError(t, deleteTestRevision(ctx, t, s.storage, "multipart", 1))

			var deleted []string
			for _, action := range s.client.Actions() {
				if deletion, ok := action.(k8stesting.DeleteAction); ok {
					deleted = append(deleted, deletion.GetName())
					require.NotNil(t, deletion.GetDeleteOptions().Preconditions)
					assert.NotNil(t, deletion.GetDeleteOptions().Preconditions.UID)
					assert.NotNil(t, deletion.GetDeleteOptions().Preconditions.ResourceVersion)
				}
			}

			require.Len(t, deleted, 1+len(parts))
			assert.Equal(t, storageKey("multipart", 1), deleted[0])
			assert.ElementsMatch(t, slices.Collect(maps.Keys(parts)), deleted[1:])

			objects, err := s.backend.multipartMetadata(ctx, testNamespace, "multipart", 1)
			require.NoError(t, err)
			assert.Empty(t, objects)
			assert.Equal(t, kept, multipartTestPartIdentities(ctx, t, s.backend, "multipart", 2))

			got, err := getTestRelease(ctx, s.storage, "multipart", 2)
			require.NoError(t, err)
			assert.Equal(t, multipartTestRelease(t, 2).Config, got.Config())
		})
	}
}

func TestMultipartDeleteWaitsForHeadRemovalBeforeParts(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, target := range []string{"head", "part"} {
			t.Run(string(kind)+"/"+target, func(t *testing.T) {
				ctx := t.Context()
				s := newTestMultipartStorage(t, kind)
				rls := multipartTestRelease(t, 1)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
				_, state, err := s.backend.readMultipartState(ctx, revisionFromRelease(rls))
				require.NoError(t, err)

				targetName := storageKey(rls.Name, 1)
				if target == "part" {
					targetName = multipartPartName(state, "archive", 0)
				}

				object, err := s.client.Tracker().Get(s.backend.gvr(), testNamespace, targetName)
				require.NoError(t, err)
				meta, err := apimeta.Accessor(object)
				require.NoError(t, err)
				meta.SetFinalizers([]string{"test.nelm.io/hold"})
				require.NoError(t, s.client.Tracker().Update(s.backend.gvr(), object, testNamespace))

				s.client.PrependReactor("delete", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
					if action.(k8stesting.DeleteAction).GetName() != targetName {
						return false, nil, nil
					}

					pending, err := s.client.Tracker().Get(s.backend.gvr(), testNamespace, targetName)
					require.NoError(t, err)
					pendingMeta, err := apimeta.Accessor(pending)
					require.NoError(t, err)

					now := metav1.Now()
					pendingMeta.SetDeletionTimestamp(&now)
					require.NoError(t, s.client.Tracker().Update(s.backend.gvr(), pending, testNamespace))

					return true, nil, nil
				})

				parts := multipartTestPartIdentities(ctx, t, s.backend, rls.Name, 1)
				h, err := BuildHistory(ctx, rls.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
				require.NoError(t, err)

				err = h.DeleteRelease(ctx, rls.Name, 1)

				retained, getErr := s.backend.getObjectMetadata(ctx, testNamespace, targetName)
				require.NoError(t, getErr)
				assert.True(t, retained.deleting)

				if target == "head" {
					require.ErrorContains(t, err, "still pending")
					assert.Equal(t, parts, multipartTestPartIdentities(ctx, t, s.backend, rls.Name, 1))

					return
				}

				require.NoError(t, err)
				assert.Empty(t, historyRevisions(t, h))

				objects, err := s.backend.multipartMetadata(ctx, testNamespace, rls.Name, 1)
				require.NoError(t, err)
				require.Len(t, objects, 1)
				assert.Equal(t, targetName, objects[0].Key)
			})
		}
	}
}

func TestMultipartLabelsCannotResurrectDeletingHead(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			obj, _, err := s.backend.readMultipartState(ctx, revisionFromRelease(rls))
			require.NoError(t, err)

			now := metav1.Now()
			obj.kubeMeta.DeletionTimestamp = &now
			require.NoError(t, s.backend.update(ctx, obj))
			s.client.ClearActions()
			require.ErrorIs(t, s.storage.UpdateLabels(ctx, rls.Name, 1, map[string]string{"user": "new"}), ErrRevisionDeleting)
			require.NoError(t, s.backend.delete(ctx, testNamespace, storageKey(rls.Name, 1)))
			require.ErrorIs(t, s.storage.UpdateLabels(ctx, rls.Name, 1, map[string]string{"user": "new"}), ErrReleaseNotFound)

			assert.Zero(t, countActions(s.metadataClient.Actions(), "patch"))

			for _, action := range s.client.Actions() {
				assert.NotContains(t, []string{"create", "update"}, action.GetVerb())
			}
		})
	}
}

func TestMultipartMetadataUpdateFailureLeavesHeadIntact(t *testing.T) {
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
						state := revisionStateFromInfo(rls.Info)
						state.Status = helmreleasecommon.StatusFailed

						return updateTestRevisionState(ctx, t, s.storage, revision, state)
					case "labels":
						return s.storage.UpdateLabels(ctx, rls.Name, 1, map[string]string{"team": "new"})
					default:
						panic(operation)
					}
				}

				fail := func(action k8stesting.Action) (bool, runtime.Object, error) {
					return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: s.backend.gvr().Resource}, before.Key, errors.New("injected"))
				}

				reactions := &s.client.ReactionChain
				if operation == "labels" {
					s.metadataClient.PrependReactor("patch", s.backend.gvr().Resource, fail)
					reactions = &s.metadataClient.ReactionChain
				} else {
					s.client.PrependReactor("update", s.backend.gvr().Resource, fail)
				}

				require.ErrorContains(t, mutate(), "injected")

				head, err := s.backend.get(ctx, testNamespace, before.Key)
				require.NoError(t, err)
				assert.Equal(t, before.Body, head.Body)
				assert.Equal(t, before.Labels, head.Labels)
				assert.Equal(t, before.ResourceVersion, head.ResourceVersion)

				*reactions = (*reactions)[1:]

				require.NoError(t, mutate())

				data, err := s.storage.LoadRevision(ctx, revision, LoadRevisionOptions{Resources: true})
				require.NoError(t, err)
				assert.Equal(t, rls.Config, data.Config)

				switch operation {
				case "state":
					assert.Equal(t, helmreleasecommon.StatusFailed.String(), data.Revision.Status)
				case "labels":
					assert.Equal(t, "new", data.Labels["team"])
				}
			})
		}
	}
}

func TestMultipartMetadataUpdateRejectsChangedHead(t *testing.T) {
	ctx := t.Context()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
	history, err := BuildHistory(ctx, rls.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)
	revisions := historyRevisions(t, history)
	require.Len(t, revisions, 1)

	require.NoError(t, s.storage.UpdateLabels(ctx, rls.Name, 1, map[string]string{"team": "concurrent"}))
	changed, err := s.backend.getObjectMetadata(ctx, testNamespace, storageKey(rls.Name, 1))
	require.NoError(t, err)

	err = history.UpdateReleaseState(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, rls.Name, 1, helmreleasecommon.StatusFailed)), UpdateReleaseStateOptions{})
	require.Error(t, err)

	observed, err := s.backend.getObjectMetadata(ctx, testNamespace, changed.Key)
	require.NoError(t, err)
	assert.Equal(t, changed.ResourceVersion, observed.ResourceVersion)
	assert.Equal(t, "concurrent", observed.Labels["team"])
}

func TestMultipartOriginAnnotationAloneDoesNotAuthorizeOverwrite(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
	head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
	require.NoError(t, err)
	trueRelease, err := decodeStoredObject(head)
	require.NoError(t, err)

	trueRelease.Manifest = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: real-new-release\n"
	trueRelease.Config = map[string]any{"real": true}
	replacement, err := newStoredObject(testNamespace, trueRelease, storageLabelModifiedAt)
	require.NoError(t, err)

	replacement.Labels[multipartRoleLabel] = multipartHeadRole
	replacement.UID, replacement.ResourceVersion = head.UID, head.ResourceVersion
	require.NoError(t, s.backend.update(ctx, replacement))
	s.client.ClearActions()

	err = updateTestReleaseStatus(ctx, t, s.storage, multipartTestAccessor(t, rls))
	require.ErrorIs(t, err, ErrReleaseUndecodable)
	assert.Zero(t, countActions(s.client.Actions(), "update"))

	observed, err := s.backend.get(ctx, testNamespace, head.Key)
	require.NoError(t, err)
	assert.Equal(t, replacement.ResourceVersion, observed.ResourceVersion)
	decoded, err := decodeStoredObject(observed)
	require.NoError(t, err)
	assert.Equal(t, trueRelease.Manifest, decoded.Manifest)
}

func TestMultipartPreparingMetadataCannotReplaceOrdinaryPayload(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	ordinary := newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusDeployed)
	ordinary.Manifest = "ordinary payload"
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, ordinary)))
	s.client.PrependReactor("create", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		object := multipartActionObject(t, kubeStorageKindSecret, action)
		if strings.Contains(object.Key, ".resources.") {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "secrets"}, object.Key, errors.New("injected"))
		}

		return false, nil, nil
	})
	require.Error(t, writeTestOrdinaryRelease(ctx, t, s.storage, multipartTestRelease(t, 1)))
	s.client.ReactionChain = s.client.ReactionChain[1:]
	require.NoError(t, s.storage.UpdateLabels(ctx, ordinary.Name, 1, map[string]string{"user": "new"}))
	head, err := s.backend.get(ctx, testNamespace, storageKey(ordinary.Name, 1))
	require.NoError(t, err)
	decoded, err := decodeStoredObject(head)
	require.NoError(t, err)
	assert.Equal(t, ordinary.Manifest, decoded.Manifest)
	assert.Equal(t, "new", decoded.Labels["user"])
}

func TestMultipartPruneListsMetadataInOneBoundedPass(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, scenario := range []string{"complete", "over-limit", "failed-page"} {
			t.Run(string(kind)+"/"+scenario, func(t *testing.T) {
				ctx := t.Context()
				s := newTestMultipartStorage(t, kind)

				var heads []*storedObject
				for version := 1; version <= 2; version++ {
					rel := multipartTestRelease(t, version)
					require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
					head, err := s.backend.getObjectMetadata(ctx, testNamespace, storageKey(rel.Name, version))
					require.NoError(t, err)

					heads = append(heads, head)
				}

				metadata, err := BuildHistory(ctx, "multipart", s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
				require.NoError(t, err)

				client := paginateTestMultipartListing(t, s, heads)
				if scenario == "failed-page" {
					delete(client.pages, "next")
				}

				if scenario == "over-limit" {
					ignored := metav1.PartialObjectMetadata{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{
						storageLabelOwner: multipartOwner, storageLabelName: "multipart", storageLabelVersion: "3",
					}}}
					for _, token := range []string{"", "next"} {
						page := client.pages[token]
						page.Items = slices.DeleteFunc(page.Items, func(item metav1.PartialObjectMetadata) bool { return item.Labels[storageLabelOwner] != multipartOwner })
						page.Items = append(page.Items, slices.Repeat([]metav1.PartialObjectMetadata{ignored}, kubeStoragePageSize-len(page.Items))...)
					}

					client.pages["next"].Continue = "over-limit"
					client.pages["over-limit"] = &metav1.PartialObjectMetadataList{Items: []metav1.PartialObjectMetadata{ignored}}
				}

				s.client.ClearActions()

				inventory, err := s.backend.snapshotCleanup(ctx, testNamespace, "multipart")
				if err == nil || errors.Is(err, errMultipartCleanupLimit) {
					err = s.backend.deleteRevision(ctx, testNamespace, "multipart", 1, &metadata.snapshot, inventory)
				}

				_, headErr := s.backend.getObjectMetadata(ctx, testNamespace, storageKey("multipart", 1))
				if scenario == "failed-page" {
					require.ErrorContains(t, err, `unexpected continue token "next"`)
					assert.Zero(t, countActions(s.client.Actions(), "delete"))
					require.NoError(t, headErr)
				} else {
					require.NoError(t, err)
					require.ErrorIs(t, headErr, ErrReleaseNotFound)
				}

				var releaseWide, scoped int
				for _, request := range client.requests {
					if strings.Contains(request.LabelSelector, storageLabelVersion+"=") {
						scoped++
					} else {
						releaseWide++
					}
				}

				if scenario == "over-limit" {
					assert.Equal(t, 3, releaseWide)
					assert.Equal(t, 3, scoped, "the pruned revision is listed alone once the release-wide pass exceeds its limit")
				} else {
					assert.Equal(t, 2, releaseWide)
					assert.Zero(t, scoped)
				}
			})
		}
	}
}

func TestMultipartStateUpdateRewritesOnlyTheHead(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := context.Background()
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			rls.Labels = map[string]string{"team": "core"}
			rls.Info.Annotations = map[string]string{"audit.example/owner": "core"}
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			revision := Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}
			head, before, err := s.backend.readMultipartState(ctx, revision)
			require.NoError(t, err)
			parts := multipartTestPartIdentities(ctx, t, s.backend, rls.Name, 1)
			s.client.ClearActions()

			next := before.Info
			next.Status = helmreleasecommon.StatusFailed
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, revision, next))

			for _, action := range s.client.Actions() {
				if action.GetVerb() == "get" {
					assert.NotContains(t, action.(k8stesting.GetAction).GetName(), ".part-")
				}

				assert.NotEqual(t, "create", action.GetVerb(), "a state update creates no objects")
			}

			assert.Equal(t, 1, countActions(s.client.Actions(), "update"))

			updated, after, err := s.backend.readMultipartState(ctx, revision)
			require.NoError(t, err)
			assert.Equal(t, head.UID, updated.UID)
			assert.Equal(t, before.Groups, after.Groups)
			assert.Equal(t, next, after.Info)
			assert.Equal(t, "core", updated.Labels["team"])
			assert.Equal(t, "core", updated.Annotations["audit.example/owner"])
			assert.Equal(t, parts, multipartTestPartIdentities(ctx, t, s.backend, rls.Name, 1))

			got, err := getTestRelease(ctx, s.storage, rls.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, rls.Config, got.Config())
		})
	}
}

func TestMultipartUnpublishedAttemptRejectsUpdates(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)

	s.client.PrependReactor("update", s.backend.gvr().Resource, func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: s.backend.gvr().Resource}, "head", errors.New("injected"))
	})
	require.Error(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
	s.client.ReactionChain = s.client.ReactionChain[1:]

	placeholder, err := s.backend.getObjectMetadata(ctx, testNamespace, storageKey(rls.Name, 1))
	require.NoError(t, err)
	require.NotEmpty(t, multipartPlaceholderAttempt(placeholder))
	s.client.ClearActions()

	require.ErrorIs(t, s.storage.UpdateLabels(ctx, rls.Name, 1, map[string]string{"user": "new"}), ErrReleaseNotFound)
	require.ErrorIs(t, updateTestReleaseStatus(ctx, t, s.storage, newTestReleaseAccessor(t, rls.Name, 1, helmreleasecommon.StatusFailed)), ErrReleaseNotFound)

	assert.Zero(t, countActions(s.metadataClient.Actions(), "patch"))

	for _, action := range s.client.Actions() {
		assert.NotContains(t, []string{"create", "update", "delete"}, action.GetVerb())
	}
}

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

			state := revisionStateFromInfo(rls.Info)
			state.Status = helmreleasecommon.StatusSuperseded
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}, state))
			head, err := s.backend.get(ctx, testNamespace, obj.Key)
			require.NoError(t, err)
			assert.NotContains(t, head.Annotations, storageAnnotationReleaseVersion)
			assert.Equal(t, "superseded", head.Labels[storageLabelStatus])
		})
	}
}

func TestOrdinaryRevisionCleanupPreservesUnrelatedObject(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			app := &storedObject{
				Namespace: testNamespace,
				Key:       "app-settings",
				Labels:    map[string]string{storageLabelOwner: multipartOwner, storageLabelName: "app", storageLabelVersion: "1"},
			}
			require.NoError(t, s.backend.create(ctx, app))

			rel := newTestReleaseAccessor(t, "app", 1, helmreleasecommon.StatusDeployed)
			require.NoError(t, createTestRevision(ctx, t, s.storage, rel))
			_, err := s.backend.getObjectMetadata(ctx, testNamespace, app.Key)
			require.NoError(t, err)

			require.NoError(t, deleteTestRevision(ctx, t, s.storage, "app", 1))
			_, err = s.backend.getObjectMetadata(ctx, testNamespace, app.Key)
			require.NoError(t, err)

			require.NoError(t, createTestRevision(ctx, t, s.storage, rel))
			require.NoError(t, s.backend.deleteRevision(ctx, testNamespace, "app", 1, nil, nil))
			_, err = s.backend.getObjectMetadata(ctx, testNamespace, app.Key)
			require.NoError(t, err)
		})
	}
}

func TestOrdinaryRevisionDeleteRemovesLeftoverParts(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			ordinary := newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusDeployed)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, ordinary)))
			s.client.PrependReactor("update", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
				if multipartActionObject(t, kind, action).Key == storageKey(ordinary.Name, 1) {
					return true, nil, apierrors.NewTimeoutError("publication outcome unknown", 1)
				}

				return false, nil, nil
			})
			require.Error(t, writeTestOrdinaryRelease(ctx, t, s.storage, multipartTestRelease(t, 1)))
			s.client.ReactionChain = s.client.ReactionChain[1:]
			require.NotEmpty(t, multipartTestPartIdentities(ctx, t, s.backend, ordinary.Name, 1))

			s.client.ClearActions()
			require.NoError(t, deleteTestRevision(ctx, t, s.storage, ordinary.Name, 1))
			assert.Zero(t, countActions(s.client.Actions(), "get"), "an ordinary head is deleted without reading its body")
			assert.Empty(t, multipartTestPartIdentities(ctx, t, s.backend, ordinary.Name, 1))

			_, err := s.backend.getObjectMetadata(ctx, testNamespace, storageKey(ordinary.Name, 1))
			require.ErrorIs(t, err, ErrReleaseNotFound)
		})
	}
}

func TestOrdinaryStateUpdatePromotesToMultipart(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := statusGrowthTestRelease(t, testNamespace, "multipart")
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			head, err := s.backend.getObjectMetadata(ctx, testNamespace, storageKey(rls.Name, 1))
			require.NoError(t, err)

			revision := revisionFromRelease(rls)
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, revision, revisionState{Status: helmreleasecommon.StatusSuperseded}))

			promoted, _, err := s.backend.readMultipartState(ctx, revision)
			require.NoError(t, err)
			assert.Equal(t, head.UID, promoted.UID)

			data, err := s.storage.LoadRevision(ctx, revision, LoadRevisionOptions{Resources: true})
			require.NoError(t, err)
			assert.True(t, testHeadIsMultipart(t, s, rls.Name, 1))
			assert.Equal(t, rls.Info.Description, data.Description)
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

			state := revisionStateFromInfo(rls.Info)
			state.Status = helmreleasecommon.StatusFailed
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}, state))

			for _, action := range s.client.Actions() {
				if action.GetVerb() == "get" {
					require.Equal(t, storageKey(rls.Name, 1), action.(k8stesting.GetAction).GetName(), "unexpected body read")
				}
			}

			assert.Equal(t, 1, countActions(s.client.Actions(), "get"))
			assert.Equal(t, 1, countActions(s.client.Actions(), "update"))
			full, err := getTestRelease(ctx, s.storage, rls.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, helmreleasecommon.StatusFailed.String(), full.Status())
			assert.Equal(t, rls.Manifest, full.Manifest())
			assert.Equal(t, rls.Config, full.Config())
		})
	}
}

func TestRevisionDeletePreservesUnprovenData(t *testing.T) {
	stray := func(version int, key, role, group string) *storedObject {
		return &storedObject{
			Namespace: testNamespace, Key: key, DataKey: multipartChunkKey, Body: []byte("stray"), Binary: true,
			Labels: map[string]string{
				storageLabelOwner: multipartOwner, storageLabelName: "multipart", storageLabelVersion: fmt.Sprint(version),
				multipartRoleLabel: role, multipartGroupLabel: group,
			},
		}
	}

	rewriteHead := func(t *testing.T, s *testKubeStorage, version int, change func(rls *helmrelease.Release, obj *storedObject)) {
		t.Helper()

		head, err := s.backend.get(t.Context(), testNamespace, storageKey("multipart", version))
		require.NoError(t, err)
		rls, err := decodeStoredObject(head)
		require.NoError(t, err)

		change(rls, head)
		head.Body, err = encodeRelease(rls)
		require.NoError(t, err)
		require.NoError(t, s.backend.update(t.Context(), head))
	}

	for _, test := range []struct {
		name    string
		version int
		setup   func(t *testing.T, s *testKubeStorage)
		err     error
		message string
	}{
		{name: "multipart with part beyond its index", version: 1, setup: func(t *testing.T, s *testKubeStorage) {
			require.NoError(t, s.backend.create(t.Context(), stray(1, "nelm.release.v1.multipart.v1.resources.part-99", "part", "resources")))
		}, message: "does not describe"},
		{name: "multipart with state object of the unsupported format", version: 1, setup: func(t *testing.T, s *testKubeStorage) {
			require.NoError(t, s.backend.create(t.Context(), stray(1, "nelm.release.v1.multipart.v1", "state", "")))
		}, message: "does not describe"},
		{name: "copied stub", version: 2, setup: func(t *testing.T, s *testKubeStorage) {
			putTestCopiedMultipartHead(t, s, "multipart", 1, 2)
		}, err: ErrReleaseUndecodable, message: "copied"},
		{name: "corrupt group index", version: 1, setup: func(t *testing.T, s *testKubeStorage) {
			rewriteTestHeadBody(t, s, "multipart", func(body map[string]any) {
				editTestMultipartReleaseFile(t, body, func(file map[string]any) { delete(file, "groups") })
			})
		}, err: ErrReleaseUndecodable},
		{name: "ordinary body with unknown multipart role", version: 2, setup: func(t *testing.T, s *testKubeStorage) {
			obj := newTestStoredObject(t, newTestReleaseWithStatus("multipart", 2, helmreleasecommon.StatusDeployed))
			obj.Labels[multipartRoleLabel] = "unknown"
			require.NoError(t, s.backend.create(t.Context(), obj))
		}, err: ErrReleaseUndecodable},
		{name: "undecodable ordinary body", version: 2, setup: func(t *testing.T, s *testKubeStorage) {
			require.NoError(t, s.backend.create(t.Context(), newUndecodableTestStoredObject(t, testNamespace, "multipart", 2, helmreleasecommon.StatusDeployed)))
		}, message: "decode release head"},
		{name: "placeholder with foreign origin", version: 2, setup: func(t *testing.T, s *testKubeStorage) {
			putTestCopiedMultipartHead(t, s, "multipart", 1, 2)
			rewriteHead(t, s, 2, func(_ *helmrelease.Release, obj *storedObject) { obj.Labels[multipartPlaceholderLabel] = "2.attempt" })
		}, message: "invalid multipart placeholder"},
	} {
		for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
			t.Run(string(kind)+"/"+test.name, func(t *testing.T) {
				ctx := t.Context()
				s := newTestMultipartStorage(t, kind)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, 1))))
				test.setup(t, s)

				before := listTestMultipartMetadata(t, s, "multipart")
				head, err := s.backend.getObjectMetadata(ctx, testNamespace, storageKey("multipart", test.version))
				require.NoError(t, err)

				s.client.ClearActions()

				err = s.backend.deleteRevision(ctx, testNamespace, "multipart", test.version, nil, nil)
				require.Error(t, err)

				if test.err != nil {
					require.ErrorIs(t, err, test.err)
				}

				if test.message != "" {
					require.ErrorContains(t, err, test.message)
				}

				assert.Zero(t, countActions(s.client.Actions(), "delete"))

				after := listTestMultipartMetadata(t, s, "multipart")
				assert.Equal(t, before, after)

				observed, err := s.backend.getObjectMetadata(ctx, testNamespace, head.Key)
				require.NoError(t, err)
				assert.Equal(t, head.ResourceVersion, observed.ResourceVersion)
			})
		}
	}
}

func TestRevisionDeleteRejectsHeadChangedSinceHistoryRead(t *testing.T) {
	ctx := t.Context()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, 1))))
	history, err := BuildHistory(ctx, "multipart", s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)

	require.NoError(t, s.storage.UpdateLabels(ctx, "multipart", 1, map[string]string{"team": "new"}))
	s.client.ClearActions()

	require.ErrorContains(t, history.DeleteRelease(ctx, "multipart", 1), "changed since the history was read")
	assert.Zero(t, countActions(s.client.Actions(), "delete"))
	assert.NotEmpty(t, multipartTestPartIdentities(ctx, t, s.backend, "multipart", 1))
}

func TestRevisionMetadataRejectsNamespaceMismatch(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
	s.client.ClearActions()

	rls.Namespace = "another-namespace"
	rls.Info.Status = helmreleasecommon.StatusFailed
	require.Error(t, updateTestReleaseStatus(ctx, t, s.storage, multipartTestAccessor(t, rls)))
	assert.Empty(t, s.client.Actions())
}

func TestStateUpdateReportsUnreadableAdmittedRevision(t *testing.T) {
	for _, test := range []struct {
		name       string
		release    func(t *testing.T) *helmrelease.Release
		admit      func(labels map[string]string)
		refreshErr string
	}{
		{name: "ordinary-version-removed", release: func(t *testing.T) *helmrelease.Release {
			return newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
		}, admit: func(labels map[string]string) {
			delete(labels, storageLabelVersion)
		}, refreshErr: "inconsistent version label"},
		{name: "ordinary-name-removed", release: func(t *testing.T) *helmrelease.Release {
			return newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusSuperseded)
		}, admit: func(labels map[string]string) {
			delete(labels, storageLabelName)
		}},
		{name: "ordinary-owner-removed", release: func(t *testing.T) *helmrelease.Release {
			return newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
		}, admit: func(labels map[string]string) {
			delete(labels, storageLabelOwner)
		}},
	} {
		for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
			t.Run(string(kind)+"/"+test.name, func(t *testing.T) {
				ctx := t.Context()
				s := newTestMultipartStorage(t, kind)
				rel := test.release(t)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

				history, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
				require.NoError(t, err)

				before := historyRevisions(t, history)
				require.Len(t, before, 1)

				s.client.PrependReactor("update", s.backend.gvr().Resource, func(a k8stesting.Action) (bool, runtime.Object, error) {
					metadata, err := apimeta.Accessor(a.(k8stesting.UpdateAction).GetObject())
					require.NoError(t, err)
					test.admit(metadata.GetLabels())

					return false, nil, nil
				})

				err = history.UpdateReleaseState(ctx, NewReleaseFromAccessor(newTestReleaseAccessor(t, rel.Name, 1, helmreleasecommon.StatusFailed)), UpdateReleaseStateOptions{})

				require.ErrorContains(t, err, "does not match updated revision")

				if test.refreshErr != "" {
					_, err = history.Revisions(ctx)
					require.ErrorContains(t, err, test.refreshErr)

					return
				}

				assert.Equal(t, coldHistoryRevisions(t, s.storage, rel.Name), historyRevisions(t, history))
			})
		}
	}
}

func TestStorageMutationFidelity(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind)+"/promotion", func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			rls.Info.Annotations = map[string]string{"team": "legacy"}
			obj := newTestStoredObject(t, rls)
			obj.Body = encodeHelmRelease(t, rls)
			obj.Annotations = map[string]string{"team": "other"}
			require.NoError(t, s.backend.create(ctx, obj))
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, revisionFromRelease(rls), revisionStateFromInfo(rls.Info)))
			got, err := s.storage.LoadRevisionSummary(ctx, revisionFromRelease(rls))
			require.NoError(t, err)
			assert.Equal(t, "legacy", got.Annotations["team"])
		})
		t.Run(string(kind)+"/promotion with unknown fields", func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			obj := newTestStoredObject(t, rls)
			editTestHeadBody(t, obj, func(body map[string]any) {
				body["info"].(map[string]any)["extension"] = true
			})
			require.NoError(t, s.backend.create(ctx, obj))
			s.client.ClearActions()

			history, err := BuildHistory(ctx, rls.Name, s.storage, BuildHistoryOptions{})
			require.NoError(t, err)
			err = s.backend.promoteOrdinaryRevision(ctx, obj, &history.snapshot)
			require.ErrorContains(t, err, "without losing stored fields")
			assert.Zero(t, countActions(s.client.Actions(), "create"))
			assert.Zero(t, countActions(s.client.Actions(), "update"))
		})
		t.Run(string(kind)+"/foreign", func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			obj := newTestStoredObject(t, rls)
			obj.Key = "app-settings"
			obj.Labels[storageLabelVersion] = "1.2.3"
			require.NoError(t, s.backend.create(ctx, obj))
			revs, err := s.storage.Revisions(ctx, rls.Name)
			require.NoError(t, err)
			assert.Len(t, revs, 1)
		})
	}
}
