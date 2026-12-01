package release

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stesting "k8s.io/client-go/testing"

	helmstatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

func TestDelayedPromotionCleanup(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, outcome := range []string{"delayed", "changed", "missing"} {
			t.Run(string(kind)+"/"+outcome, func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)
				rel := newTestReleaseWithStatus("multipart", 1, helmstatus.StatusFailed)
				rel.Labels = map[string]string{"retired": "old"}
				rel.Info.Annotations = map[string]string{"audit.example/retired": "old"}
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

				var delayed *storedObject

				headKey := storageKey(rel.Name, 1)
				s.client.PrependReactor("update", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
					obj := multipartActionObject(t, kind, action)
					if obj.Key == headKey {
						delayed = obj

						return true, nil, apierrors.NewTimeoutError("delayed promotion", 1)
					}

					return false, nil, nil
				})

				rel.Labels, rel.Info.Annotations = nil, nil
				rel.Config = multipartTestRelease(t, 1).Config
				require.ErrorContains(t, s.storage.Update(ctx, multipartTestAccessor(t, rel)), "projection is incomplete")
				require.NotNil(t, delayed)
				require.NotContains(t, delayed.Labels, "retired")
				require.NotContains(t, delayed.Annotations, "audit.example/retired")

				s.client.ReactionChain = s.client.ReactionChain[1:]
				switch outcome {
				case "changed":
					require.NoError(t, s.storage.UpdateLabels(ctx, rel.Name, 1, map[string]string{"modified": "true"}))
				case "missing":
					require.NoError(t, s.backend.delete(ctx, testNamespace, headKey))
				case "delayed":
					s.storage.historyLimit = 1
				}

				s.client.ClearActions()
				s.metadataClient.ClearActions()
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(rel.Name, 2, helmstatus.StatusDeployed))))

				stateReads := 0
				for _, a := range s.client.Actions() {
					if a.GetVerb() == "get" {
						require.Equal(t, multipartStateName(rel.Name, 1), a.(k8stesting.GetAction).GetName())

						stateReads++
					}
				}

				headReads := 0
				for _, a := range s.metadataClient.Actions() {
					if a.GetVerb() == "get" && a.(k8stesting.GetAction).GetName() == headKey {
						headReads++
					}
				}

				require.Equal(t, 1, headReads, "orphan cleanup checks the predecessor after a delayed promotion")

				if outcome == "missing" {
					require.Zero(t, stateReads)
				} else {
					require.Equal(t, 1, stateReads)
				}

				if outcome == "delayed" {
					require.NoError(t, s.backend.update(ctx, delayed))
					got, err := s.storage.GetRelease(ctx, rel.Name, 1)
					require.NoError(t, err)
					require.Equal(t, rel.Config, got.Config())
				} else {
					objects, err := s.backend.multipartMetadata(ctx, testNamespace, rel.Name, 1)
					require.NoError(t, err)
					require.Empty(t, objects)
				}
			})
		}
	}
}

func TestMultipartCleanupFencesAnUncertainPublication(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, 2))))

			var delayed *storedObject

			rel.Config = map[string]any{"late": "update"}

			s.client.PrependReactor("update", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
				delayed = multipartActionObject(t, kind, action)

				return true, nil, apierrors.NewTimeoutError("publication pending", 1)
			})
			require.ErrorContains(t, s.storage.Update(ctx, multipartTestAccessor(t, rel)), "unconfirmed")
			s.client.ReactionChain = s.client.ReactionChain[1:]

			require.NotNil(t, delayed)

			before, err := s.storage.GetRelease(ctx, rel.Name, 1)
			require.NoError(t, err)
			s.client.ClearActions()
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(rel.Name, 3, helmstatus.StatusDeployed))))
			assert.Equal(t, 1, countActions(s.client.Actions(), "update"))
			require.True(t, apierrors.IsConflict(s.backend.update(ctx, delayed)))
			after, err := s.storage.GetRelease(ctx, rel.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, before.Config(), after.Config())
			s.client.ClearActions()
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(rel.Name, 4, helmstatus.StatusDeployed))))
			assert.Zero(t, countActions(s.client.Actions(), "update"))
		})
	}
}

