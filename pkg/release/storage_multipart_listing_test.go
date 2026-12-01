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
	"github.com/werf/nelm/v2/pkg/kube"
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

func TestKubeStorageRequiresMetadata(t *testing.T) {
	for _, driver := range []string{"", "secret", "secrets", "configmap", "configmaps"} {
		_, err := NewReleaseStorage(context.Background(), testNamespace, driver, &kube.ClientFactory{}, ReleaseStorageOptions{})
		require.ErrorContains(t, err, "metadata client")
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
