package release

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	v2release "github.com/werf/nelm/v2/pkg/helm/intern/release/v2"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	helmstorage "github.com/werf/nelm/v2/pkg/helm/pkg/storage"
	helmdriver "github.com/werf/nelm/v2/pkg/helm/pkg/storage/driver"
	"github.com/werf/nelm/v2/pkg/kube"
)

func TestAccessorCopyAndSetStatus_V1PreservesDescriptionAndOriginal(t *testing.T) {
	original := &helmrelease.Release{
		Name: "myrelease",
		Info: &helmrelease.Info{
			Status:      helmreleasecommon.StatusDeployed,
			Description: "original description",
		},
	}

	acc, err := helmrel.NewAccessor(original)
	require.NoError(t, err)

	copied, err := acc.Copy()
	require.NoError(t, err)
	copied.SetStatus(helmreleasecommon.StatusFailed)

	copiedRel, ok := copied.Releaser().(*helmrelease.Release)
	require.True(t, ok)
	assert.Equal(t, helmreleasecommon.StatusFailed, copiedRel.Info.Status)
	assert.Equal(t, "original description", copiedRel.Info.Description)

	assert.Equal(t, helmreleasecommon.StatusDeployed, original.Info.Status, "original must not be mutated")
}

func TestAccessorCopyAndSetStatus_V2PreservesDescriptionAndOriginal(t *testing.T) {
	original := &v2release.Release{
		Name: "myrelease",
		Info: &v2release.Info{
			Status:      helmreleasecommon.StatusDeployed,
			Description: "original description",
		},
	}

	acc, err := helmrel.NewAccessor(original)
	require.NoError(t, err)

	copied, err := acc.Copy()
	require.NoError(t, err)
	copied.SetStatus(helmreleasecommon.StatusFailed)

	copiedRel, ok := copied.Releaser().(*v2release.Release)
	require.True(t, ok)
	assert.Equal(t, helmreleasecommon.StatusFailed, copiedRel.Info.Status)
	assert.Equal(t, "original description", copiedRel.Info.Description)

	assert.Equal(t, helmreleasecommon.StatusDeployed, original.Info.Status, "original must not be mutated")
}

func TestReleaseStorage_CreateAndUpdateWriteHelmFormat(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := context.Background()
			s := newTestKubeStorage(t, kind, testNamespace, 0)

			rls := newTestReleaseWithStatus("myrel", 1, helmreleasecommon.StatusPendingInstall)
			rls.Labels = map[string]string{"custom": "value"}

			acc, err := helmrel.NewAccessor(rls)
			require.NoError(t, err)
			require.NoError(t, createTestRevision(ctx, t, s.storage, acc))

			created, err := s.backend.get(ctx, testNamespace, "sh.helm.release.v1.myrel.v1")
			require.NoError(t, err)

			if kind == kubeStorageKindSecret {
				secret, err := s.client.CoreV1().Secrets(testNamespace).Get(ctx, "sh.helm.release.v1.myrel.v1", metav1.GetOptions{})
				require.NoError(t, err)
				assert.Equal(t, corev1.SecretType("helm.sh/release.v1"), secret.Type)
			}

			assert.Equal(t, "myrel", created.Labels["name"])
			assert.Equal(t, "helm", created.Labels["owner"])
			assert.Equal(t, "pending-install", created.Labels["status"])
			assert.Equal(t, "1", created.Labels["version"])
			assert.Equal(t, "value", created.Labels["custom"])
			assert.NotEmpty(t, created.Labels["createdAt"])

			loaded, err := getTestRelease(ctx, s.storage, "myrel", 1)
			require.NoError(t, err)

			loaded.SetStatus(helmreleasecommon.StatusDeployed)
			require.NoError(t, updateTestReleaseStatus(ctx, t, s.storage, loaded))

			updated, err := s.backend.get(ctx, testNamespace, "sh.helm.release.v1.myrel.v1")
			require.NoError(t, err)
			assert.Equal(t, "deployed", updated.Labels["status"])
			assert.Equal(t, created.Labels["createdAt"], updated.Labels["createdAt"], "update keeps the creation timestamp")
			assert.NotEmpty(t, updated.Labels["modifiedAt"])
			assert.Equal(t, "value", updated.Labels["custom"])

			rlsFromBody, err := decodeRelease(updated.Body)
			require.NoError(t, err)
			assert.Equal(t, helmreleasecommon.StatusDeployed, rlsFromBody.Info.Status, "the status is rewritten in the body too")

			relabeled, err := getTestRelease(ctx, s.storage, "myrel", 1)
			require.NoError(t, err)

			relabeledRls, err := ReleaserToV1Release(relabeled.Releaser())
			require.NoError(t, err)

			relabeledRls.Labels = map[string]string{"team": "new"}

			require.NoError(t, writeTestOrdinaryRelease(ctx, t, s.storage, relabeledRls))

			updated, err = s.backend.get(ctx, testNamespace, "sh.helm.release.v1.myrel.v1")
			require.NoError(t, err)
			assert.Equal(t, "new", updated.Labels["team"])
			assert.NotContains(t, updated.Labels, "custom")
		})
	}
}