func TestMultipartCleanupFencesDelayedStatusWrite(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			history, err := BuildHistory(ctx, rel.Name, s.storage)
			require.NoError(t, err)

			revision := history.Revisions()[0]
			_, err = history.LoadRevision(ctx, revision, LoadRevisionOptions{})
			require.NoError(t, err)

			before := history.snapshot.entry(1).state

			var delayed *storedObject
			s.client.PrependReactor("update", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
				delayed = multipartActionObject(t, kind, action)
				require.Equal(t, before.object.Key, delayed.Key)

				return true, nil, apierrors.NewTimeoutError("status write is still pending", 1)
			})
			require.ErrorContains(t, history.UpdateReleaseState(ctx, revision, RevisionState{Status: helmstatus.StatusSuperseded}, UpdateReleaseStateOptions{}), "unconfirmed")

			s.client.ReactionChain = s.client.ReactionChain[1:]

			require.Equal(t, before.object.ResourceVersion, delayed.ResourceVersion)
			require.Equal(t, before.object.UID, delayed.UID)

			rel.Config = map[string]any{"new": true}
			require.NoError(t, s.storage.Update(ctx, multipartTestAccessor(t, rel)))
			require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, rel.Name, 2, helmstatus.StatusPendingUpgrade)))

			key := multipartPartName(before.decoded, "config", before.decoded.Groups["config"].Generation, 0)
			_, err = s.backend.getObjectMetadata(ctx, testNamespace, key)
			require.ErrorIs(t, err, ErrReleaseNotFound)
			require.True(t, apierrors.IsConflict(s.backend.update(ctx, delayed)))

			stored, err := s.storage.GetRelease(ctx, rel.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, rel.Config, stored.Config())
		})
	}
}

func TestMultipartCreateDoesNotReadStateForCleanGenerations(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			s.client.ClearActions()

			require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, rel.Name, 2, helmstatus.StatusPendingUpgrade)))

			for _, action := range s.client.Actions() {
				if get, ok := action.(k8stesting.GetAction); ok {
					assert.NotEqual(t, multipartStateName(rel.Name, 1), get.GetName())
				}
			}
		})
	}
}

func TestMultipartCleanupPreservesLinkedStateWithBackupHead(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			head, err := s.backend.get(ctx, testNamespace, storageKey(rel.Name, 1))
			require.NoError(t, err)

			stateObj, _, err := s.backend.readMultipartState(ctx, revisionFromRelease(rel))
			require.NoError(t, err)

			stateObj.head = head
			backup := *head
			backup.Key += "-backup"
			backup.UID, backup.ResourceVersion = "", ""
			require.NoError(t, s.backend.create(ctx, &backup))

			for _, objects := range [][]*storedObject{{stateObj, &backup}, {&backup, stateObj}} {
				snapshot := &historyMetadata{name: rel.Name}
				snapshot.setObjects(objects, nil)
				assert.Empty(t, snapshot.orphans())
				storedHead, storedState := snapshot.revisionObjects(testNamespace, 1)
				require.NotNil(t, storedHead)
				require.NotNil(t, storedState)
				assert.Equal(t, head.UID, storedHead.UID)
				assert.Equal(t, stateObj.UID, storedState.UID)
			}

			require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, rel.Name, 2, helmstatus.StatusPendingUpgrade)))
			loaded, err := s.storage.GetRelease(ctx, rel.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, rel.Config, loaded.Config())
		})
	}
}

func TestMultipartCreateSharesCleanupInventory(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			name := multipartTestRelease(t, 2).Name
			require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, name, 1, helmstatus.StatusSuperseded)))
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, 2))))
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, 3))))
			require.NoError(t, s.backend.delete(ctx, testNamespace, storageKey(name, 3)))

			const staleKey = "nelm.release.v1.multipart.v2.config.stale.part-0"
			require.NoError(t, s.backend.create(ctx, &storedObject{
				Namespace: testNamespace, Key: staleKey, DataKey: multipartChunkKey, Body: []byte("stale"), Binary: true,
				Labels: map[string]string{storageLabelOwner: multipartOwner, storageLabelName: name, storageLabelVersion: "2", multipartRoleLabel: "part", multipartGroupLabel: "config", multipartGenerationLabel: "stale"},
			}))

			s.storage.historyLimit = 2
			s.metadataClient.ClearActions()
			require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, name, 4, helmstatus.StatusPendingUpgrade)))
			assert.Equal(t, 3, countActions(s.metadataClient.Actions(), "list"), "two history lists and one shared cleanup inventory")

			for _, key := range []string{storageKey(name, 1), staleKey, multipartStateName(name, 3)} {
				_, err := s.backend.getObjectMetadata(ctx, testNamespace, key)
				require.ErrorIs(t, err, ErrReleaseNotFound)
			}

			_, err := s.storage.GetRelease(ctx, name, 2)
			require.NoError(t, err)
		})
	}
}

