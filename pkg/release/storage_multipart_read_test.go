package release

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stesting "k8s.io/client-go/testing"

	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

func TestFullRevisionAccessorRequiresIdentityAndLoadedGroups(t *testing.T) {
	revision := Revision{Name: "app", Namespace: testNamespace, Version: 1, Status: "deployed"}
	all := LoadRevisionOptions{Archive: true, Config: true, Defaults: true, Resources: true}

	acc, err := FullRevisionAccessor(t.Context(), &RevisionData{Revision: revision, Loaded: all})
	require.NoError(t, err)
	assert.Equal(t, revision.Status, acc.Status())

	for _, invalid := range []Revision{
		{Namespace: testNamespace, Version: 1},
		{Name: "app", Version: 1},
		{Name: "app", Namespace: testNamespace},
		{Name: "app", Namespace: testNamespace, Version: -1},
	} {
		_, err := FullRevisionAccessor(t.Context(), &RevisionData{Revision: invalid, Loaded: all})
		require.Error(t, err)
	}

	for _, incomplete := range []LoadRevisionOptions{
		{Config: true, Defaults: true, Resources: true},
		{Archive: true, Defaults: true, Resources: true},
		{Archive: true, Config: true, Resources: true},
		{Archive: true, Config: true, Defaults: true},
	} {
		_, err := FullRevisionAccessor(t.Context(), &RevisionData{Revision: revision, Loaded: incomplete})
		require.Error(t, err)
	}
}

func TestLoadLatestRevisionReadsOnlySelectedHead(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			source := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, source)))
			putTestCopiedMultipartHead(t, s, source.Name, 1, 2)
			putTestCopiedMultipartHead(t, s, source.Name, 1, 3)
			require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, source.Name, 4, helmreleasecommon.StatusDeployed)))
			s.client.ClearActions()
			s.metadataClient.ClearActions()

			data, err := s.storage.LoadRevision(ctx, Revision{Name: source.Name, Namespace: testNamespace}, LoadRevisionOptions{Resources: true})
			require.NoError(t, err)
			assert.Equal(t, 4, data.Revision.Version)
			require.Len(t, s.client.Actions(), 1)
			assert.Equal(t, storageKey(source.Name, 4), s.client.Actions()[0].(k8stesting.GetAction).GetName())
			require.Len(t, s.metadataClient.Actions(), 1)
			assert.Equal(t, "name="+source.Name+",owner=helm", s.metadataClient.Actions()[0].(k8stesting.ListAction).GetListRestrictions().Labels.String())
		})
	}
}

func TestLoadLatestRevisionRelistsAfterPruning(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, tc := range []struct {
			name        string
			newRevision bool
			want        int
		}{
			{name: "previous revision", want: 1},
			{name: "new revision", newRevision: true, want: 3},
		} {
			t.Run(string(kind)+"/"+tc.name, func(t *testing.T) {
				ctx := t.Context()
				s := newTestMultipartStorage(t, kind)

				const name = "app"
				for version := 1; version <= 2; version++ {
					require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, name, version, helmreleasecommon.StatusSuperseded)))
				}

				pruned := false

				s.metadataClient.ClearActions()
				s.client.PrependReactor("get", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
					key := action.(k8stesting.GetAction).GetName()
					if pruned || key != storageKey(name, 2) {
						return false, nil, nil
					}

					pruned = true

					require.NoError(t, s.client.Tracker().Delete(s.backend.gvr(), testNamespace, key))

					if tc.newRevision {
						obj := newTestStoredObject(t, newTestReleaseWithStatus(name, 3, helmreleasecommon.StatusSuperseded))

						var replacement runtime.Object = newKubeConfigMap(obj)
						if kind == kubeStorageKindSecret {
							replacement = newKubeSecret(obj)
						}

						require.NoError(t, s.client.Tracker().Create(s.backend.gvr(), replacement, testNamespace))
					}

					return false, nil, nil
				})

				data, err := s.storage.LoadRevision(ctx, Revision{Name: name, Namespace: testNamespace}, LoadRevisionOptions{Resources: true})
				require.NoError(t, err)
				require.True(t, pruned)
				assert.Equal(t, tc.want, data.Revision.Version)
				assert.Equal(t, 2, lo.CountBy(s.metadataClient.Actions(), func(action k8stesting.Action) bool {
					list, ok := action.(k8stesting.ListAction)

					return ok && strings.Contains(list.GetListRestrictions().Labels.String(), "owner=helm")
				}))
			})
		}
	}
}

