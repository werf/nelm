package release

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

func TestMultipartRevisionKeepsOneGenerationPerGroup(t *testing.T) {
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
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, Revision{Name: promoted.Name, Namespace: testNamespace, Version: 2}, revisionStateFromRelease(promoted), UpdateRevisionStateOptions{}))

			for _, rls := range []*helmrelease.Release{created, promoted} {
				written := multipartTestPartGenerations(ctx, t, s.backend, rls.Name, rls.Version)
				require.Len(t, written, len(multipartGroups))

				for group, generations := range written {
					assert.Len(t, generations, 1, group)
				}

				state := revisionStateFromRelease(rls)
				state.Status = helmreleasecommon.StatusSuperseded
				require.NoError(t, updateTestRevisionState(ctx, t, s.storage, Revision{Name: rls.Name, Namespace: testNamespace, Version: rls.Version}, state, UpdateRevisionStateOptions{}))
				require.NoError(t, s.storage.UpdateLabels(ctx, rls.Name, rls.Version, map[string]string{"owner-marker": "set"}))

				assert.Equal(t, written, multipartTestPartGenerations(ctx, t, s.backend, rls.Name, rls.Version))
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
			err := updateTestRevisionState(ctx, t, s.storage, revision, RevisionState{Status: helmreleasecommon.StatusSuperseded}, UpdateRevisionStateOptions{})
			require.ErrorIs(t, err, errUnconfirmedHistoryMutation)

			s.client.ReactionChain = s.client.ReactionChain[1:]

			require.Equal(t, multipartStateName(rel.Name, 1), delayed.Key)

			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, revision, RevisionState{Status: helmreleasecommon.StatusFailed}, UpdateRevisionStateOptions{}))
			require.True(t, apierrors.IsConflict(s.backend.update(ctx, delayed)))

			data, err := s.storage.LoadRevision(ctx, revision, LoadRevisionOptions{})
			require.NoError(t, err)
			assert.Equal(t, helmreleasecommon.StatusFailed, data.State.Status)
		})
	}
}
