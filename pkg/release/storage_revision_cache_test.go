package release

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	k8stesting "k8s.io/client-go/testing"

	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	chartv2 "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	helmstatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

func TestCommandStorageDoesNotRetainMultipartGroups(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			rel.Config["precise"] = json.Number("9007199254740993")
			rel.Chart.Files = []*chartcommon.File{{Name: "payload", Data: []byte("unmodified file")}}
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
			assert.Equal(t, state.Status.String(), full.Status())
			assert.Equal(t, json.Number("9007199254740993"), full.Config()["precise"])

			full.Config()["precise"] = "caller change"
			full.Releaser().(*helmrelease.Release).Chart.Files[0].Data[0] = 'X'

			s.client.ClearActions()

			again, err := s.storage.GetRelease(ctx, rel.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, json.Number("9007199254740993"), again.Config()["precise"])
			assert.Equal(t, []byte("unmodified file"), again.Releaser().(*helmrelease.Release).Chart.Files[0].Data)

			for _, group := range multipartGroups {
				read := false
				for _, action := range s.client.Actions() {
					if get, ok := action.(k8stesting.GetAction); ok && strings.Contains(get.GetName(), "."+group+".") {
						read = true
						break
					}
				}

				assert.True(t, read, "an independent read must not use a retained copy of %s", group)
			}
		})
	}
}

func BenchmarkCloneRevisionArchive(b *testing.B) {
	data := &RevisionData{Archive: &chartv2.Chart{Files: []*chartcommon.File{{Name: "archive", Data: bytes.Repeat([]byte{1}, 2<<20)}}}}

	b.ReportAllocs()
	b.ResetTimer()

	for range b.N {
		if _, err := cloneRevisionData(data); err != nil {
			b.Fatal(err)
		}
	}
}

func TestCommandStorageObservesStateOnlyChange(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, s.storage.Create(ctx, multipartTestAccessor(t, rel)))
			s.storage.enableRevisionSnapshot(rel.Name)
			revisions, err := s.storage.Revisions(ctx, rel.Name)
			require.NoError(t, err)
			require.Len(t, revisions, 1)
			revision := revisions[0]

			_, err = s.storage.LoadRevision(ctx, revision, LoadRevisionOptions{})
			require.NoError(t, err)
			obj, state, err := s.backend.readMultipartState(ctx, revision)
			require.NoError(t, err)

			state.Info.Description = "state updated without syncing the stub"
			_, err = s.backend.changeMultipartState(ctx, obj, state)
			require.NoError(t, err)
			s.client.ClearActions()

			for range 2 {
				got, err := s.storage.LoadRevision(ctx, revision, LoadRevisionOptions{})
				require.NoError(t, err)
				assert.Equal(t, state.Info.Description, got.State.Description)
			}

			stateReads := 0
			for _, action := range s.client.Actions() {
				if get, ok := action.(k8stesting.GetAction); ok {
					assert.NotContains(t, get.GetName(), ".part-")

					if get.GetName() == obj.Key {
						stateReads++
					}
				}
			}

			assert.Equal(t, 1, stateReads, "read only the changed state version")

			withResources, err := s.storage.LoadRevision(ctx, revision, LoadRevisionOptions{Resources: true})
			require.NoError(t, err)
			require.NotNil(t, withResources.Resources)
			assert.Equal(t, rel.Manifest, withResources.Resources.Manifest)
			assert.Equal(t, state.Info.Description, withResources.State.Description)
		})
	}
}
