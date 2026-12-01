package release

import (
	"context"
	"errors"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

func TestKubeLatestSummariesDetectChangedBody(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, layout := range []string{"ordinary", "multipart"} {
			for _, field := range []string{"uid", "resource-version"} {
				t.Run(string(kind)+"/"+layout+"/"+field, func(t *testing.T) {
					s := newTestMultipartStorage(t, kind)
					rls := newTestReleaseWithStatus(layout, 1, helmreleasecommon.StatusDeployed)

					key := storageKey(rls.Name, 1)
					if layout == "multipart" {
						rls = multipartTestRelease(t, 1)
						key = multipartStateName(rls.Name, 1)
					}

					require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
					s.client.ClearActions()
					s.client.PrependReactor("get", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
						if action.(k8stesting.GetAction).GetName() != key {
							return false, nil, nil
						}

						obj, err := s.client.Tracker().Get(s.backend.gvr(), testNamespace, key)
						require.NoError(t, err)

						obj = obj.DeepCopyObject()
						meta, err := apimeta.Accessor(obj)
						require.NoError(t, err)

						if field == "uid" {
							meta.SetUID("replacement")
						} else {
							meta.SetResourceVersion("12345")
						}

						return true, obj, nil
					})

					summaries, err := s.storage.ListLatestSummaries(ctx, ListLatestSummariesOptions{})
					require.NoError(t, err)
					require.Len(t, summaries, 1)
					assert.Equal(t, 1, countActions(s.client.Actions(), "get"))
					assert.Equal(t, rls.Name, summaries[0].Revision.Name)
					assert.Nil(t, summaries[0].Summary)
					require.ErrorContains(t, summaries[0].DecodeErr, key)
					require.ErrorContains(t, summaries[0].DecodeErr, testNamespace+"/"+rls.Name)
					require.ErrorContains(t, summaries[0].DecodeErr, "retry reading")
					assert.NotErrorIs(t, summaries[0].DecodeErr, ErrReleaseUndecodable)
				})
			}
		}
	}
}

func TestKubeLatestSummariesPreserveBodyGetErrors(t *testing.T) {
	ctx := t.Context()
	s := newTestMultipartStorage(t, kubeStorageKindConfigMap)
	rls := newTestReleaseWithStatus("ordinary", 1, helmreleasecommon.StatusDeployed)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))

	key := storageKey(rls.Name, 1)

	transport := errors.New("connection reset")
	forbidden := apierrors.NewForbidden(s.backend.gvr().GroupResource(), key, errors.New("access denied"))

	notFound := apierrors.NewNotFound(s.backend.gvr().GroupResource(), key)
	for _, test := range []struct {
		cause error
		want  error
	}{
		{cause: forbidden, want: forbidden},
		{cause: transport, want: transport},
		{cause: notFound, want: ErrReleaseNotFound},
	} {
		s.client.PrependReactor("get", s.backend.gvr().Resource, func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, test.cause
		})
		_, err := s.storage.ListLatestSummaries(ctx, ListLatestSummariesOptions{})
		require.ErrorIs(t, err, test.want)
		require.ErrorContains(t, err, testNamespace+"/"+rls.Name)
		require.ErrorContains(t, err, key)
		assert.NotErrorIs(t, err, ErrReleaseUndecodable)
	}
}

