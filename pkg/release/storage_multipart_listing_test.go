package release

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	chartv2 "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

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
			require.Len(t, s.client.Actions(), 1)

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

func TestKubeLatestSummariesSelectInterleavedOrdinaryRevisions(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)

			revisions := []struct {
				name    string
				version int
			}{{name: "app", version: 3}, {name: "other", version: 1}, {name: "app", version: 1}, {name: "other", version: 2}}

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

func TestKubeListingsKeepDeletingRevisions(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			healthy := newTestReleaseWithStatus("healthy", 1, helmreleasecommon.StatusDeployed)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, healthy)))

			other := newTestRelease("other-ns", "another", 1, helmreleasecommon.StatusDeployed)
			require.NoError(t, createTestRevision(ctx, t, newReleaseStorage(other.Namespace, s.backend, 0), multipartTestAccessor(t, other)))

			head := multipartTestRelease(t, 1)
			head.Name = "held-head"
			ordinary := newTestReleaseWithStatus("held-ordinary", 1, helmreleasecommon.StatusDeployed)

			deletingKeys := map[string]string{
				ordinary.Name: storageKey(ordinary.Name, 1),
				head.Name:     storageKey(head.Name, 1),
			}
			for _, held := range []*helmrelease.Release{ordinary, head} {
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

func TestKubeSummaryListingsPreserveListErrors(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, owner := range []string{storageOwner} {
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

func TestLimitedRevisionSummariesDetectChangedBody(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, change := range []string{"none", "uid", "resourceVersion"} {
			t.Run(fmt.Sprintf("%s/%s", kind, change), func(t *testing.T) {
				ctx := t.Context()
				s := newTestMultipartStorage(t, kind)
				changed := multipartTestRelease(t, 2)
				changed.Info.Status = helmreleasecommon.StatusFailed
				require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, changed.Name, 1, helmreleasecommon.StatusDeployed)))
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, changed)))
				head, _, err := s.backend.readMultipartState(ctx, revisionFromRelease(changed))
				require.NoError(t, err)

				gvr := s.backend.gvr()
				s.client.PrependReactor("list", gvr.Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
					if change == "none" || !action.(k8stesting.ListAction).GetListRestrictions().Labels.Matches(labels.Set(head.Labels)) {
						return false, nil, nil
					}

					tracked, err := s.client.Tracker().Get(gvr, changed.Namespace, head.Key)
					require.NoError(t, err)

					meta := tracked.(metav1.Object)
					if change == "uid" {
						meta.SetUID("replacement")
					} else {
						meta.SetResourceVersion("changed")
					}

					require.NoError(t, s.client.Tracker().Update(gvr, tracked, changed.Namespace))

					return false, nil, nil
				})
				s.client.ClearActions()
				s.metadataClient.ClearActions()

				rows, err := s.storage.ListRevisionSummaries(ctx, changed.Name, ListRevisionSummariesOptions{Limit: 2})
				require.NoError(t, err)
				assert.Equal(t, 1, countActions(s.metadataClient.Actions(), "list"))
				assert.Equal(t, 1, countActions(s.client.Actions(), "list"))
				assert.Zero(t, countActions(s.client.Actions(), "get"))
				assert.Zero(t, countActions(s.metadataClient.Actions(), "get"))

				require.Len(t, rows, 2)
				rows = lo.Filter(rows, func(row RevisionSummary, _ int) bool { return row.Revision.Version == 2 })
				require.Len(t, rows, 1)
				assert.Equal(t, changed.Name, rows[0].Revision.Name)
				assert.Equal(t, changed.Namespace, rows[0].Revision.Namespace)
				assert.Equal(t, helmreleasecommon.StatusFailed.String(), rows[0].Revision.Status)
				assert.True(t, rows[0].Revision.Multipart)

				if change == "none" {
					require.NoError(t, rows[0].DecodeErr)
					require.NotNil(t, rows[0].Summary)

					return
				}

				require.ErrorContains(t, rows[0].DecodeErr, "changed since its metadata was read")
				require.ErrorContains(t, rows[0].DecodeErr, head.Key)
				assert.Nil(t, rows[0].Summary)
			})
		}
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
				head, _, err := s.backend.readMultipartState(ctx, revisionFromRelease(pruned))
				require.NoError(t, err)

				gvr := s.backend.gvr()
				for _, failure := range []error{assert.AnError, apierrors.NewForbidden(gvr.GroupResource(), head.Key, assert.AnError), nil} {
					s.client.PrependReactor("list", gvr.Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
						if !action.(k8stesting.ListAction).GetListRestrictions().Labels.Matches(labels.Set(head.Labels)) {
							return false, nil, nil
						}

						if failure != nil {
							return true, nil, failure
						}

						require.NoError(t, s.client.Tracker().Delete(gvr, pruned.Namespace, head.Key))

						return false, nil, nil
					})

					s.client.ClearActions()
					s.metadataClient.ClearActions()

					rows, err := s.storage.ListRevisionSummaries(ctx, pruned.Name, ListRevisionSummariesOptions{Limit: limit})
					s.client.ReactionChain = s.client.ReactionChain[1:]

					if failure != nil {
						require.ErrorIs(t, err, failure)
						assert.Equal(t, 1, countActions(s.metadataClient.Actions(), "list"))

						continue
					}

					require.NoError(t, err)
					assert.Equal(t, 1, countActions(s.metadataClient.Actions(), "list"))
					assert.Equal(t, 1, countActions(s.client.Actions(), "list"))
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