func TestReleaseStorage_CreateExistingRevision(t *testing.T) {
	s := newMemoryReleaseStorage(t, newTestReleaseWithStatus("myrel", 1, helmreleasecommon.StatusDeployed))

	err := createTestRevision(context.Background(), t, s, newTestReleaseAccessor(t, "myrel", 1, helmreleasecommon.StatusDeployed))
	require.ErrorIs(t, err, ErrReleaseExists)
}

func TestReleaseStorage_CreatePrunesAfterHeadClassification(t *testing.T) {
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	s.storage.historyLimit = 3

	putTestKubeObject(t, s, newUndecodableTestStoredObject(t, testNamespace, "myrel", 1, helmreleasecommon.StatusSuperseded))
	putTestKubeRelease(t, s, newTestReleaseWithStatus("myrel", 2, helmreleasecommon.StatusSuperseded))
	putTestKubeRelease(t, s, newTestReleaseWithStatus("myrel", 3, helmreleasecommon.StatusSuperseded))
	putTestKubeRelease(t, s, newTestReleaseWithStatus("myrel", 4, helmreleasecommon.StatusDeployed))

	s.client.ClearActions()
	require.NoError(t, createTestRevision(context.Background(), t, s.storage, newTestReleaseAccessor(t, "myrel", 5, helmreleasecommon.StatusPendingUpgrade)))

	actions := s.client.Actions()
	for _, action := range actions {
		if action.GetVerb() == "get" {
			assert.NotContains(t, action.(k8stesting.GetAction).GetName(), ".part-", "pruning must not load payload parts")
		}
	}

	assert.Equal(t, 0, countActions(actions, "list"), "pruning must not list release bodies")
	assert.Equal(t, 2, countActions(actions, "delete"))
	assert.Equal(t, 1, countActions(actions, "create"))

	names := lo.Map(listTestKubeSecrets(t, s, testNamespace), func(secret corev1.Secret, _ int) string {
		return secret.Name
	})

	assert.ElementsMatch(t, []string{"sh.helm.release.v1.myrel.v3", "sh.helm.release.v1.myrel.v4", "sh.helm.release.v1.myrel.v5"}, names,
		"an undecodable revision is pruned like any other")
}

func TestReleaseStorage_CreatePrunesLikeHelm(t *testing.T) {
	deployed := helmreleasecommon.StatusDeployed
	superseded := helmreleasecommon.StatusSuperseded
	failed := helmreleasecommon.StatusFailed

	tests := []struct {
		name     string
		statuses []helmreleasecommon.Status
		limit    int
	}{
		{name: "steady history over the limit", statuses: []helmreleasecommon.Status{superseded, superseded, superseded, superseded, deployed}, limit: 3},
		{name: "deployed revision older than failed ones", statuses: []helmreleasecommon.Status{superseded, deployed, failed, failed, failed}, limit: 2},
		{name: "no deployed revision", statuses: []helmreleasecommon.Status{failed, failed, failed, failed}, limit: 3},
		{name: "two deployed revisions", statuses: []helmreleasecommon.Status{superseded, deployed, superseded, deployed}, limit: 2},
		{name: "under the limit", statuses: []helmreleasecommon.Status{superseded, deployed}, limit: 5},
		{name: "limit of one keeps only the deployed revision", statuses: []helmreleasecommon.Status{superseded, deployed, failed}, limit: 1},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var rels []*helmrelease.Release
			for i, status := range tt.statuses {
				rels = append(rels, newTestReleaseWithStatus("myrel", i+1, status))
			}

			newRel := newTestReleaseWithStatus("myrel", len(rels)+1, helmreleasecommon.StatusPendingUpgrade)

			helmDriver := helmdriver.NewMemory()
			helmDriver.SetNamespace(testNamespace)
			helmStorage := helmstorage.Init(helmDriver)
			helmStorage.MaxHistory = tt.limit

			for _, rls := range rels {
				require.NoError(t, helmDriver.Create(fmt.Sprintf("sh.helm.release.v1.%s.v%d", rls.Name, rls.Version), rls))
			}

			require.NoError(t, helmStorage.Create(newRel))

			helmHistory, err := helmStorage.History("myrel")
			require.NoError(t, err)

			var helmVersions []int
			for _, releaser := range helmHistory {
				acc, err := helmrel.NewAccessor(releaser)
				require.NoError(t, err)

				helmVersions = append(helmVersions, acc.Version())
			}

			slices.Sort(helmVersions)

			storage := newMemoryReleaseStorage(t, rels...)
			storage.historyLimit = tt.limit

			newAcc, err := helmrel.NewAccessor(newTestReleaseWithStatus("myrel", len(rels)+1, helmreleasecommon.StatusPendingUpgrade))
			require.NoError(t, err)
			require.NoError(t, createTestRevision(context.Background(), t, storage, newAcc))

			revisions, err := storage.Revisions(context.Background(), "myrel")
			require.NoError(t, err)

			var versions []int
			for _, revision := range revisions {
				versions = append(versions, revision.Version)
			}

			assert.Equal(t, helmVersions, versions)
		})
	}
}