func TestKubeListingsKeepDeletingRevisions(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			healthy := newTestReleaseWithStatus("healthy", 1, helmreleasecommon.StatusDeployed)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, healthy)))

			other := newTestRelease("other-ns", "another", 1, helmreleasecommon.StatusDeployed)
			require.NoError(t, createTestRevision(ctx, t, newReleaseStorage(other.Namespace, s.backend, 0), multipartTestAccessor(t, other)))

			head, state := multipartTestRelease(t, 1), multipartTestRelease(t, 1)
			head.Name, state.Name = "held-head", "held-state"
			ordinary := newTestReleaseWithStatus("held-ordinary", 1, helmreleasecommon.StatusDeployed)

			deletingKeys := map[string]string{
				ordinary.Name: storageKey(ordinary.Name, 1),
				head.Name:     storageKey(head.Name, 1),
				state.Name:    multipartStateName(state.Name, 1),
			}
			for _, held := range []*helmrelease.Release{ordinary, head, state} {
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, held)))
				key := deletingKeys[held.Name]
				obj, err := s.backend.get(ctx, testNamespace, key)
				require.NoError(t, err)

				obj.kubeMeta.DeletionTimestamp = lo.ToPtr(metav1.Now())
				obj.kubeMeta.Finalizers = []string{"test.nelm.io/hold"}
				require.NoError(t, s.backend.update(ctx, obj))
			}

			for _, namespace := range []string{testNamespace, ""} {
				storage := newReleaseStorage(namespace, s.backend, 0)

				wantHealthy := 1
				if namespace == "" {
					wantHealthy = 2
				}

				s.client.ClearActions()

				revisions, err := storage.LatestRevisions(ctx, LatestRevisionsOptions{SkipAnnotations: true})
				require.NoError(t, err)
				require.Len(t, revisions, wantHealthy+len(deletingKeys))
				assert.Empty(t, s.client.Actions())

				for _, revision := range revisions {
					_, deleting := deletingKeys[revision.Name]
					assert.Equal(t, deleting, revision.Deleting)
					assert.Equal(t, 1, revision.Version)
					assert.NotEmpty(t, revision.Namespace)
				}

				summaries, err := storage.ListLatestSummaries(ctx, ListLatestSummariesOptions{})
				require.NoError(t, err)
				require.Len(t, summaries, len(revisions))
				assert.Equal(t, wantHealthy, countActions(s.client.Actions(), "get"))

				for i, summary := range summaries {
					assert.Equal(t, revisions[i].Name, summary.Revision.Name)

					if key, deleting := deletingKeys[summary.Revision.Name]; deleting {
						assert.True(t, summary.Revision.Deleting)
						assert.Nil(t, summary.Summary)
						require.ErrorIs(t, summary.DecodeErr, ErrRevisionDeleting)
						require.ErrorContains(t, summary.DecodeErr, key)
					} else {
						require.NoError(t, summary.DecodeErr)
						assert.NotNil(t, summary.Summary)
					}
				}
			}

			for name, key := range deletingKeys {
				for _, version := range []int{0, 1} {
					_, err := getTestRelease(ctx, s.storage, name, version)
					require.ErrorIs(t, err, ErrRevisionDeleting)
					require.ErrorContains(t, err, key)
				}

				_, err := s.storage.LoadRevisionSummary(ctx, Revision{Name: name, Namespace: testNamespace, Version: 1})
				require.ErrorIs(t, err, ErrRevisionDeleting)
				require.ErrorContains(t, err, key)
			}
		})
	}
}

func TestMultipartLatestSummariesReadOnlyWinningState(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, test := range []struct {
			name       string
			native     map[int]bool
			selector   string
			corrupt    bool
			stateReads int
		}{
			{name: "ordinary winner", native: map[int]bool{1: true, 2: true}},
			{name: "multipart winner", native: map[int]bool{1: true, 3: true}, stateReads: 1},
			{name: "corrupt winner", native: map[int]bool{1: true, 3: true}, corrupt: true, stateReads: 1},
			{name: "filtered stale guard", native: map[int]bool{1: true}, selector: "team=old"},
		} {
			t.Run(string(kind)+"/"+test.name, func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)

				var heads []*storedObject
				for version := 1; version <= 3; version++ {
					status := helmreleasecommon.StatusSuperseded
					if version == 3 {
						status = helmreleasecommon.StatusDeployed
					}

					rls := newTestReleaseWithStatus("multipart", version, status)

					rls.Labels = map[string]string{"team": "other"}
					if test.native[version] {
						rls = multipartTestRelease(t, version)
						rls.Info.Status = status
						rls.Labels = map[string]string{"team": "current"}
					}

					require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
					head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, version))
					require.NoError(t, err)

					if test.selector != "" && test.native[version] {
						head.Labels["team"] = "old"
						require.NoError(t, s.backend.update(ctx, head))
					}

					heads = append(heads, head)
				}

				if test.corrupt {
					obj, _, err := s.backend.readMultipartState(ctx, Revision{Name: "multipart", Namespace: testNamespace, Version: 3})
					require.NoError(t, err)

					obj.Body = []byte("invalid state")
					require.NoError(t, s.backend.update(ctx, obj))
				}

				metadataClient := paginateTestMultipartListing(t, s, heads)
				s.client.ClearActions()
				summaries, err := s.storage.ListLatestSummaries(ctx, ListLatestSummariesOptions{LabelSelector: test.selector})
				require.NoError(t, err)
				require.Len(t, metadataClient.requests, 4)
				assert.Zero(t, countActions(s.client.Actions(), "list"))

				expectedReads := test.stateReads
				if test.selector == "" && !test.native[3] {
					expectedReads++
				}

				assert.Equal(t, expectedReads, countActions(s.client.Actions(), "get"))

				for _, action := range s.client.Actions() {
					if action.GetVerb() == "get" {
						expected := storageKey("multipart", 3)
						if test.native[3] {
							expected = multipartStateName("multipart", 3)
						}

						assert.Equal(t, expected, action.(k8stesting.GetAction).GetName())
					}
				}

				if test.selector != "" {
					assert.Empty(t, summaries)

					return
				}

				require.Len(t, summaries, 1)
				assert.Equal(t, 3, summaries[0].Revision.Version)

				if test.corrupt {
					require.ErrorIs(t, summaries[0].DecodeErr, ErrReleaseUndecodable)
					assert.Nil(t, summaries[0].Summary)
				} else {
					require.NoError(t, summaries[0].DecodeErr)
					assert.NotNil(t, summaries[0].Summary)
				}
			})
		}
	}
}