func TestMultipartCleanupListsMetadataInOneBoundedPass(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, scenario := range []string{"complete", "over-limit", "failed-page"} {
			t.Run(string(kind)+"/"+scenario, func(t *testing.T) {
				ctx := t.Context()
				s := newTestMultipartStorage(t, kind)

				var heads []*storedObject
				for version := 1; version <= 2; version++ {
					rel := multipartTestRelease(t, version)
					require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
					head, err := s.backend.getObjectMetadata(ctx, testNamespace, storageKey(rel.Name, version))
					require.NoError(t, err)

					heads = append(heads, head)
				}

				objects, orphans, err := s.storage.revisionSnapshot(ctx, "multipart", false)
				require.NoError(t, err)
				require.Len(t, objects, 2)
				require.Empty(t, orphans)

				const staleKey = "nelm.release.v1.multipart.v1.config.stale.part-0"
				require.NoError(t, s.backend.create(ctx, &storedObject{
					Namespace: testNamespace, Key: staleKey, DataKey: multipartChunkKey, Body: []byte("stale"), Binary: true,
					Labels: map[string]string{storageLabelOwner: multipartOwner, storageLabelName: "multipart", storageLabelVersion: "1", multipartRoleLabel: "part", multipartGroupLabel: "config", multipartGenerationLabel: "stale"},
				}))

				client := paginateTestMultipartListing(t, s, heads)
				if scenario == "failed-page" {
					delete(client.pages, "next")
				}

				if scenario == "over-limit" {
					ignored := metav1.PartialObjectMetadata{ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{
						storageLabelOwner: multipartOwner, storageLabelName: "multipart", storageLabelVersion: "3",
					}}}
					for _, token := range []string{"", "next"} {
						page := client.pages[token]
						page.Items = slices.DeleteFunc(page.Items, func(item metav1.PartialObjectMetadata) bool { return item.Labels[storageLabelOwner] != multipartOwner })
						page.Items = append(page.Items, slices.Repeat([]metav1.PartialObjectMetadata{ignored}, kubeStoragePageSize-len(page.Items))...)
					}

					client.pages["next"].Continue = "over-limit"
					client.pages["over-limit"] = &metav1.PartialObjectMetadataList{Items: []metav1.PartialObjectMetadata{ignored}}
				}

				s.client.ClearActions()

				inventory, err := s.backend.snapshotCleanup(ctx, testNamespace, "multipart")
				if err == nil || errors.Is(err, errMultipartCleanupLimit) {
					metadata := &historyMetadata{name: "multipart"}
					metadata.setObjects(objects, nil)
					err = s.storage.cleanOldGenerations(ctx, s.backend, metadata, "", inventory, nil)
				}

				if scenario == "failed-page" {
					require.ErrorContains(t, err, `unexpected continue token "next"`)
					assert.Zero(t, countActions(s.client.Actions(), "update"))
					assert.Zero(t, countActions(s.client.Actions(), "delete"))
					_, err = s.backend.getObjectMetadata(ctx, testNamespace, staleKey)
					require.NoError(t, err)
				} else {
					require.NoError(t, err)
					assert.Equal(t, 1, countActions(s.client.Actions(), "update"))
					assert.Equal(t, 1, countActions(s.client.Actions(), "delete"))
					_, err = s.backend.getObjectMetadata(ctx, testNamespace, staleKey)
					require.ErrorIs(t, err, ErrReleaseNotFound)
				}

				var releaseWide, scoped int
				for _, request := range client.requests {
					if strings.Contains(request.LabelSelector, storageLabelVersion+"=") {
						scoped++
					} else {
						releaseWide++
					}
				}

				if scenario == "over-limit" {
					assert.Equal(t, 3, releaseWide)
					assert.Equal(t, 6, scoped)
				} else {
					assert.Equal(t, 2, releaseWide)
					assert.Zero(t, scoped)
				}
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
			part, err := s.backend.get(ctx, obj.Namespace, multipartPartName(index, "config", group.Generation, 0))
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
			_, err = s.backend.changeMultipartState(ctx, obj, index)
			require.NoError(t, err)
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

func TestMultipartCreateRejectsGuardBeforeCleanup(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			head, err := s.backend.get(ctx, testNamespace, storageKey(rel.Name, 1))
			require.NoError(t, err)
			guard, err := decodeStoredObject(head)
			require.NoError(t, err)
			require.NoError(t, s.backend.delete(ctx, testNamespace, head.Key))

			history, err := BuildHistory(ctx, rel.Name, s.storage)
			require.NoError(t, err)

			guard.Version++
			s.storage.historyLimit = 1
			s.client.ClearActions()
			s.metadataClient.ClearActions()
			require.ErrorContains(t, history.CreateRelease(ctx, multipartTestAccessor(t, guard)), "diagnostic multipart stub")
			assert.Empty(t, s.client.Actions())
			assert.Empty(t, s.metadataClient.Actions())
		})
	}
}