func TestReleaseStorage_DeleteMissingRevision(t *testing.T) {
	s := newMemoryReleaseStorage(t)

	require.ErrorIs(t, deleteTestRevision(context.Background(), t, s, "myrel", 1), ErrReleaseNotFound)
}

func TestReleaseStorage_GetReleaseKeepsStorageLabels(t *testing.T) {
	s := newTestKubeStorage(t, kubeStorageKindSecret, testNamespace, 0)

	rls := newTestReleaseWithStatus("myrel", 2, helmreleasecommon.StatusDeployed)
	rls.Labels = map[string]string{"moduleChecksum": "bbb"}
	putTestKubeRelease(t, s, rls)

	rel, err := getTestRelease(context.Background(), s.storage, "myrel", 2)
	require.NoError(t, err)
	assert.Equal(t, "bbb", rel.Labels()["moduleChecksum"])
	assert.Equal(t, "helm", rel.Labels()["owner"])
	assert.Equal(t, "2", rel.Labels()["version"])
}

func TestReleaseStorage_GetReleaseLatestFetchesOneBody(t *testing.T) {
	s := newTestKubeStorage(t, kubeStorageKindSecret, testNamespace, 0)
	for _, version := range []int{1, 2, 9, 10, 11} {
		putTestKubeRelease(t, s, newTestReleaseWithStatus("myrel", version, helmreleasecommon.StatusSuperseded))
	}

	putTestKubeRelease(t, s, newTestReleaseWithStatus("otherrel", 99, helmreleasecommon.StatusDeployed))

	rel, err := getTestRelease(context.Background(), s.storage, "myrel", 0)
	require.NoError(t, err)
	assert.Equal(t, 11, rel.Version(), "the latest revision is the numeric maximum")

	assert.Equal(t, 1, countActions(s.client.Actions(), "get"))
	assert.Equal(t, 0, countActions(s.client.Actions(), "list"))
}

func TestReleaseStorage_GetReleaseLatestRelistsWhenLatestIsRemoved(t *testing.T) {
	s := newTestKubeStorage(t, kubeStorageKindSecret, testNamespace, 0)
	for _, version := range []int{1, 2, 4} {
		putTestKubeRelease(t, s, newTestReleaseWithStatus("myrel", version, helmreleasecommon.StatusSuperseded))
	}

	listings := [][]int{{1, 2, 3}, {1, 2, 4}}

	var calls int
	s.metadataClient.PrependReactor("list", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		if strings.Contains(action.(k8stesting.ListAction).GetListRestrictions().Labels.String(), "owner=nelm") {
			return true, &metav1.List{}, nil
		}

		require.Less(t, calls, len(listings))

		list := &metav1.List{}
		for _, version := range listings[calls] {
			list.Items = append(list.Items, runtime.RawExtension{Object: &metav1.PartialObjectMetadata{
				ObjectMeta: metav1.ObjectMeta{
					Namespace: testNamespace,
					Name:      storageKey("myrel", version),
					Labels:    map[string]string{"owner": "helm", "name": "myrel", "version": strconv.Itoa(version), "status": "superseded"},
				},
			}})
		}

		calls++

		return true, list, nil
	})

	rel, err := getTestRelease(context.Background(), s.storage, "myrel", 0)
	require.NoError(t, err)
	assert.Equal(t, 4, rel.Version())
	assert.Equal(t, 2, calls)
}

func TestReleaseStorage_GetReleaseLatestSkipsUnparseableVersion(t *testing.T) {
	s := newTestKubeStorage(t, kubeStorageKindSecret, testNamespace, 0)
	for _, version := range []int{1, 2, 11} {
		putTestKubeRelease(t, s, newTestReleaseWithStatus("myrel", version, helmreleasecommon.StatusSuperseded))
	}

	putTestKubeObject(t, s, &storedObject{Namespace: testNamespace, Key: "broken", Labels: map[string]string{"owner": "helm", "name": "myrel", "version": "not-a-number"}})
	putTestKubeRelease(t, s, newTestReleaseWithStatus("otherrel", 99, helmreleasecommon.StatusDeployed))

	rel, err := getTestRelease(context.Background(), s.storage, "myrel", 0)
	require.NoError(t, err)
	assert.Equal(t, 11, rel.Version())
}

func TestReleaseStorage_GetReleaseNotFound(t *testing.T) {
	s := newTestKubeStorage(t, kubeStorageKindSecret, testNamespace, 0)

	_, err := getTestRelease(context.Background(), s.storage, "absent", 0)
	require.ErrorIs(t, err, ErrReleaseNotFound)

	_, err = getTestRelease(context.Background(), s.storage, "absent", 3)
	require.ErrorIs(t, err, ErrReleaseNotFound)
}

func TestReleaseStorage_GetReleaseUndecodable(t *testing.T) {
	s := newTestKubeStorage(t, kubeStorageKindSecret, testNamespace, 0)
	putTestKubeObject(t, s, newUndecodableTestStoredObject(t, testNamespace, "myrel", 1, helmreleasecommon.StatusDeployed))

	_, err := getTestRelease(context.Background(), s.storage, "myrel", 0)
	require.ErrorIs(t, err, ErrReleaseUndecodable)
	require.NotErrorIs(t, err, ErrReleaseNotFound)
	assert.Contains(t, err.Error(), `"sh.helm.release.v1.myrel.v1"`)
	assert.Contains(t, err.Error(), `"test-ns"`)
}

