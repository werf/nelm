package release

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

func TestKubeLatestSummariesListBodiesWithoutReadingParts(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			multipart := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, multipart)))

			parts, err := s.backend.multipartMetadata(ctx, testNamespace, multipart.Name, multipart.Version)
			require.NoError(t, err)

			parts = lo.Filter(parts, func(obj *storedObject, _ int) bool {
				return obj.Labels[multipartRoleLabel] == "part"
			})
			require.NotEmpty(t, parts)

			ordinary := newTestReleaseWithStatus("ordinary", 1, helmreleasecommon.StatusDeployed)
			ordinary.Info.Annotations = map[string]string{"source": "ordinary"}
			require.NoError(t, s.backend.create(ctx, newTestStoredObject(t, ordinary)))
			s.client.ClearActions()
			s.metadataClient.ClearActions()

			summaries, err := s.storage.ListLatestSummaries(ctx, ListLatestSummariesOptions{})
			require.NoError(t, err)
			require.Len(t, summaries, 2)
			require.NoError(t, summaries[0].DecodeErr)
			require.NoError(t, summaries[1].DecodeErr)
			assert.Equal(t, "multipart", summaries[0].Revision.Name)
			assert.True(t, summaries[0].Revision.Multipart)
			require.NotNil(t, summaries[0].Summary)
			require.NotNil(t, summaries[0].Summary.Chart)
			assert.Equal(t, "chart", summaries[0].Summary.Chart.Name)
			assert.Equal(t, "ordinary", summaries[1].Revision.Name)
			assert.False(t, summaries[1].Revision.Multipart)
			require.NotNil(t, summaries[1].Summary)
			assert.Equal(t, "ordinary", summaries[1].Summary.Annotations["source"])

			assert.Empty(t, s.metadataClient.Actions())
			require.Len(t, s.client.Actions(), 2)

			for _, action := range s.client.Actions() {
				list, ok := action.(k8stesting.ListAction)
				require.True(t, ok, "expected LIST, got %s", action.GetVerb())

				for _, part := range parts {
					assert.False(t, list.GetListRestrictions().Labels.Matches(labels.Set(part.Labels)), "selector includes %s", part.Key)
				}
			}
		})
	}
}

func TestKubeLatestSummariesRejectMismatchedStateUID(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))

			head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
			require.NoError(t, err)

			head.Labels[multipartStateUIDLabel] = "old-state"
			require.NoError(t, s.backend.update(ctx, head))

			summaries, err := s.storage.ListLatestSummaries(ctx, ListLatestSummariesOptions{})
			require.NoError(t, err)
			require.Len(t, summaries, 1)
			require.ErrorIs(t, summaries[0].DecodeErr, ErrReleaseUndecodable)
			assert.Nil(t, summaries[0].Summary)
		})
	}
}

func TestKubeSummaryListingsPreserveListErrors(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, owner := range []string{storageOwner, multipartOwner} {
			t.Run(string(kind)+"/"+owner, func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)
				cause := apierrors.NewForbidden(s.backend.gvr().GroupResource(), "", errors.New("access denied"))
				s.client.PrependReactor("list", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
					if action.(k8stesting.ListAction).GetListRestrictions().Labels.Matches(labels.Set{storageLabelOwner: owner, storageLabelName: "app"}) {
						return true, nil, fmt.Errorf("list test storage objects: %w", cause)
					}

					return false, nil, nil
				})

				_, err := s.storage.ListLatestSummaries(ctx, ListLatestSummariesOptions{})
				require.ErrorIs(t, err, cause)
				_, err = s.storage.ListRevisionSummaries(ctx, "app", ListRevisionSummariesOptions{})
				require.ErrorIs(t, err, cause)
			})
		}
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
				assert.Zero(t, countActions(s.client.Actions(), "get"))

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

