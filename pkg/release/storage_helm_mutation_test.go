package release

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stesting "k8s.io/client-go/testing"

	"github.com/werf/logboek"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

func TestMultipartRescueRetainsSourceThroughReservationFailure(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, headKind := range []string{"linked", "missing", "ordinary"} {
			t.Run(string(kind)+"/"+headKind, func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)

				source := multipartTestRelease(t, 2)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, source)))
				obj, state, err := s.backend.readMultipartState(ctx, revisionFromRelease(source))
				require.NoError(t, err)

				if headKind != "linked" {
					require.NoError(t, s.backend.delete(ctx, testNamespace, storageKey(source.Name, 2)))

					if headKind == "ordinary" {
						ordinary := newTestReleaseWithStatus(source.Name, 2, helmreleasecommon.StatusSuperseded)
						ordinary.Config = map[string]any{"installation": "new"}
						head := newTestStoredObject(t, ordinary)
						head.Annotations = nil
						require.NoError(t, s.backend.create(ctx, head))
					}
				}

				statuses := []helmreleasecommon.Status{helmreleasecommon.StatusSuperseded, helmreleasecommon.StatusFailed}
				if headKind == "ordinary" {
					statuses = []helmreleasecommon.Status{helmreleasecommon.StatusPendingRollback, helmreleasecommon.StatusDeployed}
				}

				for v, status := range statuses {
					rel := newTestReleaseWithStatus(source.Name, 3+v, status)
					rel.Info.Description = "Rollback to 1"
					head := newTestStoredObject(t, rel)
					head.Annotations = nil
					require.NoError(t, s.backend.create(ctx, head))
				}

				if headKind != "linked" {
					h, err := BuildHistory(ctx, source.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
					require.NoError(t, err)
					rescue, err := h.HandleFailedHelmOperations(ctx, HandleFailedHelmOperationsOptions{RollbackRevision: 2})
					require.NoError(t, err)
					require.Nil(t, rescue)

					if headKind == "ordinary" {
						target, err := h.Release(ctx, 2)
						require.NoError(t, err)
						require.Equal(t, "new", target.Config()["installation"])
					}

					return
				}

				s.storage.historyLimit = 1

				next := multipartTestRelease(t, 5)
				h, err := BuildHistory(ctx, source.Name, newReleaseStorage(testNamespace, s.backend, s.storage.historyLimit), BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
				require.NoError(t, err)
				_, err = h.HandleFailedHelmOperations(ctx, HandleFailedHelmOperationsOptions{ReadOnly: true})
				require.ErrorContains(t, err, "explicitly to revision 2")
				rescue, err := h.HandleFailedHelmOperations(ctx, HandleFailedHelmOperationsOptions{RollbackRevision: 2})
				require.NoError(t, err)
				require.Equal(t, source.Config, rescue.Config())

				for _, denied := range []bool{true, false} {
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
				}

				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(source.Name, 6, helmreleasecommon.StatusDeployed))))
				_, err = s.backend.getObjectMetadata(ctx, testNamespace, obj.Key)
				require.ErrorIs(t, err, ErrReleaseNotFound)
			})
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
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(rel.Name, 2, helmreleasecommon.StatusDeployed))))
				obj, err := s.backend.get(ctx, testNamespace, key)
				require.NoError(t, err)

				now := metav1.Now()
				obj.kubeMeta.DeletionTimestamp = &now
				require.NoError(t, s.backend.update(ctx, obj))
				h, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
				require.NoError(t, err)
				require.True(t, historyRevisions(t, h)[0].Deleting)
				latest, _, err := lastTestRelease(ctx, h)
				require.NoError(t, err)
				require.Equal(t, 2, latest.Version())
				require.NoError(t, s.backend.delete(ctx, testNamespace, storageKey(rel.Name, 2)))
				tail := newTestStoredObject(t, newTestReleaseWithStatus(rel.Name, 2, helmreleasecommon.StatusPendingRollback))
				tail.Annotations = nil
				require.NoError(t, s.backend.create(ctx, tail))
				_, err = handleTestFailedHelmOperations(ctx, t, s.storage, rel.Name, HandleFailedHelmOperationsOptions{})
				require.NoError(t, err)
				_, err = s.backend.get(ctx, rel.Namespace, tail.Key)
				require.NoError(t, err)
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

			s.client.PrependReactor("update", s.backend.gvr().Resource, func(a k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, assert.AnError
			})
			require.Error(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			s.client.ReactionChain = s.client.ReactionChain[1:]
			putTestCopiedMultipartHead(t, s, rel.Name, 1, 2)
			h, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
			require.NoError(t, err)
			_, err = h.HandleFailedHelmOperations(ctx, HandleFailedHelmOperationsOptions{})
			require.NoError(t, err)
			require.Len(t, historyRevisions(t, h), 1)
			assert.Equal(t, 2, historyRevisions(t, h)[0].Version)

			_, err = s.backend.get(ctx, rel.Namespace, storageKey(rel.Name, 2))
			require.NoError(t, err)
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
			terminal := newTestStoredObject(t, newTestReleaseWithStatus(rel.Name, 4, helmreleasecommon.StatusFailed))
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
				head := newTestStoredObject(t, newTestReleaseWithStatus(rel.Name, 3, helmreleasecommon.StatusSuperseded))
				head.Annotations = nil
				head.Body = []byte(base64.StdEncoding.EncodeToString([]byte(`{"info":` + tc.info + `}`)))
				require.NoError(t, s.backend.create(ctx, head))
				s.client.ClearActions()

				_, err := handleTestFailedHelmOperations(ctx, t, s.storage, rel.Name, HandleFailedHelmOperationsOptions{ReadOnly: true})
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

func TestHelmPendingRollbackCleanup(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, copied := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/copied-%t", kind, copied), func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)
				rls := multipartTestRelease(t, 1)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
				state, _, err := s.backend.readMultipartState(ctx, revisionFromRelease(rls))
				require.NoError(t, err)

				if copied {
					putTestCopiedMultipartHead(t, s, rls.Name, 1, 2)
				} else {
					obj := newTestStoredObject(t, newTestReleaseWithStatus(rls.Name, 2, helmreleasecommon.StatusPendingRollback))
					obj.Annotations = nil
					require.NoError(t, s.backend.create(ctx, obj))
				}

				s.client.ClearActions()
				s.metadataClient.ClearActions()
				h, err := BuildHistory(ctx, rls.Name, s.storage, BuildHistoryOptions{
					HandleFailedHelmOperationsOptions: HandleFailedHelmOperationsOptions{ReadOnly: true},
				})
				require.NoError(t, err)
				assert.Len(t, historyRevisions(t, h), 1)
				assert.Empty(t, s.client.Actions())

				require.ErrorIs(t, h.CreateRelease(ctx, newTestReleaseAccessor(t, rls.Name, 1, helmreleasecommon.StatusDeployed)), ErrReleaseExists)
				revisions, err := h.Revisions(ctx)
				require.NoError(t, err)
				require.Len(t, revisions, 1)
				assert.Equal(t, 1, revisions[0].Version)
				assert.Empty(t, s.client.Actions(), "refresh must not delete the hidden rollback tail")
				s.metadataClient.ClearActions()

				_, err = h.HandleFailedHelmOperations(ctx, HandleFailedHelmOperationsOptions{})
				require.NoError(t, err)
				assert.Empty(t, s.metadataClient.Actions())
				require.Len(t, s.client.Actions(), 1)
				deletion, ok := s.client.Actions()[0].(k8stesting.DeleteAction)
				require.True(t, ok)
				assert.Equal(t, storageKey(rls.Name, 2), deletion.GetName())
				assert.NotNil(t, deletion.GetDeleteOptions().Preconditions)

				after, _, err := s.backend.readMultipartState(ctx, revisionFromRelease(rls))
				require.NoError(t, err)
				assert.Equal(t, state.ResourceVersion, after.ResourceVersion)

				got, err := getTestRelease(ctx, s.storage, rls.Name, 1)
				require.NoError(t, err)
				assert.Equal(t, rls.Config, got.Config())
			})
		}
	}
}