func TestReleaseStorage_LatestRevisionsPaginates(t *testing.T) {
	pages := map[string]*metav1.PartialObjectMetadataList{
		"": newTestMetadataPage("page-1",
			map[string]string{"owner": "helm", "name": "a", "version": "1", "status": "superseded"}),
		"page-1": newTestMetadataPage("page-2"),
		"page-2": newTestMetadataPage("",
			map[string]string{"owner": "helm", "name": "a", "version": "2", "status": "deployed"},
			map[string]string{"owner": "helm", "name": "b", "version": "1", "status": "failed"}),
	}
	client := &pagedMetadataClient{pages: pages}
	storage := newReleaseStorage(testNamespace, newKubeStorageBackend(kubeStorageKindSecret, k8sfake.NewClientset(), client), 0)

	revisions, err := storage.LatestRevisions(context.Background(), LatestRevisionsOptions{})
	require.NoError(t, err)
	assert.Equal(t, []Revision{
		{Name: "a", Namespace: testNamespace, Status: "deployed", Version: 2},
		{Name: "b", Namespace: testNamespace, Status: "failed", Version: 1},
	}, revisions)
	assert.Equal(t, []string{"", "page-1", "page-2", "", "page-1", "page-2"}, lo.Map(client.requests, func(opts metav1.ListOptions, _ int) string { return opts.Continue }))

	for _, opts := range client.requests {
		assert.Equal(t, int64(kubeStoragePageSize), opts.Limit)
		assert.Contains(t, []string{"owner=helm", "owner=nelm," + multipartRoleLabel + "!=part"}, opts.LabelSelector)
	}
}

func TestReleaseStorage_LatestRevisionsSameNameInManyNamespaces(t *testing.T) {
	ctx := context.Background()
	s := newTestKubeStorage(t, kubeStorageKindSecret, "", 0)

	const namespaces = 20
	for i := range namespaces {
		for version := 1; version <= 3; version++ {
			putTestKubeRelease(t, s, newTestRelease(fmt.Sprintf("ns-%02d", i), "myrel", version, helmreleasecommon.StatusDeployed))
		}
	}

	revisions, err := s.storage.LatestRevisions(ctx, LatestRevisionsOptions{})
	require.NoError(t, err)
	require.Len(t, revisions, namespaces)

	assert.Equal(t, 2, countActions(s.metadataClient.Actions(), "list"))
	assert.Empty(t, s.client.Actions(), "listing reads no release bodies")

	for i, revision := range revisions {
		assert.Equal(t, fmt.Sprintf("ns-%02d", i), revision.Namespace)
		assert.Equal(t, 3, revision.Version)

		rel, err := s.storage.LoadRevision(ctx, revision, LoadRevisionOptions{})
		require.NoError(t, err)
		assert.Equal(t, revision.Namespace, rel.Revision.Namespace)
		assert.Equal(t, 3, rel.Revision.Version)
	}

	headReads := 0
	for _, action := range s.client.Actions() {
		if action.GetVerb() == "get" && strings.HasPrefix(action.(k8stesting.GetAction).GetName(), "sh.helm.release.") {
			headReads++
		}
	}

	assert.Equal(t, namespaces, headReads, "one release body is fetched per release")
	assert.Equal(t, 0, countActions(s.client.Actions(), "list"))
}

func TestReleaseStorage_LatestRevisionsSkipsObjectsThatAreNotRevisions(t *testing.T) {
	s := newTestKubeStorage(t, kubeStorageKindSecret, testNamespace, 0)
	putTestKubeRelease(t, s, newTestReleaseWithStatus("myrel", 1, helmreleasecommon.StatusDeployed))

	for i, labels := range []map[string]string{
		{"owner": "helm", "version": "5"},
		{"owner": "helm", "name": "myrel"},
		{"owner": "helm", "name": "myrel", "version": "garbage"},
	} {
		putTestKubeObject(t, s, &storedObject{Namespace: testNamespace, Key: fmt.Sprintf("stray-%d", i), Labels: labels})
	}

	revisions, err := s.storage.LatestRevisions(context.Background(), LatestRevisionsOptions{})
	require.NoError(t, err)
	assert.Equal(t, []Revision{{Annotations: map[string]string{storageAnnotationReleaseVersion: storageAnnotationReleaseVersionV1}, Name: "myrel", Namespace: testNamespace, Status: "deployed", Version: 1}}, revisions)
}

