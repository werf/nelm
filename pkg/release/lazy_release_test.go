package release

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	v3chart "github.com/werf/nelm/v2/pkg/helm/intern/chart/v3"
	v2release "github.com/werf/nelm/v2/pkg/helm/intern/release/v2"
	v2chart "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

func TestLazyRelease_InMemoryLoadAndResourceSpecsDoNotConvertTheRelease(t *testing.T) {
	acc, err := helmrel.NewAccessor(newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed))
	require.NoError(t, err)

	rel := NewLazyRelease(acc)
	require.NoError(t, rel.Load(t.Context(), LoadRevisionOptions{Archive: true, Resources: true}))

	_, err = LazyReleaseToResourceSpecs(t.Context(), rel, testNamespace)
	require.NoError(t, err)

	assert.Nil(t, rel.body.data, "a release held in memory is used as is")
}

func TestLazyRelease_LatestSelectorReadsGroupsOfOneRevision(t *testing.T) {
	loader := &fakeRevisionLoader{data: map[int]*RevisionData{1: testFakeRevisionData("app", 1)}}
	rel := NewLazyReleaseFromRevision(Revision{Name: "app", Namespace: testNamespace}, loader)

	_, err := rel.Data(t.Context(), LoadRevisionOptions{Resources: true})
	require.NoError(t, err)
	assert.Equal(t, 1, rel.Version())

	loader.data[2] = testFakeRevisionData("app", 2)

	full, err := rel.Release(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 1, full.Version())
	assert.Equal(t, "chart-1", full.Chart().(*v2chart.Chart).Metadata.Name)
	assert.Equal(t, helmreleasecommon.StatusDeployed.String(), full.Status(), "the stored status is kept when none was given")
}

func TestLazyRelease_NilRoundTrip(t *testing.T) {
	type holder struct {
		Release *LazyRelease `json:"release"`
	}

	data, err := json.Marshal(holder{})
	require.NoError(t, err)
	assert.JSONEq(t, `{"release":null}`, string(data))

	var restored holder
	require.NoError(t, json.Unmarshal(data, &restored))
	assert.Nil(t, restored.Release)
}

func TestLazyRelease_RejectsLoadedRevisionOfAnotherIdentity(t *testing.T) {
	loader := &fakeRevisionLoader{data: map[int]*RevisionData{1: testFakeRevisionData("other", 1)}}
	rel := NewLazyReleaseFromRevision(Revision{Name: "app", Namespace: testNamespace, Version: 1}, loader)

	_, err := rel.Data(t.Context(), LoadRevisionOptions{Resources: true})
	require.ErrorIs(t, err, ErrReleaseUndecodable)
}