func TestMultipartConfigDiagnosticsAndReadErrors(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			literal := strings.Repeat("7319", 100)
			rel.Config["private"] = json.Number(literal)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			data, err := s.storage.LoadRevision(ctx, revisionFromRelease(rel), LoadRevisionOptions{Config: true})
			require.NoError(t, err)
			require.Equal(t, json.Number(literal), data.Config["private"])

			obj, index, err := s.backend.readMultipartState(ctx, revisionFromRelease(rel))
			require.NoError(t, err)

			group := index.Groups["config"]
			part, err := s.backend.get(ctx, obj.Namespace, multipartPartName(index, "config", 0))
			require.NoError(t, err)

			var malformed bytes.Buffer

			writer := gzip.NewWriter(&malformed)
			_, err = fmt.Fprintf(writer, `{"private":%s!`, literal)
			require.NoError(t, err)
			require.NoError(t, writer.Close())

			part.Body = malformed.Bytes()
			require.NoError(t, s.backend.update(ctx, part))
			group.PartCount, group.CompressedSize, group.SHA256 = 1, len(part.Body), fmt.Sprintf("%x", sha256.Sum256(part.Body))
			index.Groups["config"] = group
			updateTestMultipartHead(ctx, t, s, obj, index)
			_, err = s.storage.LoadRevision(ctx, revisionFromRelease(rel), LoadRevisionOptions{Config: true})
			require.ErrorIs(t, err, ErrReleaseUndecodable)
			require.ErrorContains(t, err, "config")
			require.ErrorContains(t, err, "invalid group JSON")
			assert.NotContains(t, err.Error(), literal)

			for _, failure := range []error{context.Canceled, assert.AnError, apierrors.NewForbidden(schema.GroupResource{Resource: s.backend.gvr().Resource}, "part", assert.AnError)} {
				s.client.PrependReactor("get", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
					if strings.Contains(action.(k8stesting.GetAction).GetName(), ".config.") {
						return true, nil, failure
					}

					return false, nil, nil
				})
				_, err := s.storage.LoadRevision(ctx, revisionFromRelease(rel), LoadRevisionOptions{Config: true})
				require.ErrorIs(t, err, failure)
				require.NotErrorIs(t, err, ErrReleaseUndecodable)
				require.NotErrorIs(t, err, ErrReleaseNotFound)

				s.client.ReactionChain = s.client.ReactionChain[1:]
			}
		})
	}
}

func TestMultipartDeletingReadEntrypoints(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			rev := revisionFromRelease(rls)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			obj, _, err := s.backend.readMultipartState(ctx, rev)
			require.NoError(t, err)

			obj.kubeMeta.DeletionTimestamp = lo.ToPtr(metav1.Now())
			require.NoError(t, s.backend.update(ctx, obj))
			_, err = s.storage.LoadRevisionSummary(ctx, rev)
			require.ErrorIs(t, err, ErrRevisionDeleting)
			require.ErrorContains(t, err, testNamespace+"/"+rls.Name+" revision 1")
			require.ErrorContains(t, err, obj.Key)
			_, err = getTestRelease(ctx, s.storage, rls.Name, 1)
			require.ErrorIs(t, err, ErrRevisionDeleting)
			require.ErrorContains(t, err, testNamespace+"/"+rls.Name+" revision 1")
			require.ErrorContains(t, err, obj.Key)
			_, err = getTestRelease(ctx, s.storage, rls.Name, 0)
			require.ErrorIs(t, err, ErrRevisionDeleting)
			require.ErrorContains(t, err, testNamespace+"/"+rls.Name+" revision 1")
			require.ErrorContains(t, err, obj.Key)
			revisions, err := s.storage.Revisions(ctx, rls.Name)
			require.NoError(t, err)
			require.Len(t, revisions, 1)
			assert.True(t, revisions[0].Deleting)

			revs, err := s.storage.LatestRevisions(ctx, LatestRevisionsOptions{})
			require.NoError(t, err)
			require.Len(t, revs, 1)
			assert.True(t, revs[0].Deleting)

			summaries, err := s.storage.ListRevisionSummaries(ctx, rls.Name, ListRevisionSummariesOptions{})
			require.NoError(t, err)
			require.Len(t, summaries, 1)
			assert.Equal(t, revs[0], summaries[0].Revision)
			require.ErrorIs(t, summaries[0].DecodeErr, ErrRevisionDeleting)
			require.ErrorContains(t, summaries[0].DecodeErr, obj.Key)

			summaries, err = s.storage.ListLatestSummaries(ctx, ListLatestSummariesOptions{})
			require.NoError(t, err)
			require.Len(t, summaries, 1)
			assert.Equal(t, revs[0], summaries[0].Revision)
			require.ErrorIs(t, summaries[0].DecodeErr, ErrRevisionDeleting)
			require.ErrorContains(t, summaries[0].DecodeErr, obj.Key)

			require.NoError(t, s.backend.delete(ctx, testNamespace, storageKey(rls.Name, 1)))
			revs, err = s.storage.Revisions(ctx, rls.Name)
			require.NoError(t, err)
			assert.Empty(t, revs)
			require.ErrorContains(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)), "without a published head", "parts left without a head keep the revision number occupied")
		})
	}
}