func TestMultipartReaderOfCollectedGeneration(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			old, state, err := s.backend.readMultipartState(ctx, revisionFromRelease(rel))
			require.NoError(t, err)

			rel.Config = map[string]any{"updated": true}
			require.NoError(t, s.storage.Update(ctx, multipartTestAccessor(t, rel)))
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(rel.Name, 2, helmstatus.StatusDeployed))))
			_, err = s.backend.loadMultipartData(ctx, old, state, LoadRevisionOptions{Config: true})
			require.ErrorContains(t, err, "retry the read")
			require.NotErrorIs(t, err, ErrReleaseUndecodable)
			data, err := s.storage.LoadRevision(ctx, revisionFromRelease(rel), LoadRevisionOptions{Config: true})
			require.NoError(t, err)
			assert.Equal(t, rel.Config, data.Config)
		})
	}
}

func TestMultipartRescueRetainsSourceThroughReservationFailure(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, headKind := range []string{"linked", "missing", "ordinary"} {
			for _, adapter := range []string{"direct", "embedded"} {
				t.Run(string(kind)+"/"+adapter+"/"+headKind, func(t *testing.T) {
					s := newTestMultipartStorage(t, kind)

					source := multipartTestRelease(t, 2)
					require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, source)))
					obj, state, err := s.backend.readMultipartState(ctx, revisionFromRelease(source))
					require.NoError(t, err)

					if headKind != "linked" {
						require.NoError(t, s.backend.delete(ctx, testNamespace, storageKey(source.Name, 2)))

						if headKind == "ordinary" {
							require.NoError(t, s.backend.create(ctx, newTestStoredObject(t, newTestReleaseWithStatus(source.Name, 2, helmstatus.StatusFailed))))
						}
					}

					for v, status := range []helmstatus.Status{helmstatus.StatusSuperseded, helmstatus.StatusFailed} {
						rel := newTestReleaseWithStatus(source.Name, 3+v, status)
						rel.Info.Description = "Rollback to 1"
						head := newTestStoredObject(t, rel)
						head.Annotations = nil
						require.NoError(t, s.backend.create(ctx, head))
					}

					s.storage.historyLimit = 1

					next := multipartTestRelease(t, 5)
					for _, denied := range []bool{true, false} {
						commandStorage := newReleaseStorage(testNamespace, s.backend, s.storage.historyLimit)

						var storage ReleaseStorager = commandStorage
						if adapter == "embedded" {
							storage = struct{ ReleaseStorager }{ReleaseStorager: commandStorage}
						}

						h, err := BuildHistory(ctx, source.Name, storage)
						require.NoError(t, err)
						_, err = h.CheckMutation(ctx, CheckMutationOptions{ReadOnly: true})
						require.ErrorContains(t, err, "explicitly to revision 2")
						rescue, err := h.CheckMutation(ctx, CheckMutationOptions{ReleaseLocked: true, RollbackRevision: 2})
						require.NoError(t, err)
						require.Equal(t, source.Config, rescue.Config())

						if denied {
							s.client.PrependReactor("create", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
								return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: s.backend.gvr().Resource}, multipartStateName(source.Name, 5), fmt.Errorf("quota"))
							})
						}

						err = h.CreateRelease(ctx, multipartTestAccessor(t, next))
						if denied {
							require.ErrorContains(t, err, "quota")

							s.client.ReactionChain = s.client.ReactionChain[1:]
						} else {
							require.NoError(t, err)
						}

						got, current, err := s.backend.readMultipartState(ctx, revisionFromRelease(source))
						require.NoError(t, err)
						assert.Equal(t, obj.UID, got.UID)
						assert.Equal(t, state.Groups, current.Groups)

						pinned, err := s.backend.loadRecoverySource(ctx, got)
						require.NoError(t, err)
						assert.Equal(t, source.Config, pinned.Config())

						if headKind == "ordinary" {
							head, err := s.backend.getObjectMetadata(ctx, testNamespace, storageKey(source.Name, 2))
							require.NoError(t, err)
							assert.Empty(t, head.Labels[multipartStateUIDLabel])
						}
					}

					require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(source.Name, 6, helmstatus.StatusDeployed))))
					_, err = s.backend.getObjectMetadata(ctx, testNamespace, obj.Key)
					require.ErrorIs(t, err, ErrReleaseNotFound)
				})
			}
		}
	}
}