func TestDeletingRevisionOnlyAffectsSelectedResults(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			rls.Labels = map[string]string{"team": "blue"}
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			newer := newTestReleaseWithStatus(rls.Name, 2, helmreleasecommon.StatusDeployed)
			newer.Labels = map[string]string{"team": "red"}
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newer)))

			other := newTestReleaseWithStatus("healthy", 1, helmreleasecommon.StatusDeployed)
			other.Labels = map[string]string{"team": "red"}
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, other)))
			obj, state, err := s.backend.readMultipartState(ctx, revisionFromRelease(rls))
			require.NoError(t, err)

			state.Deleting = true
			_, err = s.backend.changeMultipartState(ctx, obj, state)
			require.NoError(t, err)
			latest, err := getTestRelease(ctx, s.storage, rls.Name, 0)
			require.NoError(t, err)
			assert.Equal(t, 2, latest.Version())

			revs, err := s.storage.LatestRevisions(ctx, LatestRevisionsOptions{LabelSelector: "team=red"})
			require.NoError(t, err)
			assert.Len(t, revs, 2)

			sums, err := s.storage.ListLatestSummaries(ctx, ListLatestSummariesOptions{LabelSelector: "team=red"})
			require.NoError(t, err)
			assert.Len(t, sums, 2)
			sums, err = s.storage.ListRevisionSummaries(ctx, rls.Name, ListRevisionSummariesOptions{Limit: 1})
			require.NoError(t, err)
			require.Len(t, sums, 1)
			assert.Equal(t, 2, sums[0].Revision.Version)

			revs, err = s.storage.LatestRevisions(ctx, LatestRevisionsOptions{LabelSelector: "team=blue"})
			require.NoError(t, err)
			require.Len(t, revs, 1)
			assert.Equal(t, 1, revs[0].Version)
			assert.True(t, revs[0].Deleting)

			sums, err = s.storage.ListLatestSummaries(ctx, ListLatestSummariesOptions{LabelSelector: "team=blue"})
			require.NoError(t, err)
			require.Len(t, sums, 1)
			assert.Equal(t, revs[0], sums[0].Revision)
			require.ErrorIs(t, sums[0].DecodeErr, ErrRevisionDeleting)
		})
	}
}

func TestMultipartLinkRequiresSameIdentity(t *testing.T) {
	state := &storedObject{UID: "server-uid", Namespace: "team", Key: multipartStateName("app", 1), Labels: map[string]string{"owner": "nelm", "name": "app", "version": "1", multipartRoleLabel: "state"}}
	for _, test := range []struct {
		namespace, name, version, uid string
		matched                       bool
	}{
		{namespace: "team", name: "app", version: "1", uid: "server-uid", matched: true}, {namespace: "other", name: "app", version: "1", uid: "server-uid", matched: false}, {namespace: "team", name: "other", version: "1", uid: "server-uid", matched: false}, {namespace: "team", name: "app", version: "2", uid: "server-uid", matched: false}, {namespace: "team", name: "app", version: "1", uid: "", matched: false}, {namespace: "team", name: "app", version: "1", uid: "other", matched: false},
	} {
		head := &storedObject{Namespace: test.namespace, Key: "sh.helm.release.v1." + test.name + ".v" + test.version, Labels: map[string]string{"name": test.name, "version": test.version, "owner": "helm", multipartStateUIDLabel: test.uid}}
		assert.Equal(t, test.matched, linkedMultipartHead(head, state))
	}
}