func TestMultipartPartDisappearsAfterReadingHead(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, head := range []string{"unchanged", "deleted", "replaced", "latest pruned"} {
			t.Run(string(kind)+"/"+head, func(t *testing.T) {
				ctx := t.Context()
				s := newTestMultipartStorage(t, kind)
				rel := multipartTestRelease(t, 2)
				require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, rel.Name, 1, helmreleasecommon.StatusDeployed)))
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
				gvr := s.backend.gvr()
				partKey := multipartPartName(&multipartState{Name: rel.Name, Revision: rel.Version}, "resources", 0)
				removed := false
				s.client.PrependReactor("get", gvr.Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
					if removed || action.(k8stesting.GetAction).GetName() != partKey {
						return false, nil, nil
					}

					removed = true
					tracker := s.client.Tracker()
					require.NoError(t, tracker.Delete(gvr, rel.Namespace, partKey))

					if head != "unchanged" {
						require.NoError(t, tracker.Delete(gvr, rel.Namespace, storageKey(rel.Name, rel.Version)))
					}

					if head == "replaced" {
						obj := newTestStoredObject(t, newTestReleaseWithStatus(rel.Name, rel.Version, helmreleasecommon.StatusDeployed))
						obj.UID = "replacement"

						var replacement runtime.Object = newKubeConfigMap(obj)
						if kind == kubeStorageKindSecret {
							replacement = newKubeSecret(obj)
						}

						require.NoError(t, tracker.Create(gvr, replacement, rel.Namespace))
					}

					return false, nil, nil
				})

				revision := revisionFromRelease(rel)
				if head == "latest pruned" {
					revision.Version = 0
				}

				data, err := s.storage.LoadRevision(ctx, revision, LoadRevisionOptions{Resources: true})

				require.True(t, removed)

				switch head {
				case "latest pruned":
					require.NoError(t, err)
					assert.Equal(t, 1, data.Revision.Version)
				case "unchanged":
					require.ErrorIs(t, err, ErrReleaseUndecodable)
				default:
					require.ErrorIs(t, err, ErrReleaseNotFound)
				}
			})
		}
	}
}

func TestMultipartPartPrunedDuringRead(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, rel.Name, 2, helmreleasecommon.StatusDeployed)))
			_, state, err := s.backend.readMultipartState(ctx, revisionFromRelease(rel))
			require.NoError(t, err)

			part := multipartPartName(state, "resources", 0)

			gvr := s.backend.gvr()
			s.client.PrependReactor("get", gvr.Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
				if action.(k8stesting.GetAction).GetName() == part {
					require.NoError(t, s.client.Tracker().Delete(gvr, rel.Namespace, storageKey(rel.Name, 1)))
					require.NoError(t, s.client.Tracker().Delete(gvr, rel.Namespace, part))
				}

				return false, nil, nil
			})
			_, err = getTestRelease(ctx, s.storage, rel.Name, 1)
			require.ErrorIs(t, err, ErrReleaseNotFound)
			require.NotErrorIs(t, err, ErrReleaseUndecodable)
		})
	}
}

func TestMultipartRequestedGroupsCheckIntegrityWithoutLoadingOthers(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, corruption := range []string{"body", "owner", "missing"} {
			t.Run(string(kind)+"/"+corruption, func(t *testing.T) {
				ctx := context.Background()
				s := newTestMultipartStorage(t, kind)
				rls := multipartTestRelease(t, 1)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
				revision := Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}
				_, state, err := s.backend.readMultipartState(ctx, revision)
				require.NoError(t, err)

				key := multipartPartName(state, "config", 0)
				part, err := s.backend.get(ctx, testNamespace, key)
				require.NoError(t, err)

				switch corruption {
				case "missing":
					require.NoError(t, s.backend.delete(ctx, testNamespace, key))
				case "owner":
					part.Labels[storageLabelName] = "another-release"
					require.NoError(t, s.backend.update(ctx, part))
				case "body":
					part.Body[len(part.Body)-1] ^= 1
					require.NoError(t, s.backend.update(ctx, part))
				}

				_, err = s.storage.LoadRevision(ctx, revision, LoadRevisionOptions{Config: true})
				require.ErrorIs(t, err, ErrReleaseUndecodable)
				_, err = getTestRelease(ctx, s.storage, rls.Name, 0)
				require.ErrorIs(t, err, ErrReleaseUndecodable)
				data, err := s.storage.LoadRevision(ctx, revision, LoadRevisionOptions{Resources: true})
				require.NoError(t, err)
				assert.Equal(t, rls.Manifest, data.Resources.Manifest)
			})
		}
	}
}

