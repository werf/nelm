package release

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

func TestLoadLatestRevisionSkipsRevisionPrunedDuringRead(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)

			const name = "app"
			for version := 1; version <= 2; version++ {
				require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, name, version, helmreleasecommon.StatusSuperseded)))
			}

			pruned := false
			s.client.PrependReactor("get", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
				if key := action.(k8stesting.GetAction).GetName(); !pruned && key == storageKey(name, 2) {
					pruned = true

					require.NoError(t, s.client.Tracker().Delete(s.backend.gvr(), testNamespace, key))
				}

				return false, nil, nil
			})

			data, err := s.storage.LoadRevision(ctx, Revision{Name: name, Namespace: testNamespace}, LoadRevisionOptions{Resources: true})
			require.NoError(t, err)
			require.True(t, pruned)
			assert.Equal(t, 1, data.Revision.Version)
		})
	}
}