func TestReleaseStorage_ListRevisionSummariesPaginates(t *testing.T) {
	s := newTestKubeStorage(t, kubeStorageKindSecret, testNamespace, 0)

	pages := []struct {
		next    string
		version int
	}{
		{next: "page-1", version: 1},
		{version: 2},
	}
	pageByContinue := map[string]int{"": 0, "page-1": 1}

	for _, page := range pages {
		putTestKubeRelease(t, s, newTestReleaseWithStatus("myrel", page.version, helmreleasecommon.StatusSuperseded))
	}

	var calls int
	s.client.PrependReactor("list", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		calls++
		require.LessOrEqual(t, calls, len(pages))

		opts := action.(k8stesting.ListActionImpl).GetListOptions()
		assert.Equal(t, int64(kubeStoragePageSize), opts.Limit)

		page, found := pageByContinue[opts.Continue]
		require.True(t, found, "unexpected continue token %q", opts.Continue)

		obj := newTestStoredObject(t, newTestReleaseWithStatus("myrel", pages[page].version, helmreleasecommon.StatusSuperseded))

		list := &corev1.SecretList{Items: []corev1.Secret{*newKubeSecret(obj)}}
		list.Continue = pages[page].next

		return true, list, nil
	})

	summaries, err := s.storage.ListRevisionSummaries(context.Background(), "myrel", ListRevisionSummariesOptions{})
	require.NoError(t, err)

	assert.Equal(t, []int{1, 2}, summaryVersions(t, summaries))
	assert.Equal(t, 2, calls)
}

func TestReleaseStorage_ListRevisionSummariesReportsUndecodableRevision(t *testing.T) {
	s := newTestKubeStorage(t, kubeStorageKindSecret, testNamespace, 0)
	putTestKubeRelease(t, s, newTestReleaseWithStatus("myrel", 1, helmreleasecommon.StatusSuperseded))
	putTestKubeObject(t, s, newUndecodableTestStoredObject(t, testNamespace, "myrel", 2, helmreleasecommon.StatusDeployed))
	putTestKubeRelease(t, s, newTestReleaseWithStatus("otherrel", 1, helmreleasecommon.StatusDeployed))

	summaries, err := s.storage.ListRevisionSummaries(context.Background(), "myrel", ListRevisionSummariesOptions{})
	require.NoError(t, err)
	require.Len(t, summaries, 2)

	require.NoError(t, summaries[0].DecodeErr)
	assert.NotNil(t, summaries[0].Summary)
	require.ErrorIs(t, summaries[1].DecodeErr, ErrReleaseUndecodable)
	assert.Nil(t, summaries[1].Summary)
	assert.Equal(t, "deployed", summaries[1].Revision.Status)
	assert.Equal(t, 1, countActions(s.client.Actions(), "list"))
}

func TestReleaseStorage_ListRevisionSummariesSortsByVersion(t *testing.T) {
	s := newTestKubeStorage(t, kubeStorageKindSecret, testNamespace, 0)
	for _, version := range []int{2, 10, 1} {
		putTestKubeObject(t, s, newTestStoredObject(t, newTestRelease(testNamespace, "myrel", version, helmreleasecommon.StatusSuperseded)))
	}

	summaries, err := s.storage.ListRevisionSummaries(context.Background(), "myrel", ListRevisionSummariesOptions{})
	require.NoError(t, err)
	assert.Equal(t, []int{1, 2, 10}, summaryVersions(t, summaries))
}

func TestReleaseStorage_ListRevisionSummariesWithLimitInMemory(t *testing.T) {
	var rels []*helmrelease.Release
	for _, version := range []int{1, 2, 9, 10} {
		rels = append(rels, newTestReleaseWithStatus("myrel", version, helmreleasecommon.StatusSuperseded))
	}

	summaries, err := newMemoryReleaseStorage(t, rels...).ListRevisionSummaries(context.Background(), "myrel", ListRevisionSummariesOptions{Limit: 2})
	require.NoError(t, err)

	assert.Equal(t, []int{9, 10}, summaryVersions(t, summaries))
}

func TestReleaseStorage_ListRevisionSummariesWithLimitReadsOnlyNewestBodies(t *testing.T) {
	s := newTestKubeStorage(t, kubeStorageKindSecret, testNamespace, 0)
	for _, version := range []int{1, 2, 9, 10} {
		putTestKubeRelease(t, s, newTestReleaseWithStatus("myrel", version, helmreleasecommon.StatusSuperseded))
	}

	putTestKubeObject(t, s, newUndecodableTestStoredObject(t, testNamespace, "myrel", 11, helmreleasecommon.StatusDeployed))
	putTestKubeObject(t, s, &storedObject{Namespace: testNamespace, Key: "broken", Labels: map[string]string{"owner": "helm", "name": "myrel", "version": "x"}})

	summaries, err := s.storage.ListRevisionSummaries(context.Background(), "myrel", ListRevisionSummariesOptions{Limit: 2})
	require.NoError(t, err)
	require.Len(t, summaries, 2)
	assert.Equal(t, 10, summaries[0].Revision.Version)
	require.NoError(t, summaries[0].DecodeErr)
	assert.Equal(t, 11, summaries[1].Revision.Version)
	require.ErrorIs(t, summaries[1].DecodeErr, ErrReleaseUndecodable)
	assert.Equal(t, 0, countActions(s.client.Actions(), "get"))
	require.Equal(t, 1, countActions(s.client.Actions(), "list"))

	for _, action := range s.client.Actions() {
		if listAction, ok := action.(k8stesting.ListActionImpl); ok {
			assert.Equal(t, "name=myrel,owner=helm,version in (10,11)", listAction.GetListOptions().LabelSelector)
		}
	}
}