func TestMultipartLatestSummariesSelectAcrossPages(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, test := range []struct {
			name     string
			native   map[int]bool
			selector string
			version  int
			corrupt  bool
			orphan   int
		}{
			{name: "ordinary winner", native: map[int]bool{1: true, 2: true}, version: 3},
			{name: "multipart winner", native: map[int]bool{1: true, 3: true}, version: 3},
			{name: "corrupt winner", native: map[int]bool{1: true, 3: true}, version: 3, corrupt: true},
			{name: "newer state without a head", native: map[int]bool{1: true, 2: true, 3: true}, orphan: 3, version: 2},
			{name: "matches only stale head", native: map[int]bool{1: true}, selector: "team=old"},
			{name: "state beats newer stale head", native: map[int]bool{1: true, 2: true, 3: true}, selector: "team=current", version: 2},
		} {
			t.Run(string(kind)+"/"+test.name, func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)

				var heads, states []*storedObject
				for version := 1; version <= 3; version++ {
					rls := newTestReleaseWithStatus("multipart", version, helmreleasecommon.StatusDeployed)

					rls.Labels = map[string]string{"team": "other"}
					if test.native[version] {
						rls = multipartTestRelease(t, version)

						rls.Labels = map[string]string{"team": "current"}
						if test.selector == "team=current" && version == 3 {
							rls.Labels["team"] = "other"
						}
					}

					require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
					head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, version))
					require.NoError(t, err)

					if test.native[version] {
						state, err := s.backend.get(ctx, testNamespace, multipartStateName(rls.Name, version))
						require.NoError(t, err)

						if test.corrupt && version == 3 {
							state.Body = []byte("invalid state")
						}

						states = append(states, state)

						if test.selector != "" {
							head.Labels["team"] = "old"
							if test.selector == "team=current" && version == 3 {
								head.Labels["team"] = "current"
							}

							require.NoError(t, s.backend.update(ctx, head))
						}
					}

					if version != test.orphan {
						heads = append(heads, head)
					}
				}

				paginateTestKubeBodies(t, s, []*storedObject{heads[0], states[0]}, append(heads[1:], states[1:]...))
				s.client.ClearActions()
				s.metadataClient.ClearActions()

				summaries, err := s.storage.ListLatestSummaries(ctx, ListLatestSummariesOptions{LabelSelector: test.selector})
				require.NoError(t, err)
				assert.Zero(t, countActions(s.metadataClient.Actions(), "list"))
				require.Len(t, s.client.Actions(), 4)

				pages := map[string][]string{}
				for _, action := range s.client.Actions() {
					list, ok := action.(k8stesting.ListActionImpl)
					require.True(t, ok)

					opts := list.GetListOptions()
					pages[opts.LabelSelector] = append(pages[opts.LabelSelector], opts.Continue)
				}

				helmSelector, nelmSelector := "owner=helm", "owner=nelm,"+multipartRoleLabel+"!=part"
				if test.selector != "" {
					helmSelector += "," + test.selector
					nelmSelector += "," + test.selector
				}

				assert.Equal(t, map[string][]string{
					helmSelector: {"", helmSelector + "/next"},
					nelmSelector: {"", nelmSelector + "/next"},
				}, pages)

				if test.version == 0 {
					assert.Empty(t, summaries)

					return
				}

				require.Len(t, summaries, 1)
				assert.Equal(t, test.version, summaries[0].Revision.Version)
				assert.Equal(t, test.native[test.version], summaries[0].Revision.Multipart)

				if test.corrupt {
					require.ErrorIs(t, summaries[0].DecodeErr, ErrReleaseUndecodable)
				} else {
					require.NoError(t, summaries[0].DecodeErr)
					assert.NotNil(t, summaries[0].Summary)
				}
			})
		}
	}
}

