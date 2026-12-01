package release

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	apimeta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime"
	k8stesting "k8s.io/client-go/testing"

	"github.com/werf/logboek"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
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
			obj, state, err := s.backend.readMultipartState(ctx, revisionFromRelease(rls))
			require.NoError(t, err)

			state.Deleting = true
			_, err = s.backend.changeMultipartState(ctx, obj, state)
			require.NoError(t, err)
			latest, err := s.storage.GetRelease(ctx, rls.Name, 0)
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

				h, err := BuildHistory(ctx, rls.Name, s.storage)
				require.NoError(t, err)
				s.client.ClearActions()

				_, err = h.CheckMutation(ctx, CheckMutationOptions{})
				require.ErrorContains(t, err, "lock")
				_, err = h.CheckMutation(ctx, CheckMutationOptions{ReadOnly: true})
				require.NoError(t, err)
				assert.Len(t, h.Revisions(), 1)
				assert.Empty(t, s.client.Actions())

				_, err = h.CheckMutation(ctx, CheckMutationOptions{ReleaseLocked: true})
				require.NoError(t, err)
				require.Len(t, s.client.Actions(), 1)
				deletion, ok := s.client.Actions()[0].(k8stesting.DeleteAction)
				require.True(t, ok)
				assert.Equal(t, storageKey(rls.Name, 2), deletion.GetName())
				assert.NotNil(t, deletion.GetDeleteOptions().Preconditions)

				after, _, err := s.backend.readMultipartState(ctx, revisionFromRelease(rls))
				require.NoError(t, err)
				assert.Equal(t, state.ResourceVersion, after.ResourceVersion)

				got, err := s.storage.GetRelease(ctx, rls.Name, 1)
				require.NoError(t, err)
				assert.Equal(t, rls.Config, got.Config())
			})
		}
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
			{name: "orphan evidence", pending: 2, terminal: 3, status: helmreleasecommon.StatusFailed, orphan: true, blocked: true},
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

				h, err := BuildHistory(ctx, rls.Name, s.storage)
				require.NoError(t, err)
				s.client.ClearActions()

				_, err = h.CheckMutation(ctx, CheckMutationOptions{})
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
					rescue, err := h.CheckMutation(ctx, CheckMutationOptions{RollbackRevision: 1})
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
			h, err := BuildHistory(ctx, rls.Name, s.storage)
			require.NoError(t, err)
			s.client.ClearActions()

			_, err = h.CheckMutation(ctx, CheckMutationOptions{ReleaseLocked: true})
			require.NoError(t, err)
			assert.Contains(t, output.String(), "unsuccessful Helm uninstall")
			assert.Equal(t, "deployed", h.Revisions()[0].Status)
			assert.Empty(t, s.client.Actions())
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
			obj, state, err := s.backend.readMultipartState(ctx, rev)
			require.NoError(t, err)

			state.Deleting = true
			_, err = s.backend.changeMultipartState(ctx, obj, state)
			require.NoError(t, err)
			_, err = s.storage.LoadRevisionSummary(ctx, rev)
			require.ErrorIs(t, err, ErrRevisionDeleting)
			require.ErrorContains(t, err, testNamespace+"/"+rls.Name+" revision 1")
			require.ErrorContains(t, err, obj.Key)
			_, err = s.storage.GetRelease(ctx, rls.Name, 1)
			require.ErrorIs(t, err, ErrRevisionDeleting)
			require.ErrorContains(t, err, testNamespace+"/"+rls.Name+" revision 1")
			require.ErrorContains(t, err, obj.Key)
			_, err = s.storage.GetRelease(ctx, rls.Name, 0)
			require.ErrorIs(t, err, ErrRevisionDeleting)
			require.ErrorContains(t, err, testNamespace+"/"+rls.Name+" revision 1")
			require.ErrorContains(t, err, obj.Key)
			_, err = s.storage.Revisions(ctx, rls.Name)
			require.ErrorIs(t, err, ErrRevisionDeleting)
			require.ErrorContains(t, err, testNamespace+"/"+rls.Name+" revision 1")
			require.ErrorContains(t, err, obj.Key)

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
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
		})
	}
}

func TestMultipartLinkRequiresSameIdentity(t *testing.T) {
	state := &storedObject{UID: "server-uid", Namespace: "team", Key: multipartStateName("app", 1), Labels: map[string]string{"owner": "nelm", "name": "app", "version": "1", multipartRoleLabel: "state"}}
	for _, test := range []struct {
		namespace, name, version, uid string
		matched                       bool
	}{
		{namespace: "team", name: "app", version: "1", uid: "server-uid", matched: true}, {namespace: "other", name: "app", version: "1", uid: "server-uid", matched: false}, {namespace: "team", name: "other", version: "1", uid: "server-uid", matched: false}, {namespace: "team", name: "app", version: "2", uid: "server-uid", matched: false}, {namespace: "team", name: "app", version: "1", uid: "", matched: false}, {namespace: "team", name: "app", version: "1", uid: "other", matched: false},
	} {
		head := &storedObject{Namespace: test.namespace, Key: "sh.helm.release.v1." + test.name + ".v" + test.version, Labels: map[string]string{"name": test.name, "version": test.version, "owner": "helm", multipartStateUIDLabel: test.uid}}
		assert.Equal(t, test.matched, linkedMultipartHead(head, state))
	}
}