func TestMultipartSummaryAPIErrors(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))

			for _, key := range []string{multipartStateName(rls.Name, 1), storageKey(rls.Name, 1)} {
				client := &s.client.Fake
				if key == storageKey(rls.Name, 1) {
					client = &s.metadataClient.Fake
				}

				client.PrependReactor("get", s.backend.gvr().Resource, func(a k8stesting.Action) (bool, runtime.Object, error) {
					if a.(k8stesting.GetAction).GetName() == key {
						return true, nil, context.Canceled
					}

					return false, nil, nil
				})

				if key == multipartStateName(rls.Name, 1) {
					_, err := s.storage.ListRevisionSummaries(ctx, rls.Name, ListRevisionSummariesOptions{})
					require.ErrorIs(t, err, context.Canceled)
					_, err = s.storage.ListLatestSummaries(ctx, ListLatestSummariesOptions{})
					require.ErrorIs(t, err, context.Canceled)
				}

				selected := revisionFromRelease(rls)
				selected.Multipart = true
				_, err := s.storage.LoadRevisionSummary(ctx, selected)
				require.ErrorIs(t, err, context.Canceled)

				client.ReactionChain = client.ReactionChain[1:]
			}
		})
	}
}

func TestMultipartRevisionMetadataNeverLoadsBodies(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := context.Background()
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			s.client.ClearActions()

			revisions, err := s.storage.Revisions(ctx, rls.Name)
			require.NoError(t, err)
			require.Len(t, revisions, 1)
			assert.Equal(t, 1, revisions[0].Version)

			latest, err := s.storage.LatestRevisions(ctx, LatestRevisionsOptions{})
			require.NoError(t, err)
			require.Len(t, latest, 1)
			assert.Empty(t, s.client.Actions(), "metadata listings must not call the body client")
		})
	}
}

func TestMultipartAuthoritativeSelectorAndSummary(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindConfigMap)
	rls := multipartTestRelease(t, 1)
	rls.Labels = map[string]string{"team": "a"}
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
	head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
	require.NoError(t, err)

	head.Labels["team"], head.Labels["status"] = "wrong", "uninstalling"
	require.NoError(t, s.backend.update(ctx, head))

	ordinary := newTestReleaseWithStatus(rls.Name, 2, helmreleasecommon.StatusDeployed)
	ordinary.Labels = map[string]string{"team": "b", multipartRoleLabel: "part"}
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, ordinary)))
	require.NoError(t, writeTestOrdinaryRelease(ctx, t, s.storage, ordinary))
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

func TestMultipartSummaryDiagnosesLostStateAndCopiedStub(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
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

func TestForeignNelmObjectsDoNotBreakReleaseListings(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))

			for key, labels := range map[string]map[string]string{
				"nelm.release.v1.backup": {storageLabelOwner: multipartOwner, multipartRoleLabel: "state", storageLabelName: rls.Name},
				"backup-state":           {storageLabelOwner: multipartOwner, multipartRoleLabel: "state", storageLabelName: rls.Name},
				"application-config":     {storageLabelOwner: multipartOwner},
				"application-values":     {storageLabelOwner: multipartOwner, storageLabelName: rls.Name, storageLabelVersion: "invalid"},
				"application-state":      {storageLabelOwner: multipartOwner, storageLabelName: rls.Name, storageLabelVersion: "2"},
			} {
				require.NoError(t, s.backend.create(ctx, &storedObject{Namespace: testNamespace, Key: key, DataKey: "settings", Body: []byte("settings"), Labels: labels}))
			}

			revisions, err := s.storage.Revisions(ctx, rls.Name)
			require.NoError(t, err)
			require.Len(t, revisions, 1)

			latest, err := s.storage.LatestRevisions(ctx, LatestRevisionsOptions{})
			require.NoError(t, err)
			require.Len(t, latest, 1)

			summaries, err := s.storage.ListLatestSummaries(ctx, ListLatestSummariesOptions{})
			require.NoError(t, err)
			require.Len(t, summaries, 1)
			require.NoError(t, summaries[0].DecodeErr)

			history, err := s.storage.ListRevisionSummaries(ctx, rls.Name, ListRevisionSummariesOptions{})
			require.NoError(t, err)
			require.Len(t, history, 1)
			require.NoError(t, history[0].DecodeErr)
		})
	}
}

func TestMalformedMultipartStateStillBreaksListing(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			state, _, err := s.backend.readMultipartState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1})
			require.NoError(t, err)
			delete(state.Labels, multipartRoleLabel)
			require.NoError(t, s.backend.update(ctx, state))
			_, err = s.storage.LatestRevisions(ctx, LatestRevisionsOptions{})
			require.Error(t, err)

			state.Labels[multipartRoleLabel] = "part"
			require.NoError(t, s.backend.update(ctx, state))
			_, err = s.storage.LatestRevisions(ctx, LatestRevisionsOptions{})
			require.ErrorContains(t, err, state.Key)
		})
	}
}