func TestMultipartStubMetadataAfterInterruptedSync(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			rel.Labels = map[string]string{"retired": "yes"}
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			head, err := s.backend.get(ctx, testNamespace, storageKey(rel.Name, 1))
			require.NoError(t, err)

			head.Labels["external"] = "yes"
			head.Annotations["audit.example/id"] = "keep"
			head.kubeMeta.Finalizers = []string{"external.example/hold"}
			head.kubeMeta.OwnerReferences = []metav1.OwnerReference{{Name: "owner", UID: "owner-id"}}
			require.NoError(t, s.backend.update(ctx, head))
			delete(rel.Labels, "retired")
			s.client.PrependReactor("update", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
				if multipartActionObject(t, kind, action).Key == head.Key {
					return true, nil, assert.AnError
				}

				return false, nil, nil
			})
			require.Error(t, s.storage.Update(ctx, multipartTestAccessor(t, rel)))
			s.client.ReactionChain = s.client.ReactionChain[1:]
			state := revisionStateFromRelease(rel)
			state.Status = helmstatus.StatusSuperseded
			require.NoError(t, updateTestRevisionState(ctx, t, s.storage, revisionFromRelease(rel), state, UpdateRevisionStateOptions{}))
			got, err := s.backend.get(ctx, testNamespace, head.Key)
			require.NoError(t, err)
			assert.NotContains(t, got.Labels, "retired")
			assert.NotContains(t, got.Labels, "external")
			assert.NotContains(t, got.Annotations, "audit.example/id")
			assert.Equal(t, head.kubeMeta.Finalizers, got.kubeMeta.Finalizers)
			assert.Equal(t, head.kubeMeta.OwnerReferences, got.kubeMeta.OwnerReferences)
		})
	}
}

func TestMultipartUninstallFinalizesHeadlessObjects(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			for version := 1; version <= 3; version++ {
				rel := multipartTestRelease(t, version)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			}

			for version := 1; version <= 3; version++ {
				require.NoError(t, s.backend.delete(ctx, testNamespace, storageKey("multipart", version)))
			}

			require.NoError(t, s.backend.delete(ctx, testNamespace, multipartStateName("multipart", 2)))
			revs, err := s.storage.Revisions(ctx, "multipart")
			require.NoError(t, err)
			assert.Empty(t, revs)
			s.client.ClearActions()
			require.NoError(t, s.storage.FinalizeUninstall(ctx, "multipart"))
			assert.Zero(t, countActions(s.client.Actions(), "get"))
			assert.Zero(t, countActions(s.client.Actions(), "list"))
			objects, err := s.backend.multipartMetadata(ctx, testNamespace, "multipart", 0)
			require.NoError(t, err)
			assert.Empty(t, objects)
		})
	}
}