func TestMalformedMultipartHeadRoleBreaksListing(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
			require.NoError(t, err)

			head.Labels[multipartRoleLabel] = "part"
			require.NoError(t, s.backend.update(ctx, head))

			_, err = s.storage.LatestRevisions(ctx, LatestRevisionsOptions{})
			require.ErrorIs(t, err, ErrReleaseUndecodable)
			require.ErrorContains(t, err, head.Key)
		})
	}
}

func TestMultipartHeadLabelsSelectRevisions(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindConfigMap)
	rls := multipartTestRelease(t, 1)
	rls.Labels = map[string]string{"team": "a"}
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))

	ordinary := newTestReleaseWithStatus(rls.Name, 2, helmreleasecommon.StatusDeployed)
	ordinary.Labels = map[string]string{"team": "b"}
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, ordinary)))

	latest, err := s.storage.LatestRevisions(ctx, LatestRevisionsOptions{LabelSelector: "team=a,status=deployed"})
	require.NoError(t, err)
	require.Len(t, latest, 1)
	assert.Equal(t, 1, latest[0].Version)
	assert.True(t, latest[0].Multipart)

	head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
	require.NoError(t, err)

	head.Labels["team"] = "c"
	require.NoError(t, s.backend.update(ctx, head))

	latest, err = s.storage.LatestRevisions(ctx, LatestRevisionsOptions{LabelSelector: "team=a"})
	require.NoError(t, err)
	assert.Empty(t, latest)

	for _, limit := range []int{0, 2} {
		s.client.ClearActions()
		summaries, err := s.storage.ListRevisionSummaries(ctx, rls.Name, ListRevisionSummariesOptions{Limit: limit})
		require.NoError(t, err)
		assert.Equal(t, []int{1, 2}, summaryVersions(t, summaries))
		assert.Equal(t, 1, countActions(s.client.Actions(), "list"))
		assert.Zero(t, countActions(s.client.Actions(), "get"))
		assert.True(t, summaries[0].Revision.Multipart)
		assert.False(t, summaries[1].Revision.Multipart)
	}
}