func TestReleaseStorage_ListRevisionSummariesWithLimitSkipsRemovedRevision(t *testing.T) {
	s := newTestKubeStorage(t, kubeStorageKindSecret, testNamespace, 0)
	for _, version := range []int{1, 2, 3} {
		putTestKubeRelease(t, s, newTestReleaseWithStatus("myrel", version, helmreleasecommon.StatusSuperseded))
	}

	require.NoError(t, s.backend.delete(context.Background(), testNamespace, storageKey("myrel", 2)))

	summaries, err := s.storage.ListRevisionSummaries(context.Background(), "myrel", ListRevisionSummariesOptions{Limit: 2})
	require.NoError(t, err)

	assert.Equal(t, []int{3}, summaryVersions(t, summaries))
}

func TestReleaseStorage_NamedReadsRequireName(t *testing.T) {
	ctx := context.Background()
	s := newTestKubeStorage(t, kubeStorageKindSecret, testNamespace, 0)
	putTestKubeRelease(t, s, newTestReleaseWithStatus("other", 7, helmreleasecommon.StatusDeployed))

	_, err := getTestRelease(ctx, s.storage, "", 0)
	require.Error(t, err)

	_, err = getTestRelease(ctx, s.storage, "", 7)
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrReleaseNotFound)

	_, err = s.storage.Revisions(ctx, "")
	require.Error(t, err)

	_, err = s.storage.ListRevisionSummaries(ctx, "", ListRevisionSummariesOptions{})
	require.Error(t, err)
}

func TestReleaseStorage_NamespacedOperationsRequireNamespace(t *testing.T) {
	ctx := context.Background()
	s := newTestKubeStorage(t, kubeStorageKindSecret, "", 0)
	acc := newTestReleaseAccessor(t, "myrel", 1, helmreleasecommon.StatusDeployed)

	snapshot := &historyMetadata{name: "myrel", loaded: true}

	require.ErrorContains(t, s.storage.createRevision(ctx, acc, snapshot), "namespace is required")
	require.ErrorContains(t, s.storage.removeRevision(ctx, "myrel", 1, snapshot), "namespace is required")
	require.ErrorContains(t, s.storage.UpdateLabels(ctx, "myrel", 1, map[string]string{"a": "b"}), "namespace is required")

	_, err := getTestRelease(ctx, s.storage, "myrel", 1)
	require.ErrorContains(t, err, "namespace")

	_, err = s.storage.Revisions(ctx, "myrel")
	require.ErrorContains(t, err, "namespace is required")

	_, err = s.storage.ListRevisionSummaries(ctx, "myrel", ListRevisionSummariesOptions{})
	require.ErrorContains(t, err, "namespace is required")
}

func TestReleaseStorage_PruningIgnoresObjectsOutsideTheirStorageKey(t *testing.T) {
	ctx := context.Background()
	backend := newMemoryStorageBackend()
	s := newReleaseStorage(testNamespace, backend, 2)

	for _, obj := range []*storedObject{
		newTestStoredObject(t, newTestRelease(testNamespace, "app", 1, helmreleasecommon.StatusDeployed)),
		newTestStoredObject(t, newTestRelease(testNamespace, "app", 2, helmreleasecommon.StatusFailed)),
		{Namespace: testNamespace, Key: "app-backup", Labels: map[string]string{"owner": "helm", "name": "app", "version": "2", "status": "deployed"}, Body: []byte("copy")},
	} {
		require.NoError(t, backend.create(ctx, obj))
	}

	acc, err := helmrel.NewAccessor(newTestRelease(testNamespace, "app", 3, helmreleasecommon.StatusPendingUpgrade))
	require.NoError(t, err)
	require.NoError(t, createTestRevision(ctx, t, s, acc))

	_, err = backend.get(ctx, testNamespace, storageKey("app", 1))
	require.NoError(t, err, "the last deployed revision must survive pruning")

	revisions, err := s.Revisions(ctx, "app")
	require.NoError(t, err)
	assert.Equal(t, []int{1, 3}, lo.Map(revisions, func(revision Revision, _ int) int { return revision.Version }))

	latest, err := s.LatestRevisions(ctx, LatestRevisionsOptions{})
	require.NoError(t, err)
	assert.Equal(t, []Revision{{Annotations: map[string]string{storageAnnotationReleaseVersion: storageAnnotationReleaseVersionV1}, Name: "app", Namespace: testNamespace, Status: "pending-upgrade", Version: 3}}, latest)
}

func TestReleaseStorage_RevisionsAreSortedAndUnparseableVersionIsAnError(t *testing.T) {
	ctx := context.Background()
	s := newTestKubeStorage(t, kubeStorageKindConfigMap, testNamespace, 0)

	for _, version := range []int{10, 2, 1} {
		putTestKubeRelease(t, s, newTestReleaseWithStatus("myrel", version, helmreleasecommon.StatusSuperseded))
	}

	putTestKubeObject(t, s, &storedObject{Namespace: testNamespace, Key: "stray", Labels: map[string]string{"owner": "helm", "name": "myrel"}})

	revisions, err := s.storage.Revisions(ctx, "myrel")
	require.NoError(t, err)

	var versions []int
	for _, revision := range revisions {
		versions = append(versions, revision.Version)
	}

	assert.Equal(t, []int{1, 2, 10}, versions)
	assert.Empty(t, s.client.Actions(), "revisions are read from metadata only")

	putTestKubeObject(t, s, &storedObject{Namespace: testNamespace, Key: storageKey("myrel", 3), Labels: map[string]string{"owner": "helm", "name": "myrel", "version": "x"}})

	_, err = s.storage.Revisions(ctx, "myrel")
	require.Error(t, err)
	assert.Contains(t, err.Error(), storageKey("myrel", 3))
}