func TestMultipartRoundTripAndProjection(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := context.Background()
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			rls.Info.Annotations = map[string]string{"user": "annotation"}
			rls.Labels = map[string]string{"user": "label"}
			rls.Info.Notes = "notes"
			rls.Info.Resources = map[string][]runtime.Object{
				"ConfigMap": {
					&unstructured.Unstructured{
						Object: map[string]any{
							"apiVersion": "v1",
							"kind":       "ConfigMap",
							"metadata":   map[string]any{"name": "app"},
						},
					},
				},
			}
			rls.Config["exact"] = json.Number("9007199254740993")
			rls.Chart.Values["exact"] = json.Number("9007199254740993")
			rls.Chart.Files = []*chartcommon.File{nil, {Name: "patches.yaml", Data: []byte("diffPatches: []\n")}}
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			full, err := getTestRelease(ctx, s.storage, rls.Name, 1)
			require.NoError(t, err)
			decoded, err := ReleaserToV1Release(full.Releaser())
			require.NoError(t, err)
			assert.Equal(t, rls.Config, decoded.Config)
			assert.Equal(t, rls.Manifest, decoded.Manifest)
			assert.Equal(t, rls.Chart, decoded.Chart)
			assert.Equal(t, rls.Info.Resources, decoded.Info.Resources)
			assert.Equal(t, rls.Info.Notes, decoded.Info.Notes)
			assert.Equal(t, "annotation", decoded.Info.Annotations["user"])
			assert.Equal(t, "label", decoded.Labels["user"])
			s.client.ClearActions()
			data, err := s.storage.LoadRevision(ctx, Revision{
				Name:      rls.Name,
				Namespace: testNamespace,
				Version:   1,
			}, LoadRevisionOptions{Resources: true})
			require.NoError(t, err)
			assert.True(t, data.Loaded.Resources)
			assert.False(t, data.Loaded.Config)
			assert.Nil(t, data.Config)
			require.Len(t, data.Resources.Patches, 1)
			assert.Equal(t, "chart", data.Resources.Patches[0].ChartScope)

			for _, action := range s.client.Actions() {
				if action.GetVerb() == "get" {
					name := action.(k8stesting.GetAction).GetName()
					assert.False(t, strings.Contains(name, ".config.") || strings.Contains(name, ".defaults.") || strings.Contains(name, ".archive."), name)
				}
			}
		})
	}
}

func TestOrphanMissingPartDoesNotHideOrdinaryRevision(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusDeployed)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
	predecessor, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
	require.NoError(t, err)
	rls = multipartTestRelease(t, 1)
	require.NoError(t, writeTestOrdinaryRelease(ctx, t, s.storage, rls))
	head, err := s.backend.get(ctx, testNamespace, predecessor.Key)
	require.NoError(t, err)

	predecessor.UID, predecessor.ResourceVersion = head.UID, head.ResourceVersion
	require.NoError(t, s.backend.update(ctx, predecessor))
	require.NoError(t, s.backend.delete(ctx, testNamespace, multipartPartName(&multipartState{Name: rls.Name, Revision: 1}, "config", 0)))
	got, err := getTestRelease(ctx, s.storage, rls.Name, 1)
	require.NoError(t, err)
	assert.NotEqual(t, rls.Manifest, got.Manifest())
}

func TestArchiveProjectionDoesNotExposeUnrequestedDefaults(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, multipart := range []bool{false, true} {
			name := "ordinary"
			if multipart {
				name = "multipart"
			}

			t.Run(string(kind)+"/"+name, func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)

				rls := multipartTestRelease(t, 1)
				if !multipart {
					rls.Config = nil
				}

				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
				data, err := s.storage.LoadRevision(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}, LoadRevisionOptions{Archive: true})
				require.NoError(t, err)
				require.NotNil(t, data.Archive)
				assert.Nil(t, data.Archive.Values)
				assert.Equal(t, !multipart, data.Loaded.Defaults, "an ordinary revision is one object and comes whole")

				if multipart {
					assert.Nil(t, data.Defaults)
				}

				full, err := getTestRelease(ctx, s.storage, rls.Name, 1)
				require.NoError(t, err)
				assert.Equal(t, rls.Chart.Values, full.Releaser().(*helmrelease.Release).Chart.Values)
			})
		}
	}
}