func TestOrdinaryHistoryStatusReusesExactPayload(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, operation := range []string{"create", "read", "stale", "unseen"} {
			for _, adapter := range []string{"direct", "embedded"} {
				t.Run(string(kind)+"/"+adapter+"/"+operation, func(t *testing.T) {
					s := newTestMultipartStorage(t, kind)

					var storage ReleaseStorager = s.storage
					if adapter == "embedded" {
						storage = struct{ ReleaseStorager }{ReleaseStorager: storage}
					}

					rel := newTestReleaseWithStatus("ordinary", 1, helmstatus.StatusDeployed)
					rel.Config = map[string]any{"exact": json.Number("9007199254740993")}

					h, err := BuildHistory(ctx, rel.Name, storage)
					require.NoError(t, err)

					// Model an admission controller modifying metadata before the API records the object.
					s.client.PrependReactor("create", s.backend.gvr().Resource, func(action k8stesting.Action) (bool, runtime.Object, error) {
						object := action.(k8stesting.CreateAction).GetObject().(metav1.Object)
						annotations := object.GetAnnotations()
						annotations["admission.example/keep"] = "yes"
						object.SetAnnotations(annotations)
						object.SetFinalizers([]string{"example/hold"})

						return false, nil, nil
					})

					full := multipartTestAccessor(t, rel)
					require.NoError(t, h.CreateRelease(ctx, full))

					if operation != "create" {
						newCommand := newReleaseStorage(testNamespace, s.backend, s.storage.historyLimit)

						storage = newCommand
						if adapter == "embedded" {
							storage = struct{ ReleaseStorager }{ReleaseStorager: storage}
						}

						h, err = BuildHistory(ctx, rel.Name, storage)
						require.NoError(t, err)

						if operation != "unseen" {
							data, found, err := h.LoadLastRevision(ctx, LoadRevisionOptions{Resources: true})
							require.NoError(t, err)
							require.True(t, found)

							full, err = FullRevisionAccessor(ctx, data)
							require.NoError(t, err)
						}
					}

					if operation == "stale" {
						head, err := s.backend.get(ctx, testNamespace, storageKey(rel.Name, 1))
						require.NoError(t, err)

						head.Annotations["changed"] = "after-read"
						require.NoError(t, s.backend.update(ctx, head))
					}

					if operation == "stale" || operation == "unseen" {
						full = nil
					}

					s.client.ClearActions()

					state := revisionStateFromRelease(rel)
					state.Status = helmstatus.StatusSuperseded
					require.NoError(t, h.UpdateReleaseState(ctx, revisionFromRelease(rel), state, UpdateReleaseStateOptions{FullRelease: full}))

					want := 0
					if operation == "stale" || operation == "unseen" {
						want = 1
					}

					assert.Equal(t, want, countActions(s.client.Actions(), "get"))
					s.client.ClearActions()

					loaded, err := h.Release(ctx, 1)
					require.NoError(t, err)
					assert.Equal(t, "superseded", loaded.Labels()["status"])
					loaded.Config()["exact"] = "caller modification"
					again, err := h.Release(ctx, 1)
					require.NoError(t, err)
					assert.Equal(t, json.Number("9007199254740993"), again.Config()["exact"])
					assert.Equal(t, 2, countActions(s.client.Actions(), "get"), "independent reads do not share ordinary payloads")

					saved, err := s.backend.get(ctx, testNamespace, storageKey(rel.Name, 1))
					require.NoError(t, err)
					assert.Equal(t, "yes", saved.Annotations["admission.example/keep"])
					assert.Equal(t, []string{"example/hold"}, saved.kubeMeta.Finalizers)

					if operation == "stale" {
						assert.Equal(t, "after-read", saved.Annotations["changed"])
					}

					var raw struct{ Config map[string]json.RawMessage }
					require.NoError(t, decodeReleaseBody(saved.Body, &raw))
					assert.Equal(t, "9007199254740993", string(raw.Config["exact"]))
				})
			}
		}
	}
}

func TestPhysicallyDeletingRevision(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, key := range []string{storageKey("multipart", 1), multipartStateName("multipart", 1)} {
			t.Run(string(kind)+"/"+key, func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)
				rel := multipartTestRelease(t, 1)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(rel.Name, 2, helmstatus.StatusDeployed))))
				obj, err := s.backend.get(ctx, testNamespace, key)
				require.NoError(t, err)

				now := metav1.Now()
				obj.kubeMeta.DeletionTimestamp = &now
				require.NoError(t, s.backend.update(ctx, obj))
				_, err = s.storage.GetRelease(ctx, rel.Name, 1)
				require.ErrorIs(t, err, ErrRevisionDeleting)
				h, err := BuildHistory(ctx, rel.Name, s.storage)
				require.NoError(t, err)
				require.True(t, h.Revisions()[0].Deleting)
				latest, _, err := h.LastRelease(ctx)
				require.NoError(t, err)
				require.Equal(t, 2, latest.Version())
				require.NoError(t, s.backend.delete(ctx, testNamespace, storageKey(rel.Name, 2)))
				putTestCopiedMultipartHead(t, s, rel.Name, 1, 2)
				result, err := checkTestMutation(ctx, t, s.storage, rel.Name, CheckMutationOptions{ReleaseLocked: true})
				require.NoError(t, err)
				require.Zero(t, result.IgnoredRevision)
			})
		}
	}
}