func TestHelmCopiedRollbackTailAfterOrdinaryRevision(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, test := range []struct {
			name   string
			status helmreleasecommon.Status
			origin string
		}{
			{name: "deployed", status: helmreleasecommon.StatusDeployed},
			{name: "ordinary pending rollback", status: helmreleasecommon.StatusPendingRollback},
			{name: "guard from another release", status: helmreleasecommon.StatusPendingRollback, origin: `{"name":"other","namespace":"test-ns","revision":1}`},
		} {
			t.Run(string(kind)+"/"+test.name, func(t *testing.T) {
				ctx := logboek.NewContext(t.Context(), logboek.DefaultLogger())
				s := newTestMultipartStorage(t, kind)
				source := multipartTestRelease(t, 1)
				source.Info.Status = helmreleasecommon.StatusSuperseded
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, source)))

				release := newTestReleaseWithStatus(source.Name, 2, test.status)
				release.Manifest = source.Manifest

				if test.origin != "" {
					release.Manifest = multipartManifest
					release.Chart = source.Chart
					release.Chart.Metadata.Annotations = map[string]string{multipartOriginAnnotation: test.origin}
				}

				ordinary := newTestStoredObject(t, release)
				ordinary.Annotations = nil
				require.NoError(t, s.backend.create(ctx, ordinary))
				putTestCopiedMultipartHead(t, s, source.Name, 1, 3)
				putTestCopiedMultipartHead(t, s, source.Name, 1, 4)
				require.NoError(t, s.backend.delete(ctx, source.Namespace, storageKey(source.Name, 1)))

				h, err := BuildHistory(ctx, source.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
				require.NoError(t, err)
				s.client.ClearActions()

				_, err = h.HandleFailedHelmOperations(ctx, HandleFailedHelmOperationsOptions{ReadOnly: true})
				require.NoError(t, err)
				require.Len(t, historyRevisions(t, h), 1)
				assert.Equal(t, 2, historyRevisions(t, h)[0].Version)
				assert.Zero(t, countActions(s.client.Actions(), "delete"))

				_, err = BuildHistory(ctx, source.Name, s.storage, BuildHistoryOptions{})
				require.NoError(t, err)

				var deleted []string
				for _, action := range s.client.Actions() {
					if action.GetVerb() == "delete" {
						deletion := action.(k8stesting.DeleteAction)
						deleted = append(deleted, deletion.GetName())
						preconditions := deletion.GetDeleteOptions().Preconditions
						require.NotNil(t, preconditions)
						assert.NotNil(t, preconditions.UID)
						assert.NotNil(t, preconditions.ResourceVersion)
					}
				}

				assert.Equal(t, []string{storageKey(source.Name, 4), storageKey(source.Name, 3)}, deleted)

				h, err = BuildHistory(ctx, source.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
				require.NoError(t, err)
				require.Len(t, historyRevisions(t, h), 1)
				assert.Equal(t, 2, historyRevisions(t, h)[0].Version)
			})
		}
	}
}

