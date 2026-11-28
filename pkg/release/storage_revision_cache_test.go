package release

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	k8stesting "k8s.io/client-go/testing"

	helmstatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

func TestCommandStorageReusesMultipartGroups(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			rel.Config["precise"] = json.Number("9007199254740993")
			require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rel)))
			s.storage.enableRevisionSnapshot(rel.Name)
			revisions, err := s.storage.Revisions(ctx, rel.Name)
			require.NoError(t, err)
			require.Len(t, revisions, 1)
			revision := revisions[0]

			first, err := s.storage.LoadRevision(ctx, revision, LoadRevisionOptions{Resources: true})
			require.NoError(t, err)

			first.Resources.Manifest = "caller change"
			state := revisionStateFromRelease(rel)
			state.Status = helmstatus.StatusSuperseded
			require.NoError(t, s.storage.UpdateRevisionState(ctx, revision, state, UpdateRevisionStateOptions{}))
			s.client.ClearActions()

			full, err := s.storage.GetRelease(ctx, rel.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, rel.Manifest, full.Manifest())
			assert.Equal(t, json.Number("9007199254740993"), full.Config()["precise"])

			for _, action := range s.client.Actions() {
				if get, ok := action.(k8stesting.GetAction); ok {
					assert.NotContains(t, get.GetName(), ".resources.")
				}
			}

			full.Config()["precise"] = "caller change"

			s.client.ClearActions()
			again, err := s.storage.GetRelease(ctx, rel.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, json.Number("9007199254740993"), again.Config()["precise"])

			for _, action := range s.client.Actions() {
				if get, ok := action.(k8stesting.GetAction); ok {
					assert.False(t, strings.HasPrefix(get.GetName(), "nelm.release."), get.GetName())
				}
			}
		})
	}
}