func TestPreparingMultipartCannotAuthorizeTailCleanup(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			obj, state, err := s.backend.readMultipartState(ctx, revisionFromRelease(rel))
			require.NoError(t, err)

			state.Phase, state.Groups = multipartPhasePreparing, nil
			_, err = s.backend.changeMultipartState(ctx, obj, state)
			require.NoError(t, err)
			putTestCopiedMultipartHead(t, s, rel.Name, 1, 2)
			s.client.ClearActions()
			result, err := checkTestMutation(ctx, t, s.storage, rel.Name, CheckMutationOptions{ReleaseLocked: true})
			require.NoError(t, err)
			assert.Zero(t, result.IgnoredRevision)
			assert.Empty(t, s.client.Actions())
		})
	}
}

func TestSupersededRollbackRequiresEvidenceInMiddleRevision(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 2)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			terminal := newTestStoredObject(t, newTestReleaseWithStatus(rel.Name, 4, helmstatus.StatusFailed))
			terminal.Annotations = nil
			require.NoError(t, s.backend.create(ctx, terminal))

			for _, tc := range []struct {
				info string
				want bool
			}{
				{info: `{"description":"Rollback to 1"}`, want: true},
				{info: `{"description":"Custom","rollback_revision":1}`, want: true},
				{info: `{"description":"Rollback to 1","rollback_revision":0}`},
				{info: `{"description":"Rollback to 2"}`},
				{info: `{"description":"Rollback to 01"}`},
				{info: `{"description":"Upgrade complete"}`},
			} {
				head := newTestStoredObject(t, newTestReleaseWithStatus(rel.Name, 3, helmstatus.StatusSuperseded))
				head.Annotations = nil
				head.Body = []byte(base64.StdEncoding.EncodeToString([]byte(`{"info":` + tc.info + `}`)))
				require.NoError(t, s.backend.create(ctx, head))
				s.client.ClearActions()

				_, err := checkTestMutation(ctx, t, s.storage, rel.Name, CheckMutationOptions{ReadOnly: true})
				if tc.want {
					require.ErrorContains(t, err, "explicitly to revision 2")
				} else {
					require.NoError(t, err)
				}

				require.Len(t, s.client.Actions(), 1)
				assert.Equal(t, head.Key, s.client.Actions()[0].(k8stesting.GetAction).GetName())
				require.NoError(t, s.backend.delete(ctx, testNamespace, head.Key))
			}
		})
	}
}

func TestCommandStorageReusesMultipartState(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

			history, err := BuildHistory(ctx, rel.Name, s.storage)
			require.NoError(t, err)

			revisions := history.Revisions()
			require.Len(t, revisions, 1)
			s.client.ClearActions()

			revision := revisions[0]
			_, err = history.LoadRevision(ctx, revision, LoadRevisionOptions{Resources: true})
			require.NoError(t, err)
			require.NoError(t, history.CreateRelease(ctx, newTestReleaseAccessor(t, rel.Name, 2, helmstatus.StatusPendingUpgrade)))
			state := revisionStateFromRelease(rel)
			state.Status = helmstatus.StatusSuperseded
			require.NoError(t, history.UpdateReleaseState(ctx, revision, state, UpdateReleaseStateOptions{KeepDeployedTimestamps: true}))

			stateReads := 0
			for _, action := range s.client.Actions() {
				if get, ok := action.(k8stesting.GetAction); ok && get.GetName() == multipartStateName(rel.Name, 1) {
					stateReads++
				}
			}

			assert.Equal(t, 1, stateReads)
			s.client.ClearActions()
			require.NoError(t, history.UpdateReleaseState(ctx, revision, state, UpdateReleaseStateOptions{KeepDeployedTimestamps: true}))
			assert.Equal(t, state.Status.String(), history.Revisions()[0].Status)

			for _, action := range s.client.Actions() {
				if get, ok := action.(k8stesting.GetAction); ok {
					assert.NotEqual(t, storageKey(rel.Name, 1), get.GetName())
					assert.NotEqual(t, multipartStateName(rel.Name, 1), get.GetName())
				}
			}
		})
	}
}