func TestMultipartHistoryListsOnlyHeads(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			empty, err := s.storage.ListRevisionSummaries(ctx, "multipart", ListRevisionSummariesOptions{Limit: 1})
			require.NoError(t, err)
			require.Nil(t, empty)
			assert.Equal(t, 1, countActions(s.metadataClient.Actions(), "list"))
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

				for _, summary := range summaries {
					require.NoError(t, summary.DecodeErr)
					assert.True(t, summary.Revision.Multipart)
				}

				if limit == 0 {
					assert.Equal(t, []int{1, 2, 3}, summaryVersions(t, summaries))
					assert.Empty(t, s.metadataClient.Actions())
				} else {
					assert.Equal(t, []int{2, 3}, summaryVersions(t, summaries))
					assert.Equal(t, 1, countActions(s.metadataClient.Actions(), "list"))
				}

				require.Len(t, s.client.Actions(), 1)

				for _, action := range s.client.Actions() {
					list, ok := action.(k8stesting.ListAction)
					require.True(t, ok)

					selector := list.GetListRestrictions().Labels
					assert.False(t, selector.Matches(labels.Set{storageLabelOwner: multipartOwner, storageLabelName: "multipart", storageLabelVersion: "1", multipartRoleLabel: "part"}))
				}
			}
		})
	}
}

func TestMultipartLatestSummariesSelectAcrossPages(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, test := range []struct {
			name      string
			native    map[int]bool
			selector  string
			version   int
			multipart bool
			corrupt   bool
		}{
			{name: "ordinary winner", native: map[int]bool{1: true, 2: true}, version: 3},
			{name: "multipart winner", native: map[int]bool{1: true, 3: true}, version: 3, multipart: true},
			{name: "corrupt winner", native: map[int]bool{1: true, 3: true}, version: 3, corrupt: true},
			{name: "selector skips newer head", native: map[int]bool{1: true, 2: true, 3: true}, selector: "team=current", version: 2, multipart: true},
			{name: "selector matches nothing", native: map[int]bool{1: true}, selector: "team=old"},
		} {
			t.Run(string(kind)+"/"+test.name, func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)

				var heads []*storedObject
				for version := 1; version <= 3; version++ {
					rls := newTestReleaseWithStatus("multipart", version, helmreleasecommon.StatusDeployed)

					rls.Labels = map[string]string{"team": "other"}
					if test.native[version] {
						rls = multipartTestRelease(t, version)

						rls.Labels = map[string]string{"team": "current"}
						if version == 3 {
							rls.Labels["team"] = "other"
						}
					}

					require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
					head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, version))
					require.NoError(t, err)

					if test.corrupt && version == 3 {
						head.Body = []byte("invalid head")
					}

					if test.selector == "" || head.Labels["team"] == strings.TrimPrefix(test.selector, "team=") {
						heads = append(heads, head)
					}
				}

				middle := len(heads) / 2
				paginateTestKubeBodies(t, s, heads[:middle], heads[middle:])
				s.client.ClearActions()
				s.metadataClient.ClearActions()

				summaries, err := s.storage.ListLatestSummaries(ctx, ListLatestSummariesOptions{LabelSelector: test.selector})
				require.NoError(t, err)
				assert.Empty(t, s.metadataClient.Actions(), "listing a healthy head must not look for parts")
				require.Len(t, s.client.Actions(), 2)

				helmSelector := "owner=helm"
				if test.selector != "" {
					helmSelector += "," + test.selector
				}

				var pages []string
				for _, action := range s.client.Actions() {
					list, ok := action.(k8stesting.ListActionImpl)
					require.True(t, ok)

					opts := list.GetListOptions()
					assert.Equal(t, helmSelector, opts.LabelSelector)
					pages = append(pages, opts.Continue)
				}

				assert.Equal(t, []string{"", helmSelector + "/next"}, pages)

				if test.version == 0 {
					assert.Empty(t, summaries)

					return
				}

				require.Len(t, summaries, 1)
				assert.Equal(t, test.version, summaries[0].Revision.Version)

				if test.corrupt {
					require.ErrorIs(t, summaries[0].DecodeErr, ErrReleaseUndecodable)

					return
				}

				assert.Equal(t, test.multipart, summaries[0].Revision.Multipart)
				require.NoError(t, summaries[0].DecodeErr)
				assert.NotNil(t, summaries[0].Summary)
			})
		}
	}
}