func TestKubeLatestSummariesSelectInterleavedOrdinaryRevisions(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)

			revisions := []struct {
				name    string
				version int
			}{{"app", 3}, {"other", 1}, {"app", 1}, {"other", 2}}

			heads := make([]*storedObject, 0, len(revisions))
			for _, revision := range revisions {
				rel := newTestReleaseWithStatus(revision.name, revision.version, helmreleasecommon.StatusDeployed)
				rel.Info.Annotations = map[string]string{"selected": fmt.Sprintf("%s-%d", revision.name, revision.version)}

				heads = append(heads, newTestStoredObject(t, rel))
			}

			paginateTestKubeBodies(t, s, heads[:2], heads[2:])

			summaries, err := s.storage.ListLatestSummaries(ctx, ListLatestSummariesOptions{})
			require.NoError(t, err)
			require.Len(t, summaries, 2)
			require.NoError(t, summaries[0].DecodeErr)
			require.NoError(t, summaries[1].DecodeErr)
			require.NotNil(t, summaries[0].Summary)
			require.NotNil(t, summaries[1].Summary)
			assert.Equal(t, "app-3", summaries[0].Summary.Annotations["selected"])
			assert.Equal(t, "other-2", summaries[1].Summary.Annotations["selected"])
		})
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
			obj, _, err := s.backend.readMultipartState(ctx, revisionFromRelease(rls))
			require.NoError(t, err)

			obj.kubeMeta.DeletionTimestamp = lo.ToPtr(metav1.Now())
			require.NoError(t, s.backend.update(ctx, obj))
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

func TestMultipartHistoryListsSelectedStates(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			empty, err := s.storage.ListRevisionSummaries(ctx, "multipart", ListRevisionSummariesOptions{Limit: 1})
			require.NoError(t, err)
			require.Nil(t, empty)
			assert.Equal(t, 2, countActions(s.metadataClient.Actions(), "list"))
			assert.Empty(t, s.client.Actions())

			for version := 1; version <= 3; version++ {
				rls := multipartTestRelease(t, version)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			}

			for _, limit := range []int{0, 2} {
				s.client.ClearActions()
				s.metadataClient.ClearActions()

				summaries, err := s.storage.ListRevisionSummaries(ctx, "multipart", ListRevisionSummariesOptions{Limit: limit})
				require.NoError(t, err)

				if limit == 0 {
					assert.Equal(t, []int{1, 2, 3}, summaryVersions(t, summaries))
					assert.Empty(t, s.metadataClient.Actions())
					require.Len(t, s.client.Actions(), 2)
				} else {
					assert.Equal(t, []int{2, 3}, summaryVersions(t, summaries))
					assert.Equal(t, 2, countActions(s.metadataClient.Actions(), "list"))
					require.Len(t, s.client.Actions(), 1)
				}

				for _, action := range s.client.Actions() {
					list, ok := action.(k8stesting.ListAction)
					require.True(t, ok)

					selector := list.GetListRestrictions().Labels
					labelsFor := labels.Set{storageLabelOwner: multipartOwner, storageLabelName: "multipart", storageLabelVersion: "1", multipartRoleLabel: "part"}
					assert.False(t, selector.Matches(labelsFor))

					if limit > 0 {
						labelsFor[multipartRoleLabel] = "state"
						assert.False(t, selector.Matches(labelsFor))
					}
				}
			}
		})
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

				selected := revisionFromRelease(rls)
				selected.Multipart = true
				_, err := s.storage.LoadRevisionSummary(ctx, selected)
				require.ErrorIs(t, err, context.Canceled)

				client.ReactionChain = client.ReactionChain[1:]
			}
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

	for _, limit := range []int{0, 2} {
		s.client.ClearActions()
		summaries, err := s.storage.ListRevisionSummaries(ctx, rls.Name, ListRevisionSummariesOptions{Limit: limit})
		require.NoError(t, err)
		assert.Equal(t, []int{1, 2}, summaryVersions(t, summaries))
		assert.Equal(t, 2, countActions(s.client.Actions(), "list"))
		assert.Zero(t, countActions(s.client.Actions(), "get"))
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

	summaries, err = s.storage.ListLatestSummaries(ctx, ListLatestSummariesOptions{})
	require.NoError(t, err)
	require.Len(t, summaries, 1)
	assert.Equal(t, 2, summaries[0].Revision.Version)
	assert.True(t, summaries[0].Revision.PayloadAbsent)
	require.NoError(t, summaries[0].DecodeErr)

	require.NoError(t, s.backend.delete(ctx, testNamespace, multipartStateName(rls.Name, 1)))
	_, err = s.storage.LoadRevisionSummary(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1})
	require.ErrorIs(t, err, ErrReleaseUndecodable)

	summaries, err = s.storage.ListLatestSummaries(ctx, ListLatestSummariesOptions{LabelSelector: "version=1"})
	require.NoError(t, err)
	require.Len(t, summaries, 1)
	require.ErrorIs(t, summaries[0].DecodeErr, ErrReleaseUndecodable)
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

			s.client.ClearActions()

			revisions, err := s.storage.Revisions(ctx, rls.Name)
			require.NoError(t, err)
			require.Len(t, revisions, 1)
			assert.Equal(t, 1, revisions[0].Version)
			assert.True(t, revisions[0].Multipart)

			latest, err := s.storage.LatestRevisions(ctx, LatestRevisionsOptions{})
			require.NoError(t, err)
			require.Len(t, latest, 1)
			assert.Empty(t, s.client.Actions(), "metadata listings must not call the body client")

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