func TestLazyRelease_RejectsReleaseWithoutStatus(t *testing.T) {
	for _, tc := range []struct {
		name string
		data string
	}{
		{name: "v1 without info", data: `{"version":"v1","release":{"name":"app","namespace":"default","version":1}}`},
		{name: "v2 without info", data: `{"version":"v2","release":{"name":"app","namespace":"default","version":1}}`},
		{name: "v1 without status", data: `{"version":"v1","release":{"name":"app","namespace":"default","version":1,"info":{}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var rel LazyRelease
			require.NotPanics(t, func() {
				require.ErrorContains(t, json.Unmarshal([]byte(tc.data), &rel), "info with a status is required")
			})
		})
	}
}

func TestLazyRelease_ReturnedDataCannotMarkGroupsLoaded(t *testing.T) {
	loader := &fakeRevisionLoader{data: map[int]*RevisionData{1: testFakeRevisionData("app", 1)}}
	rel := NewLazyReleaseFromRevision(Revision{Name: "app", Namespace: testNamespace, Version: 1, Status: helmreleasecommon.StatusDeployed.String()}, loader)

	data, err := rel.Data(t.Context(), LoadRevisionOptions{Resources: true})
	require.NoError(t, err)

	data.Loaded.Archive = true

	_, err = json.Marshal(rel)
	require.ErrorContains(t, err, "not loaded as a whole")
}

func TestLazyRelease_RevisionAnnotationsAreNotShared(t *testing.T) {
	data := testFakeRevisionData("app", 1)
	data.Revision.Annotations = map[string]string{storageAnnotationReleaseVersion: storageAnnotationReleaseVersionV1}
	loader := &fakeRevisionLoader{data: map[int]*RevisionData{1: data}}
	rel := NewLazyReleaseFromRevision(Revision{Name: "app", Namespace: testNamespace, Version: 1}, loader)

	_, err := rel.Data(t.Context(), LoadRevisionOptions{})
	require.NoError(t, err)

	rel.Revision().Annotations["user"] = "changed"

	assert.NotContains(t, rel.Revision().Annotations, "user")
}

func TestLazyRelease_RoundTripV1PreservesNativeType(t *testing.T) {
	original := &helmrelease.Release{
		Name: "myrelease",
		Info: &helmrelease.Info{
			Status: helmreleasecommon.StatusDeployed,
		},
		Chart: &v2chart.Chart{
			Metadata: &v2chart.Metadata{
				Name:       "mychart",
				Version:    "1.2.3",
				APIVersion: v2chart.APIVersionV2,
			},
		},
		Version:   3,
		Namespace: "myns",
	}

	acc, err := helmrel.NewAccessor(original)
	require.NoError(t, err)

	data, err := json.Marshal(NewLazyRelease(acc))
	require.NoError(t, err)
	assert.Contains(t, string(data), `"version":"v1"`)

	var restored LazyRelease
	require.NoError(t, json.Unmarshal(data, &restored))

	restoredAcc, err := restored.Release(t.Context())
	require.NoError(t, err)

	rel, ok := restoredAcc.Releaser().(*helmrelease.Release)
	require.True(t, ok, "v1 release must round-trip as *helmrelease.Release, got %T", restoredAcc.Releaser())
	assert.Equal(t, "myrelease", rel.Name)
	assert.Equal(t, 3, rel.Version)
	require.NotNil(t, rel.Chart)
	require.NotNil(t, rel.Chart.Metadata)
	assert.Equal(t, "mychart", rel.Chart.Metadata.Name)
}

func TestLazyRelease_RoundTripV2PreservesNativeType(t *testing.T) {
	original := &v2release.Release{
		Name: "myrelease",
		Info: &v2release.Info{
			Status:      helmreleasecommon.StatusDeployed,
			Description: "release deployed",
		},
		Chart: &v3chart.Chart{
			Metadata: &v3chart.Metadata{
				Name:       "mychart",
				Version:    "1.2.3",
				APIVersion: v3chart.APIVersionV3,
			},
		},
		Version:   7,
		Namespace: "myns",
	}

	acc, err := helmrel.NewAccessor(original)
	require.NoError(t, err)

	data, err := json.Marshal(NewLazyRelease(acc))
	require.NoError(t, err)
	assert.Contains(t, string(data), `"version":"v2"`)

	var restored LazyRelease
	require.NoError(t, json.Unmarshal(data, &restored))

	restoredAcc, err := restored.Release(t.Context())
	require.NoError(t, err)

	rel, ok := restoredAcc.Releaser().(*v2release.Release)
	require.True(t, ok, "v2 release must round-trip as *v2release.Release, got %T", restoredAcc.Releaser())
	assert.Equal(t, "myrelease", rel.Name)
	assert.Equal(t, 7, rel.Version)
	assert.Equal(t, "myns", rel.Namespace)
	assert.Equal(t, helmreleasecommon.StatusDeployed, rel.Info.Status)

	require.NotNil(t, rel.Chart)
	require.NotNil(t, rel.Chart.Metadata)
	assert.Equal(t, "mychart", rel.Chart.Metadata.Name)
	assert.Equal(t, "1.2.3", rel.Chart.Metadata.Version)
	assert.Equal(t, v3chart.APIVersionV3, rel.Chart.Metadata.APIVersion)
}

func TestLazyRelease_StoredMultipartReadsEachGroupOnce(t *testing.T) {
	ctx := t.Context()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rel := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

	history, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)

	revision, found := lo.Last(historyRevisions(t, history))
	require.True(t, found)

	stored := NewLazyReleaseFromRevision(revision, history)
	superseded := stored.WithStatus(helmreleasecommon.StatusSuperseded)

	s.client.ClearActions()

	data, err := stored.Data(ctx, LoadRevisionOptions{Resources: true})
	require.NoError(t, err)
	assert.Equal(t, rel.Manifest, data.Resources.Manifest)
	assert.NotEmpty(t, groupPartReads(s, "resources"))
	assert.Empty(t, groupPartReads(s, "archive"))

	_, err = json.Marshal(superseded)
	require.ErrorContains(t, err, "not loaded as a whole")

	s.client.ClearActions()

	full, err := superseded.Release(ctx)
	require.NoError(t, err)
	assert.Equal(t, helmreleasecommon.StatusSuperseded.String(), full.Status())
	assert.Equal(t, rel.Chart.Metadata.Name, full.Chart().(*v2chart.Chart).Metadata.Name)
	assert.Empty(t, groupPartReads(s, "resources"), "the resources group is not read again")
	assert.NotEmpty(t, groupPartReads(s, "archive"))

	s.client.ClearActions()

	payload, err := json.Marshal(superseded)
	require.NoError(t, err)
	assert.Contains(t, string(payload), `"status":"superseded"`)

	_, err = stored.Release(ctx)
	require.NoError(t, err)
	assert.Empty(t, testGetNames(s.client.Actions()), "a whole release is not read again")
	assert.Equal(t, helmreleasecommon.StatusDeployed.String(), stored.Revision().Status)
}

func TestLazyRelease_UnknownVersionFails(t *testing.T) {
	var restored LazyRelease

	err := json.Unmarshal([]byte(`{"version":"v9","release":{}}`), &restored)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown release version")
}

func TestLazyRelease_WithStatusKeepsSharedBodyStatus(t *testing.T) {
	acc, err := helmrel.NewAccessor(newTestReleaseWithStatus("app", 2, helmreleasecommon.StatusDeployed))
	require.NoError(t, err)

	deployed := NewLazyRelease(acc)
	superseded := deployed.WithStatus(helmreleasecommon.StatusSuperseded)

	got, err := superseded.Release(t.Context())
	require.NoError(t, err)
	assert.Equal(t, helmreleasecommon.StatusSuperseded.String(), got.Status())
	assert.Equal(t, helmreleasecommon.StatusSuperseded.String(), superseded.Revision().Status)

	data, err := json.Marshal(superseded)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"status":"superseded"`)

	assert.Equal(t, helmreleasecommon.StatusDeployed, deployed.Status())
	assert.Equal(t, helmreleasecommon.StatusDeployed.String(), acc.Status(), "the wrapped release is not changed")

	got, err = deployed.Release(t.Context())
	require.NoError(t, err)
	assert.Equal(t, helmreleasecommon.StatusDeployed.String(), got.Status())
}

func groupPartReads(s *testKubeStorage, group string) []string {
	return lo.Filter(testGetNames(s.client.Actions()), func(name string, _ int) bool {
		return strings.Contains(name, "."+group+".part-")
	})
}

func testFakeRevisionData(name string, version int) *RevisionData {
	return &RevisionData{
		Revision:  Revision{Name: name, Namespace: testNamespace, Version: version, Status: helmreleasecommon.StatusDeployed.String()},
		Archive:   &v2chart.Chart{Metadata: &v2chart.Metadata{Name: fmt.Sprintf("chart-%d", version), Version: "1.0.0"}},
		Resources: &RevisionResources{Manifest: fmt.Sprintf("# revision %d", version)},
	}
}