func TestMultipartSummaryAPIErrors(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))

			for _, key := range []string{storageKey(rls.Name, 1)} {
				client := &s.client.Fake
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

func TestMultipartSummaryClassifiesRoleAndGuard(t *testing.T) {
	ctx := context.Background()
	for _, test := range []struct {
		name      string
		multipart bool
		mutate    func(t *testing.T, s *testKubeStorage, head *storedObject) *storedObject
		err       error
	}{
		{name: "genuine head", multipart: true},
		{name: "guard without role", multipart: true, mutate: func(t *testing.T, s *testKubeStorage, head *storedObject) *storedObject {
			delete(head.Labels, multipartRoleLabel)

			return head
		}, err: ErrReleaseUndecodable},
		{name: "inherited role without parts", mutate: func(t *testing.T, s *testKubeStorage, head *storedObject) *storedObject {
			require.NoError(t, s.backend.delete(ctx, testNamespace, head.Key))
			deleteTestParts(t, s, "multipart", 1)

			obj := newTestStoredObject(t, newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusDeployed))
			obj.Labels[multipartRoleLabel] = multipartHeadRole

			return obj
		}},
		{name: "role on ordinary body with own parts", mutate: func(t *testing.T, s *testKubeStorage, head *storedObject) *storedObject {
			require.NoError(t, s.backend.delete(ctx, testNamespace, head.Key))

			obj := newTestStoredObject(t, newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusDeployed))
			obj.Labels[multipartRoleLabel] = multipartHeadRole

			return obj
		}, err: ErrReleaseUndecodable},
	} {
		for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
			t.Run(string(kind)+"/"+test.name, func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, 1))))

				if test.mutate != nil {
					head, err := s.backend.get(ctx, testNamespace, storageKey("multipart", 1))
					require.NoError(t, err)

					obj := test.mutate(t, s, head)
					if obj == head {
						require.NoError(t, s.backend.update(ctx, obj))
					} else {
						require.NoError(t, s.backend.create(ctx, obj))
					}
				}

				revisions, err := s.storage.Revisions(ctx, "multipart")
				require.NoError(t, err, "metadata listings do not inspect bodies")
				require.Len(t, revisions, 1)

				s.metadataClient.ClearActions()

				summaries, err := s.storage.ListRevisionSummaries(ctx, "multipart", ListRevisionSummariesOptions{})
				require.NoError(t, err)
				require.Len(t, summaries, 1)

				partLists := countActions(s.metadataClient.Actions(), "list")

				_, loadErr := getTestRelease(ctx, s.storage, "multipart", 1)
				_, summaryErr := s.storage.LoadRevisionSummary(ctx, Revision{Name: "multipart", Namespace: testNamespace, Version: 1})

				if test.err != nil {
					require.ErrorIs(t, summaries[0].DecodeErr, test.err)
					require.ErrorIs(t, loadErr, test.err)
					require.ErrorIs(t, summaryErr, test.err)

					return
				}

				require.NoError(t, summaries[0].DecodeErr)
				require.NoError(t, loadErr)
				require.NoError(t, summaryErr)
				assert.Equal(t, test.multipart, summaries[0].Revision.Multipart)

				if test.multipart {
					assert.Zero(t, partLists)
				} else {
					assert.Equal(t, 1, partLists, "an ordinary body with a multipart role looks for its own parts")
				}
			})
		}
	}
}

func TestMultipartSummaryRejectsCopiedStub(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
	putTestCopiedMultipartHead(t, s, rls.Name, 1, 2)

	revisions, err := s.storage.Revisions(ctx, rls.Name)
	require.NoError(t, err)
	assert.Equal(t, []int{1, 2}, lo.Map(revisions, func(revision Revision, _ int) int { return revision.Version }))

	summaries, err := s.storage.ListRevisionSummaries(ctx, rls.Name, ListRevisionSummariesOptions{})
	require.NoError(t, err)
	require.Len(t, summaries, 2)
	require.NoError(t, summaries[0].DecodeErr)
	require.ErrorIs(t, summaries[1].DecodeErr, ErrReleaseUndecodable)
	assert.Nil(t, summaries[1].Summary)

	summaries, err = s.storage.ListLatestSummaries(ctx, ListLatestSummariesOptions{})
	require.NoError(t, err)
	require.Len(t, summaries, 1)
	assert.Equal(t, 2, summaries[0].Revision.Version)
	require.ErrorIs(t, summaries[0].DecodeErr, ErrReleaseUndecodable, "the latest row must not fall back to the source revision")

	_, err = s.storage.LoadRevisionSummary(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 2})
	require.ErrorIs(t, err, ErrReleaseUndecodable)

	_, err = getTestRelease(ctx, s.storage, rls.Name, 0)
	require.ErrorIs(t, err, ErrReleaseUndecodable)
}