func TestLimitedRevisionSummariesDuringPrune(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, limit := range []int{1, 2} {
			t.Run(fmt.Sprintf("%s/limit=%d", kind, limit), func(t *testing.T) {
				ctx := t.Context()
				s := newTestMultipartStorage(t, kind)
				pruned := multipartTestRelease(t, 2)
				pruned.Info.Status = helmreleasecommon.StatusFailed
				require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, pruned.Name, 1, helmreleasecommon.StatusDeployed)))
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, pruned)))
				state, _, err := s.backend.readMultipartState(ctx, revisionFromRelease(pruned))
				require.NoError(t, err)

				gvr := s.backend.gvr()
				for _, failure := range []error{assert.AnError, apierrors.NewForbidden(gvr.GroupResource(), state.Key, assert.AnError), nil} {
					s.client.PrependReactor("list", gvr.Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
						if !action.(k8stesting.ListAction).GetListRestrictions().Labels.Matches(labels.Set(state.Labels)) {
							return false, nil, nil
						}

						if failure != nil {
							return true, nil, failure
						}

						require.NoError(t, s.client.Tracker().Delete(gvr, pruned.Namespace, storageKey(pruned.Name, 2)))
						require.NoError(t, s.client.Tracker().Delete(gvr, pruned.Namespace, state.Key))

						return false, nil, nil
					})

					s.client.ClearActions()
					s.metadataClient.ClearActions()

					rows, err := s.storage.ListRevisionSummaries(ctx, pruned.Name, ListRevisionSummariesOptions{Limit: limit})
					s.client.ReactionChain = s.client.ReactionChain[1:]

					if failure != nil {
						require.ErrorIs(t, err, failure)
						assert.Equal(t, 2, countActions(s.metadataClient.Actions(), "list"))

						continue
					}

					require.NoError(t, err)
					assert.Equal(t, 2, countActions(s.metadataClient.Actions(), "list"))
					assert.Equal(t, limit, countActions(s.client.Actions(), "list"))
					assert.Zero(t, countActions(s.client.Actions(), "get"))
					assert.Zero(t, countActions(s.metadataClient.Actions(), "get"))

					if limit == 1 {
						require.Equal(t, []RevisionSummary{}, rows)
					} else {
						require.Len(t, rows, 1)
						require.Equal(t, 1, rows[0].Revision.Version)
						require.NoError(t, rows[0].DecodeErr)
						require.NotNil(t, rows[0].Summary)
					}
				}
			})
		}
	}
}