func TestUnfinishedPromotionKeepsOrdinaryReadAfterInterruptedDelete(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 1, helmreleasecommon.StatusDeployed))))
			s.client.PrependReactor("create", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
				obj := multipartActionObject(t, kind, action)
				if obj.DataKey == multipartChunkKey {
					return true, nil, assert.AnError
				}

				return false, nil, nil
			})
			require.Error(t, writeTestOrdinaryRelease(ctx, t, s.storage, rls))
			s.client.ReactionChain = s.client.ReactionChain[1:]
			s.client.PrependReactor("delete", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: s.backend.gvr().Resource}, action.(k8stesting.DeleteAction).GetName(), assert.AnError)
			})
			require.Error(t, deleteTestRevision(ctx, t, s.storage, rls.Name, 1))
			history, err := BuildHistory(ctx, rls.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
			require.NoError(t, err)
			data, found, err := history.LoadLastRevision(ctx, LoadRevisionOptions{Resources: true})
			require.NoError(t, err)
			require.True(t, found)
			assert.False(t, data.Revision.Multipart)
		})
	}
}

func TestMultipartReadsReturnIndependentFreshData(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			rel.Config["precise"] = json.Number("9007199254740993")
			rel.Chart.Files = []*chartcommon.File{{Name: "payload", Data: []byte("unmodified file")}}
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

			revisions, err := s.storage.Revisions(ctx, rel.Name)
			require.NoError(t, err)
			require.Len(t, revisions, 1)
			revision := revisions[0]

			first, err := s.storage.LoadRevision(ctx, revision, LoadRevisionOptions{Resources: true})
			require.NoError(t, err)

			first.Resources.Manifest = "caller change"
			state := revisionStateFromInfo(rel.Info)
			state.Status = helmreleasecommon.StatusSuperseded
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, revision, state))
			s.client.ClearActions()

			full, err := getTestRelease(ctx, s.storage, rel.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, rel.Manifest, full.Manifest())
			assert.Equal(t, state.Status.String(), full.Status())
			assert.Equal(t, json.Number("9007199254740993"), full.Config()["precise"])

			full.Config()["precise"] = "caller change"
			full.Releaser().(*helmrelease.Release).Chart.Files[0].Data[0] = 'X'

			s.client.ClearActions()

			again, err := getTestRelease(ctx, s.storage, rel.Name, 1)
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

func TestMultipartReadObservesHeadChange(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

			revisions, err := s.storage.Revisions(ctx, rel.Name)
			require.NoError(t, err)
			require.Len(t, revisions, 1)
			revision := revisions[0]

			_, err = s.storage.LoadRevision(ctx, revision, LoadRevisionOptions{})
			require.NoError(t, err)
			obj, state, err := s.backend.readMultipartState(ctx, revision)
			require.NoError(t, err)

			state.Info.Description = "head updated after the first read"
			updateTestMultipartHead(ctx, t, s, obj, state)
			s.client.ClearActions()

			for range 2 {
				got, err := s.storage.LoadRevision(ctx, revision, LoadRevisionOptions{})
				require.NoError(t, err)
				assert.Equal(t, state.Info.Description, got.Description)
			}

			headReads := 0
			for _, action := range s.client.Actions() {
				if get, ok := action.(k8stesting.GetAction); ok {
					assert.NotContains(t, get.GetName(), ".part-")

					if get.GetName() == obj.Key {
						headReads++
					}
				}
			}

			assert.Equal(t, 2, headReads, "independent reads must see the current head")

			withResources, err := s.storage.LoadRevision(ctx, revision, LoadRevisionOptions{Resources: true})
			require.NoError(t, err)
			require.NotNil(t, withResources.Resources)
			assert.Equal(t, rel.Manifest, withResources.Resources.Manifest)
			assert.Equal(t, state.Info.Description, withResources.Description)
		})
	}
}

func updateTestMultipartHead(ctx context.Context, t *testing.T, s *testKubeStorage, head *storedObject, state *multipartState) {
	t.Helper()

	stub, err := newMultipartStub(state, head, "")
	require.NoError(t, err)
	require.NoError(t, s.backend.update(ctx, stub))
}