func TestMultipartSummaryValidatesHeadMetadata(t *testing.T) {
	for name, corrupt := range map[string]func(*testing.T, map[string]any){
		"status":           func(_ *testing.T, body map[string]any) { body["info"].(map[string]any)["status"] = "failed" },
		"first deployment": func(_ *testing.T, body map[string]any) { body["info"].(map[string]any)["first_deployed"] = "yesterday" },
		"deletion time":    func(_ *testing.T, body map[string]any) { body["info"].(map[string]any)["deleted"] = "today" },
		"index": func(t *testing.T, body map[string]any) {
			editTestMultipartReleaseFile(t, body, func(file map[string]any) { file["groups"] = map[string]any{} })
		},
		"attempt": func(t *testing.T, body map[string]any) {
			editTestMultipartReleaseFile(t, body, func(file map[string]any) { file["attempt"] = "x" })
		},
		"copied revision": func(t *testing.T, body map[string]any) {
			editTestMultipartReleaseFile(t, body, func(file map[string]any) { file["revision"] = 2 })
		},
		"missing release file": func(_ *testing.T, body map[string]any) {
			delete(body["chart"].(map[string]any), "files")
		},
		"duplicate release file": func(t *testing.T, body map[string]any) {
			entry := maps.Clone(multipartTestReleaseFileEntry(t, body))
			chart := body["chart"].(map[string]any)
			chart["files"] = append(chart["files"].([]any), entry)
		},
		"malformed release file": func(t *testing.T, body map[string]any) {
			multipartTestReleaseFileEntry(t, body)["data"] = "%%%"
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newTestMultipartStorage(t, kubeStorageKindSecret)
			_, head := newTestMultipartHead(t, multipartTestRelease(t, 1))
			require.NoError(t, s.backend.create(t.Context(), head))
			rewriteTestHeadBody(t, s, "multipart", func(body map[string]any) { corrupt(t, body) })

			rows, err := s.storage.ListLatestSummaries(t.Context(), ListLatestSummariesOptions{})
			require.NoError(t, err)
			require.Len(t, rows, 1)
			require.ErrorIs(t, rows[0].DecodeErr, ErrReleaseUndecodable)
		})
	}
}

func TestMultipartSummaryWithoutChartFieldsOrVersionMarker(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, 1))))
			rewriteTestHeadBody(t, s, "multipart", func(body map[string]any) {
				meta := body["chart"].(map[string]any)["metadata"].(map[string]any)
				for _, field := range []string{"name", "version", "appVersion"} {
					delete(meta, field)
				}
			})

			head, err := s.backend.get(ctx, testNamespace, storageKey("multipart", 1))
			require.NoError(t, err)

			head.Annotations = map[string]string{"team": "platform"}
			require.NoError(t, s.backend.update(ctx, head))

			summaries, err := s.storage.ListRevisionSummaries(ctx, "multipart", ListRevisionSummariesOptions{})
			require.NoError(t, err)
			require.Len(t, summaries, 1)
			require.NoError(t, summaries[0].DecodeErr)
			assert.True(t, summaries[0].Revision.Multipart)
			assert.Nil(t, summaries[0].Revision.Annotations)
			assert.Nil(t, summaries[0].Summary.Chart)
			assert.Equal(t, map[string]string{"team": "platform"}, summaries[0].Summary.Annotations)
		})
	}
}