func TestReleaseStorage_UpdateLabelsKeepsSystemLabels(t *testing.T) {
	ctx := context.Background()
	s := newMemoryReleaseStorage(t, newTestReleaseWithStatus("myrel", 1, helmreleasecommon.StatusDeployed))

	require.NoError(t, s.UpdateLabels(ctx, "myrel", 1, map[string]string{"custom": "value", "status": "failed"}))

	rel, err := getTestRelease(ctx, s, "myrel", 1)
	require.NoError(t, err)
	assert.Equal(t, "value", rel.Labels()["custom"])
	assert.Equal(t, "deployed", rel.Labels()["status"])

	require.ErrorIs(t, s.UpdateLabels(ctx, "myrel", 2, map[string]string{"custom": "value"}), ErrReleaseNotFound)
}

func TestReleaseStorageMutationsRequireHistorySnapshot(t *testing.T) {
	ctx := t.Context()

	const name = "app"

	revision := Revision{Name: name, Namespace: testNamespace, Version: 1}
	acc := newTestReleaseAccessor(t, name, 1, helmreleasecommon.StatusPendingInstall)

	for _, tc := range []struct {
		name string
		run  func(*ReleaseStorage, *historyMetadata) error
	}{
		{"create", func(s *ReleaseStorage, snapshot *historyMetadata) error {
			return s.createRevision(ctx, acc, snapshot)
		}},
		{"check", func(s *ReleaseStorage, snapshot *historyMetadata) error {
			_, err := s.checkMutation(ctx, name, snapshot, CheckMutationOptions{})
			return err
		}},
		{"delete", func(s *ReleaseStorage, snapshot *historyMetadata) error {
			return s.removeRevision(ctx, name, 1, snapshot)
		}},
		{"update", func(s *ReleaseStorage, snapshot *historyMetadata) error {
			return s.updateRevisionState(ctx, revision, RevisionState{Status: helmreleasecommon.StatusDeployed}, snapshot, updateRevisionStateOptions{})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newTestMultipartStorage(t, kubeStorageKindSecret)
			for _, snapshot := range []*historyMetadata{nil, {name: name}, {name: "other", loaded: true}} {
				require.ErrorContains(t, tc.run(s.storage, snapshot), "loaded release history snapshot is required")
			}

			assert.Empty(t, s.client.Actions())
			assert.Empty(t, s.metadataClient.Actions())
		})
	}
}

func TestMultipartCreateDoesNotReadPreviousState(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			rel := multipartTestRelease(t, 1)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))
			s.client.ClearActions()

			require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, rel.Name, 2, helmreleasecommon.StatusPendingUpgrade)))

			for _, action := range s.client.Actions() {
				if get, ok := action.(k8stesting.GetAction); ok {
					assert.NotEqual(t, multipartStateName(rel.Name, 1), get.GetName())
				}
			}
		})
	}
}

func TestMultipartCreateSharesCleanupInventory(t *testing.T) {
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			ctx := t.Context()
			s := newTestMultipartStorage(t, kind)
			name := multipartTestRelease(t, 2).Name
			require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, name, 1, helmreleasecommon.StatusSuperseded)))
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, 2))))
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, multipartTestRelease(t, 3))))
			require.NoError(t, s.backend.delete(ctx, testNamespace, storageKey(name, 3)))

			s.storage.historyLimit = 2
			s.metadataClient.ClearActions()
			require.NoError(t, createTestRevision(ctx, t, s.storage, newTestReleaseAccessor(t, name, 4, helmreleasecommon.StatusPendingUpgrade)))
			assert.Equal(t, 3, countActions(s.metadataClient.Actions(), "list"), "two history lists and one shared cleanup inventory")

			for _, key := range []string{storageKey(name, 1), multipartStateName(name, 3)} {
				_, err := s.backend.getObjectMetadata(ctx, testNamespace, key)
				require.ErrorIs(t, err, ErrReleaseNotFound)
			}

			_, err := getTestRelease(ctx, s.storage, name, 2)
			require.NoError(t, err)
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

func TestMultipartCreateDoesNotRewriteExistingRevisions(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rls := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
	before, _, err := s.backend.readMultipartState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1})
	require.NoError(t, err)

	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 2, helmreleasecommon.StatusDeployed))))
	after, _, err := s.backend.readMultipartState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1})
	require.NoError(t, err)
	assert.Equal(t, before.Body, after.Body)
	assert.Equal(t, before.ResourceVersion, after.ResourceVersion)
}