func TestHelmPendingRollbackCleanupRejectsUpdatedTail(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))

			tail := newTestStoredObject(t, newTestReleaseWithStatus(rls.Name, 2, helmreleasecommon.StatusPendingRollback))
			tail.Annotations = nil
			require.NoError(t, s.backend.create(ctx, tail))
			h, err := BuildHistory(ctx, rls.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
			require.NoError(t, err)

			tail.Labels[storageLabelStatus] = helmreleasecommon.StatusFailed.String()
			require.NoError(t, s.backend.update(ctx, tail))
			s.metadataClient.ClearActions()

			_, err = h.HandleFailedHelmOperations(ctx, HandleFailedHelmOperationsOptions{})
			require.True(t, apierrors.IsConflict(err), "%v", err)
			assert.Empty(t, s.metadataClient.Actions())

			observed, err := s.backend.getObjectMetadata(ctx, testNamespace, tail.Key)
			require.NoError(t, err)
			assert.Equal(t, tail.UID, observed.UID)
			assert.Equal(t, tail.ResourceVersion, observed.ResourceVersion)
			assert.Equal(t, helmreleasecommon.StatusFailed.String(), observed.Labels[storageLabelStatus])
		})
	}
}

func TestHelmRollbackHistory(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, test := range []struct {
			name                                            string
			pending, terminal                               int
			status                                          helmreleasecommon.Status
			marker, origin, orphan, closed, copied, blocked bool
		}{
			{name: "deployed", pending: 2, terminal: 3, status: helmreleasecommon.StatusDeployed, blocked: true},
			{name: "failed", pending: 2, terminal: 3, status: helmreleasecommon.StatusFailed, blocked: true},
			{name: "orphan evidence", pending: 2, terminal: 3, status: helmreleasecommon.StatusFailed, orphan: true},
			{name: "ordinary upgrade", terminal: 2, status: helmreleasecommon.StatusDeployed},
			{name: "source gap", pending: 3, terminal: 4, status: helmreleasecommon.StatusDeployed},
			{name: "terminal gap", pending: 2, terminal: 4, status: helmreleasecommon.StatusDeployed},
			{name: "annotation present", pending: 2, terminal: 3, status: helmreleasecommon.StatusDeployed, marker: true},
			{name: "origin present", pending: 2, terminal: 3, status: helmreleasecommon.StatusDeployed, origin: true},
			{name: "copied guard", pending: 2, terminal: 3, status: helmreleasecommon.StatusDeployed, copied: true},
			{name: "closed", pending: 2, terminal: 3, status: helmreleasecommon.StatusFailed, closed: true},
		} {
			t.Run(string(kind)+"/"+test.name, func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)
				rls := multipartTestRelease(t, 1)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))

				if test.copied {
					putTestCopiedMultipartHead(t, s, rls.Name, 1, test.pending)
				} else if test.pending > 0 {
					pending := newTestReleaseWithStatus(rls.Name, test.pending, helmreleasecommon.StatusPendingRollback)
					if test.origin {
						pending.Chart = rls.Chart
						pending.Chart.Metadata.Annotations = map[string]string{multipartOriginAnnotation: "present"}
					}

					obj := newTestStoredObject(t, pending)

					obj.Annotations = nil
					if test.marker {
						obj.Annotations = map[string]string{storageAnnotationReleaseVersion: "v2"}
					}

					require.NoError(t, s.backend.create(ctx, obj))
				}

				terminal := newTestStoredObject(t, newTestReleaseWithStatus(rls.Name, test.terminal, test.status))
				terminal.Annotations = nil
				require.NoError(t, s.backend.create(ctx, terminal))

				if test.closed {
					require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 4, helmreleasecommon.StatusDeployed))))
				}

				if test.orphan {
					require.NoError(t, s.backend.delete(ctx, testNamespace, storageKey(rls.Name, 1)))
				}

				h, err := BuildHistory(ctx, rls.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
				require.NoError(t, err)
				s.client.ClearActions()

				_, err = h.HandleFailedHelmOperations(ctx, HandleFailedHelmOperationsOptions{})
				if test.blocked {
					require.ErrorContains(t, err, "revision 1")
				} else {
					require.NoError(t, err)
				}

				for _, action := range s.client.Actions() {
					assert.Equal(t, "get", action.GetVerb())
					assert.Equal(t, storageKey(rls.Name, test.pending), action.(k8stesting.GetAction).GetName())
				}

				if test.blocked {
					rescue, err := h.HandleFailedHelmOperations(ctx, HandleFailedHelmOperationsOptions{RollbackRevision: 1})
					require.NoError(t, err)
					require.NotNil(t, rescue)
					assert.Equal(t, rls.Config, rescue.Config())
				}
			})
		}
	}
}

