package release

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	k8stesting "k8s.io/client-go/testing"

	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

func TestKubeHistoryReusesListedBodiesWithoutMetadataClient(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			for v := 1; v <= 3; v++ {
				require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, newTestReleaseWithStatus("ordinary", v, helmreleasecommon.StatusDeployed))))
			}

			s.backend.metadataClient = nil
			for _, limit := range []int{-1, 0, 2} {
				s.client.ClearActions()
				result, err := s.storage.ListRevisionSummaries(ctx, "ordinary", ListRevisionSummariesOptions{Limit: limit})
				require.NoError(t, err)

				expected := []int{1, 2, 3}
				if limit == 2 {
					expected = expected[1:]
				}

				assert.Equal(t, expected, summaryVersions(t, result))
				assert.Equal(t, 2, countActions(s.client.Actions(), "list"))
				assert.Zero(t, countActions(s.client.Actions(), "get"))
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

					require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rls)))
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