func TestSummaryIgnoresInvalidPayloadFieldsButFullReadRejectsThem(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for field, invalid := range map[string]any{"hooks": "bogus", "config": 42} {
			t.Run(string(kind)+"/"+field, func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, 1))))
				require.NoError(t, s.backend.create(ctx, newTestStoredObject(t, newTestReleaseWithStatus("ordinary", 1, helmreleasecommon.StatusDeployed))))

				for _, name := range []string{"multipart", "ordinary"} {
					rewriteTestHeadBody(t, s, name, func(body map[string]any) { body[field] = invalid })
				}

				latest, err := s.storage.ListLatestSummaries(ctx, ListLatestSummariesOptions{})
				require.NoError(t, err)
				require.Len(t, latest, 2)

				for _, row := range latest {
					require.NoError(t, row.DecodeErr)
					require.NotNil(t, row.Summary)
					history, err := s.storage.ListRevisionSummaries(ctx, row.Revision.Name, ListRevisionSummariesOptions{})
					require.NoError(t, err)
					require.Equal(t, []RevisionSummary{row}, history)
					summary, err := s.storage.LoadRevisionSummary(ctx, row.Revision)
					require.NoError(t, err)
					assert.Equal(t, row.Summary, summary)

					_, err = getTestRelease(ctx, s.storage, row.Revision.Name, 1)
					require.ErrorIs(t, err, ErrReleaseUndecodable)
					s.client.ClearActions()

					err = deleteTestRevision(ctx, t, s.storage, row.Revision.Name, 1)
					if row.Revision.Name == "ordinary" {
						require.NoError(t, err, "an ordinary head is deleted without reading its body")
						continue
					}

					require.ErrorIs(t, err, ErrReleaseUndecodable)
					assert.Zero(t, countActions(s.client.Actions(), "delete"))
				}
			})
		}
	}
}

func TestSummaryIgnoresOrdinaryChartFiles(t *testing.T) {
	ctx := t.Context()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, marker := range []string{"ordinary", "inherited", "marked"} {
			t.Run(fmt.Sprintf("%s/%s", kind, marker), func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)
				large := multipartTestRelease(t, 1).Config["large"].(string)
				rls := newTestReleaseWithStatus("ordinary", 1, helmreleasecommon.StatusDeployed)
				rls.Chart = &chartv2.Chart{
					Metadata: &chartv2.Metadata{Name: "chart", Version: "1.2.3"},
					Files:    []*chartcommon.File{{Name: "large.bin", Data: []byte(large)}},
				}

				obj := newTestStoredObject(t, rls)
				if marker != "ordinary" {
					obj.Labels[multipartRoleLabel] = multipartHeadRole
				}

				if marker == "inherited" {
					delete(obj.Annotations, storageAnnotationReleaseVersion)
				}

				require.NoError(t, s.backend.create(ctx, obj))
				rewriteTestHeadBody(t, s, "ordinary", func(body map[string]any) {
					chart := body["chart"].(map[string]any)
					chart["files"] = append(chart["files"].([]any),
						map[string]any{"name": ".nelm/release.json", "data": "%%%"},
						map[string]any{"name": ".nelm/release.json", "data": base64.StdEncoding.EncodeToString([]byte("{"))},
						42,
					)
				})

				latest, err := s.storage.ListLatestSummaries(ctx, ListLatestSummariesOptions{})
				require.NoError(t, err)
				require.Len(t, latest, 1)
				require.NoError(t, latest[0].DecodeErr)
				assert.False(t, latest[0].Revision.Multipart)
				assert.Equal(t, &ReleaseSummaryChart{Name: "chart", Version: "1.2.3"}, latest[0].Summary.Chart)

				history, err := s.storage.ListRevisionSummaries(ctx, "ordinary", ListRevisionSummariesOptions{})
				require.NoError(t, err)
				require.Equal(t, latest, history)
			})
		}
	}
}

func deleteTestParts(t *testing.T, s *testKubeStorage, name string, version int) {
	t.Helper()

	objects, err := s.backend.multipartMetadata(context.Background(), testNamespace, name, version)
	require.NoError(t, err)

	for _, obj := range objects {
		require.NoError(t, s.backend.delete(context.Background(), testNamespace, obj.Key))
	}
}