func TestMultipartInvalidCreatePreservesHistory(t *testing.T) {
	ctx := context.Background()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	s.storage.historyLimit = 2
	rls := multipartTestRelease(t, 1)
	rls.Info.Status = helmreleasecommon.StatusSuperseded
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, newTestReleaseWithStatus(rls.Name, 2, helmreleasecommon.StatusDeployed))))
	rls.Version = 3
	rls.Labels = map[string]string{multipartRoleLabel: "user-label"}
	require.Error(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
	_, err := getTestRelease(ctx, s.storage, rls.Name, 1)
	require.NoError(t, err, "invalid input must be rejected before pruning")
}

func TestMultipartFormatBoundary(t *testing.T) {
	ctx := context.Background()
	payload := make([]byte, 850000)
	_, err := rand.NewChaCha8([32]byte{55}).Read(payload)
	require.NoError(t, err)

	rls := newTestReleaseWithStatus("boundary", 1, helmreleasecommon.StatusDeployed)

	lower, upper := 0, len(payload)
	for lower+1 < upper {
		middle := (lower + upper) / 2
		rls.Config = map[string]any{"payload": base64.StdEncoding.EncodeToString(payload[:middle])}
		encoded, err := newStoredObject(testNamespace, rls, storageLabelCreatedAt)
		require.NoError(t, err)

		if len(encoded.Body) <= multipartObjectLimit {
			lower = middle
		} else {
			upper = middle
		}
	}

	rls.Config = map[string]any{"payload": base64.StdEncoding.EncodeToString(payload[:lower])}
	exact, err := newStoredObject(testNamespace, rls, storageLabelCreatedAt)
	require.NoError(t, err)
	require.Len(t, exact.Body, multipartObjectLimit)

	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls.Version = 1
			rls.Config = map[string]any{"payload": base64.StdEncoding.EncodeToString(payload[:lower])}
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
			require.NoError(t, err)
			assert.Len(t, head.Body, multipartObjectLimit)

			_, _, err = s.backend.readMultipartState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1})
			require.ErrorIs(t, err, ErrReleaseNotFound)

			rls.Version = 2
			rls.Config = map[string]any{"payload": base64.StdEncoding.EncodeToString(payload[:min(lower+16, len(payload))])}
			encoded, err := newStoredObject(testNamespace, rls, storageLabelCreatedAt)
			require.NoError(t, err)
			require.Greater(t, len(encoded.Body), multipartObjectLimit)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			_, _, err = s.backend.readMultipartState(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 2})
			require.NoError(t, err)
			original, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
			require.NoError(t, err)
			assert.Equal(t, head.Body, original.Body)
		})
	}
}

func TestInvalidLabelsPreserveHistoryBeforeCreate(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)

			s.storage.historyLimit = 1
			for version, status := range []helmreleasecommon.Status{helmreleasecommon.StatusSuperseded, helmreleasecommon.StatusDeployed} {
				rls := newTestReleaseWithStatus("app", version+1, status)
				obj, err := newStoredObject(testNamespace, rls, storageLabelCreatedAt)
				require.NoError(t, err)
				require.NoError(t, s.backend.create(ctx, obj))
			}

			s.client.PrependReactor("create", s.backend.gvr().Resource, func(k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, assert.AnError
			})
			s.client.ClearActions()

			rls := newTestReleaseWithStatus("app", 3, helmreleasecommon.StatusPendingUpgrade)
			rls.Labels = map[string]string{"team": "invalid/value"}
			createErr := createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls))
			require.Error(t, createErr)

			for _, action := range s.client.Actions() {
				assert.NotContains(t, []string{"create", "update", "delete"}, action.GetVerb())
			}

			revisions, err := s.storage.Revisions(ctx, rls.Name)
			require.NoError(t, err)
			require.Len(t, revisions, 2)
			assert.Equal(t, 1, revisions[0].Version)
			assert.Equal(t, 2, revisions[1].Version)
			require.ErrorContains(t, createErr, "labels")
		})
	}
}

func TestV2ReleaseAdapterPreservesNumbers(t *testing.T) {
	config := map[string]any{"nested": []any{json.Number("1.25"), json.Number("9007199254740993"), "3"}}
	converted, err := ReleaserToV1Release(&v2release.Release{Config: config})
	require.NoError(t, err)
	assert.Equal(t, config, converted.Config)
}

func TestKubeStorageRequiresMetadata(t *testing.T) {
	for _, driver := range []string{"", "secret", "secrets", "configmap", "configmaps"} {
		_, err := NewReleaseStorage(context.Background(), testNamespace, driver, &kube.ClientFactory{}, ReleaseStorageOptions{})
		require.ErrorContains(t, err, "metadata client")
	}
}

func TestCreateRejectsNonPositiveRevisionOnEveryDriver(t *testing.T) {
	ctx := t.Context()
	storage := newReleaseStorage(testNamespace, newMemoryStorageBackend(), 0)
	history, err := BuildHistory(ctx, "app", storage)
	require.NoError(t, err)

	require.ErrorContains(t, history.CreateRelease(ctx, newTestReleaseAccessor(t, "app", 0, helmreleasecommon.StatusPendingInstall)), "positive revision is required")

	revisions, err := storage.Revisions(ctx, "app")
	require.NoError(t, err)
	assert.Empty(t, revisions)
}