func TestHelmUninstallUsesLinkedState(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			var output bytes.Buffer

			ctx := logboek.NewContext(context.Background(), logboek.NewLogger(&output, &output))
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
			require.NoError(t, err)

			head.Labels[storageLabelStatus] = "uninstalling"
			require.NoError(t, s.backend.update(ctx, head))
			h, err := BuildHistory(ctx, rls.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
			require.NoError(t, err)
			s.client.ClearActions()

			_, err = h.HandleFailedHelmOperations(ctx, HandleFailedHelmOperationsOptions{})
			require.NoError(t, err)
			assert.Contains(t, output.String(), "unsuccessful Helm uninstall")
			assert.Equal(t, "deployed", historyRevisions(t, h)[0].Status)
			assert.Empty(t, s.client.Actions())
		})
	}
}

func TestHandleFailedHelmOperationsKeepsPendingRollbackWrittenByNelm(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			head := newTestStoredObject(t, newTestReleaseWithStatus(rls.Name, 2, helmreleasecommon.StatusPendingRollback))
			head.Annotations = map[string]string{storageAnnotationReleaseVersion: "v2"}
			require.NoError(t, s.backend.create(ctx, head))

			h, err := BuildHistory(ctx, rls.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
			require.NoError(t, err)
			s.client.ClearActions()

			_, err = h.HandleFailedHelmOperations(ctx, HandleFailedHelmOperationsOptions{})
			require.NoError(t, err)
			assert.Len(t, historyRevisions(t, h), 2)
			assert.Zero(t, countActions(s.client.Actions(), "delete"))
		})
	}
}