func TestMultipartOrphanCleanup(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, limit := range []int{0, 3} {
			t.Run(fmt.Sprintf("%s/limit-%d", kind, limit), func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)
				s.storage.historyLimit = limit
				rls := multipartTestRelease(t, 1)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
				state, _, err := s.backend.readMultipartState(ctx, revisionFromRelease(rls))
				require.NoError(t, err)
				head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
				require.NoError(t, err)
				assert.Equal(t, state.UID, head.Labels["werf.io/nelm-storage-state-uid"])

				ordinary := newTestReleaseWithStatus(rls.Name, 1, helmreleasecommon.StatusFailed)
				ordinary.Manifest = "real ordinary manifest"
				replacement := newTestStoredObject(t, ordinary)
				replacement.UID, replacement.ResourceVersion = head.UID, head.ResourceVersion
				replacement.Labels["werf.io/nelm-storage-state-uid"] = "different"
				require.NoError(t, s.backend.update(ctx, replacement))
				history, err := BuildHistory(ctx, rls.Name, s.storage)
				require.NoError(t, err)

				revs := history.Revisions()
				require.Len(t, revs, 1)
				assert.False(t, revs[0].Multipart)

				got, err := s.storage.GetRelease(ctx, rls.Name, 1)
				require.NoError(t, err)
				assert.Equal(t, ordinary.Manifest, got.Manifest())
				next := multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 2, helmreleasecommon.StatusDeployed))

				s.client.PrependReactor("delete", s.backend.gvr().Resource, func(k8stesting.Action) (bool, runtime.Object, error) { return true, nil, assert.AnError })
				s.client.ClearActions()
				require.Error(t, createTestRevision(ctx, t, s.storage, next))
				assert.Zero(t, countActions(s.client.Actions(), "create"))
				s.client.ReactionChain = s.client.ReactionChain[1:]
				s.client.ClearActions()
				require.NoError(t, createTestRevision(ctx, t, s.storage, next))

				var deletes []string
				for _, a := range s.client.Actions() {
					if a.GetVerb() == "delete" {
						deletes = append(deletes, a.(k8stesting.DeleteAction).GetName())
					}
				}

				require.Greater(t, len(deletes), 1)
				assert.Equal(t, state.Key, deletes[len(deletes)-1])

				for _, key := range deletes[:len(deletes)-1] {
					assert.Contains(t, key, ".part-")
				}

				gotHead, err := s.backend.get(ctx, testNamespace, head.Key)
				require.NoError(t, err)
				assert.Equal(t, replacement.ResourceVersion, gotHead.ResourceVersion)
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

			for _, key := range []string{multipartStateName(rls.Name, 1), storageKey(rls.Name, 1)} {
				client := &s.client.Fake
				if key == storageKey(rls.Name, 1) {
					client = &s.metadataClient.Fake
				}

				client.PrependReactor("get", s.backend.gvr().Resource, func(a k8stesting.Action) (bool, runtime.Object, error) {
					if a.(k8stesting.GetAction).GetName() == key {
						return true, nil, context.Canceled
					}

					return false, nil, nil
				})

				if key == multipartStateName(rls.Name, 1) {
					_, err := s.storage.ListRevisionSummaries(ctx, rls.Name, ListRevisionSummariesOptions{})
					require.ErrorIs(t, err, context.Canceled)
					_, err = s.storage.ListLatestSummaries(ctx, ListLatestSummariesOptions{})
					require.ErrorIs(t, err, context.Canceled)
				}

				selected := revisionFromRelease(rls)
				selected.Multipart = true
				_, err := s.storage.LoadRevisionSummary(ctx, selected)
				require.ErrorIs(t, err, context.Canceled)

				client.ReactionChain = client.ReactionChain[1:]
			}
		})
	}
}

func TestReservationAdmissionMetadataSurvivesPublication(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			s.client.PrependReactor("create", s.backend.gvr().Resource, func(a k8stesting.Action) (bool, runtime.Object, error) {
				metadata, err := apimeta.Accessor(a.(k8stesting.CreateAction).GetObject())
				require.NoError(t, err)

				if metadata.GetLabels()[multipartRoleLabel] == "state" {
					annotations := metadata.GetAnnotations()
					annotations["example.org/audit-id"] = "create-only"
					metadata.SetAnnotations(annotations)
					metadata.GetLabels()["example.org/policy"] = "admitted"
				}

				return false, nil, nil
			})

			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			obj, _, err := s.backend.readMultipartState(ctx, revisionFromRelease(rls))
			require.NoError(t, err)
			assert.Equal(t, "create-only", obj.Annotations["example.org/audit-id"])
			assert.Equal(t, "admitted", obj.Labels["example.org/policy"])
		})
	}
}

func TestStorageWrapperKeepsHelmMarkers(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			head := newTestStoredObject(t, newTestReleaseWithStatus(rls.Name, 2, helmreleasecommon.StatusPendingRollback))
			head.Annotations = map[string]string{storageAnnotationReleaseVersion: "v2"}
			require.NoError(t, s.backend.create(ctx, head))

			for _, storage := range []ReleaseStorager{s.storage, struct{ ReleaseStorager }{ReleaseStorager: s.storage}} {
				h, err := BuildHistory(ctx, rls.Name, storage)
				require.NoError(t, err)
				s.client.ClearActions()

				_, err = h.CheckMutation(ctx, CheckMutationOptions{ReleaseLocked: true})
				require.NoError(t, err)
				assert.Len(t, h.Revisions(), 2)
				assert.Zero(t, countActions(s.client.Actions(), "delete"))
			}
		})
	}
}