func TestHelmRollbackAfterMultipartPlaceholder(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, scenario := range []string{"single rollback", "second rollback", "missing revision", "ordinary head with placeholder label"} {
			t.Run(string(kind)+"/"+scenario, func(t *testing.T) {
				var output bytes.Buffer

				ctx := logboek.NewContext(t.Context(), logboek.NewLogger(&output, &output))
				s := newTestMultipartStorage(t, kind)
				source := multipartTestRelease(t, 2)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, source)))

				switch scenario {
				case "single rollback", "second rollback":
					s.client.PrependReactor("update", s.backend.gvr().Resource, func(k8stesting.Action) (bool, runtime.Object, error) {
						return true, nil, apierrors.NewTimeoutError("commit pending", 1)
					})
					require.Error(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, 3))))
					s.client.ReactionChain = s.client.ReactionChain[1:]
				case "ordinary head with placeholder label":
					head := newTestStoredObject(t, newTestReleaseWithStatus(source.Name, 3, helmreleasecommon.StatusDeployed))
					head.Labels[multipartPlaceholderLabel] = "3.unrelated"
					require.NoError(t, s.backend.create(ctx, head))
				}

				tail := newTestStoredObject(t, newTestReleaseWithStatus(source.Name, 4, helmreleasecommon.StatusPendingRollback))
				tail.Annotations = nil
				require.NoError(t, s.backend.create(ctx, tail))

				if scenario == "second rollback" {
					next := newTestStoredObject(t, newTestReleaseWithStatus(source.Name, 5, helmreleasecommon.StatusDeployed))
					next.Annotations = nil
					require.NoError(t, s.backend.create(ctx, next))
				}

				h, err := BuildHistory(ctx, source.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
				require.NoError(t, err)

				_, err = h.HandleFailedHelmOperations(ctx, HandleFailedHelmOperationsOptions{ReadOnly: true})
				switch scenario {
				case "missing revision":
					require.NoError(t, err)
					_, err = h.HandleFailedHelmOperations(ctx, HandleFailedHelmOperationsOptions{})
					require.NoError(t, err)
					_, err = s.backend.get(ctx, source.Namespace, tail.Key)
					require.NoError(t, err)
				case "ordinary head with placeholder label":
					require.ErrorContains(t, err, "invalid multipart placeholder")
					_, err = h.HandleFailedHelmOperations(ctx, HandleFailedHelmOperationsOptions{})
					require.ErrorContains(t, err, "invalid multipart placeholder")
					_, err = s.backend.get(ctx, source.Namespace, tail.Key)
					require.NoError(t, err)
				case "single rollback":
					require.NoError(t, err)
					_, err = s.backend.get(ctx, source.Namespace, tail.Key)
					require.NoError(t, err)
					_, err = h.HandleFailedHelmOperations(ctx, HandleFailedHelmOperationsOptions{})
					require.NoError(t, err)
					last, found, err := h.LoadLastRevision(ctx, LoadRevisionOptions{Resources: true})
					require.NoError(t, err)
					require.True(t, found)
					assert.Equal(t, 2, last.Revision.Version)
					assert.Equal(t, source.Manifest, last.Resources.Manifest)
					_, err = s.backend.get(ctx, source.Namespace, tail.Key)
					require.ErrorIs(t, err, ErrReleaseNotFound)
					_, err = s.backend.get(ctx, source.Namespace, storageKey(source.Name, 3))
					require.NoError(t, err)
					require.NoError(t, h.CreateRelease(ctx, newTestReleaseAccessor(t, source.Name, 3, helmreleasecommon.StatusDeployed)))
					objects, err := s.backend.multipartMetadata(ctx, source.Namespace, source.Name, 3)
					require.NoError(t, err)
					require.Empty(t, objects)
				case "second rollback":
					require.ErrorContains(t, err, "explicitly to revision 2")
					_, err = h.HandleFailedHelmOperations(ctx, HandleFailedHelmOperationsOptions{})
					require.ErrorContains(t, err, "explicitly to revision 2")
					recovered, err := h.HandleFailedHelmOperations(ctx, HandleFailedHelmOperationsOptions{RollbackRevision: 2})
					require.NoError(t, err)
					require.Equal(t, source.Config, recovered.Config())
					require.NoError(t, h.CreateRelease(ctx, newTestReleaseAccessor(t, source.Name, 6, helmreleasecommon.StatusPendingRollback)))
					_, err = s.backend.get(ctx, source.Namespace, storageKey(source.Name, 3))
					require.NoError(t, err)
					_, _, err = s.backend.readMultipartState(ctx, Revision{Name: source.Name, Namespace: source.Namespace, Version: 3})
					require.NoError(t, err)
				}
			})
		}
	}
}
