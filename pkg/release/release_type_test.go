package release

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/werf/nelm/v2/pkg/common"
	v3chart "github.com/werf/nelm/v2/pkg/helm/intern/chart/v3"
	v2release "github.com/werf/nelm/v2/pkg/helm/intern/release/v2"
	chart "github.com/werf/nelm/v2/pkg/helm/pkg/chart"
	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	v2chart "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func TestRelease_InMemoryChartPatches(t *testing.T) {
	rls := newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
	rls.Chart = &v2chart.Chart{Metadata: &v2chart.Metadata{Name: "chart", Version: "1.0.0", APIVersion: v2chart.APIVersionV2}}
	rls.Chart.Files = []*chartcommon.File{{Name: "patches.yaml", Data: []byte("diffPatches:\n- patch: '.data.value += \"R\"'\nrenderPatches:\n- patch: '.metadata.name = \"renamed\"'\n")}}

	patches, err := NewReleaseFromAccessor(lo.Must(helmrel.NewAccessor(rls))).ChartPatches(t.Context())
	require.NoError(t, err)
	require.Len(t, patches.Diff, 1)
	assert.Equal(t, `.data.value += "R"`, patches.Diff[0].Patch)
	require.Len(t, patches.Render, 1)
	assert.Equal(t, `.metadata.name = "renamed"`, patches.Render[0].Patch)
}

func TestRelease_InMemoryChartPatchesOfChartWithoutMetadata(t *testing.T) {
	rls := newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
	rls.Chart = &v2chart.Chart{}

	rel := NewReleaseFromAccessor(lo.Must(helmrel.NewAccessor(rls)))

	patches, err := rel.ChartPatches(t.Context())
	require.NoError(t, err)
	assert.Equal(t, spec.Patches{}, patches)

	rls.Chart = nil
	rel = NewReleaseFromAccessor(lo.Must(helmrel.NewAccessor(rls)))

	patches, err = rel.ChartPatches(t.Context())
	require.NoError(t, err, "a release without a chart has no patches")
	assert.Equal(t, spec.Patches{}, patches)
}

func TestRelease_InMemoryLoadAndResourceSpecsDoNotConvertTheRelease(t *testing.T) {
	acc, err := helmrel.NewAccessor(newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed))
	require.NoError(t, err)

	rel := NewReleaseFromAccessor(acc)
	require.NoError(t, rel.LoadFull(t.Context()))

	_, err = rel.ResourceSpecs(t.Context())
	require.NoError(t, err)

	assert.Nil(t, rel.body.data, "a release held in memory is used as is")
}

func TestRelease_InMemoryMetadataIsFilledFromAccessor(t *testing.T) {
	rls := newTestReleaseWithStatus("app", 1, helmreleasecommon.StatusDeployed)
	rls.Info.Annotations = map[string]string{"owner": "team"}
	rls.Labels = map[string]string{"team": "one"}

	acc, err := helmrel.NewAccessor(rls)
	require.NoError(t, err)

	rel := NewReleaseFromAccessor(acc)

	annotations, err := rel.Annotations(t.Context())
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"owner": "team"}, annotations)
	assert.Equal(t, rls.Labels, rel.body.metadata.Labels)

	labels, err := rel.Labels(t.Context())
	require.NoError(t, err)
	assert.Equal(t, acc.Labels(), labels)
}

func TestRelease_LoadHeadReadsNoGroups(t *testing.T) {
	loader := &fakeRevisionLoader{data: map[int]*RevisionData{1: testFakeRevisionData("app", 1)}}
	rel := NewReleaseFromRevision(t.Context(), Metadata{Name: "app", Namespace: testNamespace, Version: 1}, loader)

	require.NoError(t, rel.LoadHead(t.Context()))
	assert.Equal(t, []LoadRevisionOptions{{}}, loader.loads)

	_, err := rel.Notes(t.Context())
	require.NoError(t, err)
	assert.Equal(t, []LoadRevisionOptions{{}, {Resources: true}}, loader.loads)

	loader.data[2] = testFakeRevisionData("app", 2)

	require.NoError(t, rel.LoadFull(t.Context()))
	assert.Equal(t, []LoadRevisionOptions{{}, {Resources: true}, {Archive: true}}, loader.loads, "the remaining groups are read of the selected revision")
	assert.Equal(t, 1, rel.Version())
}

func TestRelease_MarshalDoesNotReadGroups(t *testing.T) {
	loader := &fakeRevisionLoader{data: map[int]*RevisionData{1: testFakeRevisionData("app", 1)}}
	rel := NewReleaseFromRevision(t.Context(), Metadata{Name: "app", Namespace: testNamespace, Version: 1, Status: helmreleasecommon.StatusDeployed.String()}, loader)

	_, err := rel.ResourceSpecs(t.Context())
	require.NoError(t, err)

	_, err = json.Marshal(rel)
	require.ErrorContains(t, err, "not loaded as a whole")

	assert.Len(t, loader.loads, 1, "marshaling does not read the storage")
}

func TestRelease_NilRoundTrip(t *testing.T) {
	type holder struct {
		Release *Release `json:"release"`
	}

	data, err := json.Marshal(holder{})
	require.NoError(t, err)
	assert.JSONEq(t, `{"release":null}`, string(data))

	var restored holder
	require.NoError(t, json.Unmarshal(data, &restored))
	assert.Nil(t, restored.Release)
}

func TestRelease_ReadsGroupsOfOneRevision(t *testing.T) {
	loader := &fakeRevisionLoader{data: map[int]*RevisionData{1: testFakeRevisionData("app", 1), 2: testFakeRevisionData("app", 2)}}
	rel := NewReleaseFromRevision(t.Context(), Metadata{Name: "app", Namespace: testNamespace, Version: 1}, loader)

	_, err := rel.Notes(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 1, rel.Version())

	full, err := testFullRelease(t.Context(), rel)
	require.NoError(t, err)
	assert.Equal(t, 1, full.Version())
	assert.Equal(t, "chart-1", full.Chart().(*v2chart.Chart).Metadata.Name)
	assert.Equal(t, helmreleasecommon.StatusDeployed.String(), full.Status(), "the stored status is kept when none was given")
}

func TestRelease_RejectsLoadedRevisionOfAnotherIdentity(t *testing.T) {
	for name, tc := range map[string]struct{ stored, requested Metadata }{
		"other name": {
			stored:    Metadata{Name: "other", Namespace: testNamespace, Version: 1},
			requested: Metadata{Name: "app", Namespace: testNamespace, Version: 1},
		},
		"other version": {
			stored:    Metadata{Name: "app", Namespace: testNamespace, Version: 2},
			requested: Metadata{Name: "app", Namespace: testNamespace, Version: 1},
		},
	} {
		t.Run(name, func(t *testing.T) {
			data := testFakeRevisionData(tc.stored.Name, tc.stored.Version)
			loader := &fakeRevisionLoader{data: map[int]*RevisionData{tc.requested.Version: data}}
			rel := NewReleaseFromRevision(t.Context(), tc.requested, loader)

			_, err := rel.ResourceSpecs(t.Context())
			require.ErrorIs(t, err, ErrReleaseUndecodable)
		})
	}
}

func TestRelease_RejectsReleaseWithoutStatus(t *testing.T) {
	for _, tc := range []struct {
		name string
		data string
	}{
		{name: "v1 without info", data: `{"version":"v1","release":{"name":"app","namespace":"default","version":1}}`},
		{name: "v2 without info", data: `{"version":"v2","release":{"name":"app","namespace":"default","version":1}}`},
		{name: "v1 without status", data: `{"version":"v1","release":{"name":"app","namespace":"default","version":1,"info":{}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var rel Release
			require.NotPanics(t, func() {
				require.ErrorContains(t, json.Unmarshal([]byte(tc.data), &rel), "info with a status is required")
			})
		})
	}
}

func TestRelease_ResourceSpecsKeepClassificationAndAreIsolated(t *testing.T) {
	ctx := t.Context()
	resources := []*spec.ResourceSpec{
		spec.NewResourceSpec(configMapUnstruct("regular"), testNamespace, spec.ResourceSpecOptions{StoreAs: common.StoreAsRegular}),
		lo.Must(spec.NewResourceSpecFromManifest(ctx, "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: hook\n  annotations:\n    helm.sh/hook: pre-install\n", testNamespace, spec.ResourceSpecOptions{StoreAs: common.StoreAsHook})),
		spec.NewResourceSpec(configMapUnstruct("unstored"), testNamespace, spec.ResourceSpecOptions{StoreAs: common.StoreAsNone}),
	}

	rel, err := NewRelease("app", testNamespace, 1, common.DeployTypeUpgrade, resources, lo.Must(chart.NewAccessor(&v2chart.Chart{Metadata: &v2chart.Metadata{Name: "chart", Version: "1.0.0", APIVersion: v2chart.APIVersionV2}})), nil, ReleaseOptions{})
	require.NoError(t, err)

	specs, err := rel.ResourceSpecs(ctx)
	require.NoError(t, err)
	require.Len(t, specs, 3)
	assert.ElementsMatch(t, []common.StoreAs{common.StoreAsNone, common.StoreAsRegular, common.StoreAsHook}, lo.Map(specs, func(res *spec.ResourceSpec, _ int) common.StoreAs { return res.StoreAs }))

	specs[0].StoreAs = common.StoreAsHook
	specs[0].Unstruct.Object["metadata"].(map[string]any)["name"] = "changed"

	again, err := rel.ResourceSpecs(ctx)
	require.NoError(t, err)
	assert.ElementsMatch(t, []common.StoreAs{common.StoreAsNone, common.StoreAsRegular, common.StoreAsHook}, lo.Map(again, func(res *spec.ResourceSpec, _ int) common.StoreAs { return res.StoreAs }))
	assert.NotContains(t, lo.Map(again, func(res *spec.ResourceSpec, _ int) any { return res.Unstruct.GetName() }), "changed")
}

func TestRelease_RevisionMapsAreNotShared(t *testing.T) {
	ctx := t.Context()
	rls := newTestReleaseWithStatus("app", 2, helmreleasecommon.StatusDeployed)
	rls.Info.Annotations = map[string]string{storageAnnotationReleaseVersion: storageAnnotationReleaseVersionV1, "owner": "team"}
	rls.Labels = map[string]string{"owner": "team"}

	acc, err := helmrel.NewAccessor(rls)
	require.NoError(t, err)

	deployed := NewReleaseFromAccessor(acc)
	superseded := deployed.WithStatus(ctx, helmreleasecommon.StatusSuperseded)

	assert.Equal(t, helmreleasecommon.StatusDeployed.String(), ReleaseToMetadata(deployed).Status)
	assert.Equal(t, helmreleasecommon.StatusSuperseded.String(), ReleaseToMetadata(superseded).Status, "the revision carries the status of the view")

	revision := ReleaseToMetadata(superseded)
	assert.Equal(t, "team", revision.Annotations["owner"])
	revision.Annotations["owner"] = "changed"
	revision.Labels["owner"] = "changed"

	assert.Equal(t, "team", ReleaseToMetadata(superseded).Annotations["owner"], "the annotations of the view are not changed")
	assert.Equal(t, "team", ReleaseToMetadata(deployed).Labels["owner"], "the labels of the release are not changed")
	assert.Equal(t, "team", acc.Annotations()["owner"], "the release itself is not changed")
}

func TestRelease_RevisionOfStoredRevision(t *testing.T) {
	ctx := t.Context()
	listing := Metadata{Name: "app", Namespace: testNamespace, Version: 1, Status: helmreleasecommon.StatusDeployed.String(), Labels: map[string]string{"owner": "listing"}}

	t.Run("unread revision keeps the listing metadata and the status of the view", func(t *testing.T) {
		loader := &fakeRevisionLoader{data: map[int]*RevisionData{1: testFakeRevisionData("app", 1)}}
		rel := NewReleaseFromRevision(ctx, listing, loader)
		superseded := rel.WithStatus(ctx, helmreleasecommon.StatusSuperseded)

		revision := ReleaseToMetadata(superseded)
		assert.Equal(t, helmreleasecommon.StatusSuperseded.String(), revision.Status)
		assert.Equal(t, "listing", revision.Labels["owner"])
		assert.Nil(t, revision.Annotations, "annotations of a revision that must be read from its body are not reported")
		assert.Empty(t, loader.loads, "the revision metadata is read without the storage")

		labels, err := superseded.Labels(ctx)
		require.NoError(t, err)
		assert.Equal(t, map[string]string{"owner": "listing"}, labels)
		assert.Empty(t, loader.loads)
	})

	t.Run("revision without a version is rejected", func(t *testing.T) {
		assert.Panics(t, func() {
			NewReleaseFromRevision(ctx, Metadata{Name: "app", Namespace: testNamespace}, &fakeRevisionLoader{})
		})
	})

	for _, tc := range []struct {
		name        string
		annotations map[string]string
		want        map[string]string
	}{
		{name: "release of Nelm", annotations: map[string]string{storageAnnotationReleaseVersion: storageAnnotationReleaseVersionV1, "owner": "team"}, want: map[string]string{storageAnnotationReleaseVersion: storageAnnotationReleaseVersionV1, "owner": "team"}},
		{name: "release of Helm", annotations: map[string]string{"owner": "team"}, want: nil},
	} {
		t.Run("read revision with "+tc.name+" annotations", func(t *testing.T) {
			data := testFakeRevisionData("app", 1)
			data.Metadata.Annotations = tc.annotations
			data.Labels = map[string]string{"owner": "head"}
			loader := &fakeRevisionLoader{data: map[int]*RevisionData{1: data}}
			rel := NewReleaseFromRevision(ctx, listing, loader)
			require.NoError(t, rel.LoadHead(ctx))

			revision := ReleaseToMetadata(rel)
			assert.Equal(t, tc.want, revision.Annotations)
			assert.Equal(t, "listing", revision.Labels["owner"], "labels stay those of the listing")

			labels, err := rel.Labels(ctx)
			require.NoError(t, err)
			assert.Equal(t, map[string]string{"owner": "listing"}, labels, "the labels are those of the listing after the head is read too")

			if tc.want != nil {
				revision.Annotations["owner"] = "changed"
				assert.Equal(t, "team", ReleaseToMetadata(rel).Annotations["owner"], "the annotations of the read revision are not changed")
				assert.Equal(t, "team", data.Metadata.Annotations["owner"])
			}

			revision.Labels["owner"] = "changed"
			assert.Equal(t, "listing", ReleaseToMetadata(rel).Labels["owner"], "the labels of the read revision are not changed")
		})
	}
}

func TestRelease_RoundTripV1PreservesNativeType(t *testing.T) {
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

	data, err := json.Marshal(NewReleaseFromAccessor(acc))
	require.NoError(t, err)
	assert.Contains(t, string(data), `"version":"v1"`)

	var restored Release
	require.NoError(t, json.Unmarshal(data, &restored))

	restoredAcc, err := testFullRelease(t.Context(), &restored)
	require.NoError(t, err)

	rel, ok := restoredAcc.Releaser().(*helmrelease.Release)
	require.True(t, ok, "v1 release must round-trip as *helmrelease.Release, got %T", restoredAcc.Releaser())
	assert.Equal(t, "myrelease", rel.Name)
	assert.Equal(t, 3, rel.Version)
	require.NotNil(t, rel.Chart)
	require.NotNil(t, rel.Chart.Metadata)
	assert.Equal(t, "mychart", rel.Chart.Metadata.Name)
}

func TestRelease_RoundTripV2PreservesNativeType(t *testing.T) {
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

	data, err := json.Marshal(NewReleaseFromAccessor(acc))
	require.NoError(t, err)
	assert.Contains(t, string(data), `"version":"v2"`)

	var restored Release
	require.NoError(t, json.Unmarshal(data, &restored))

	restoredAcc, err := testFullRelease(t.Context(), &restored)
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

func TestRelease_StoredAnnotationsReadHeadOnlyWithoutMetadata(t *testing.T) {
	ctx := t.Context()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rel := multipartTestRelease(t, 1)
	rel.Info.Annotations = map[string]string{"owner": "team"}
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

	history, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)

	revision, found := lo.Last(historyRevisions(t, history))
	require.True(t, found)

	s.client.ClearActions()
	s.metadataClient.ClearActions()

	stored := NewReleaseFromRevision(ctx, revision, history)
	annotations, err := stored.Annotations(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"owner": "team", storageAnnotationReleaseVersion: storageAnnotationReleaseVersionV1}, annotations)
	assert.Zero(t, countActions(s.client.Actions(), "get"), "annotations of a Nelm release come from the history metadata")

	legacy := NewReleaseFromRevision(t.Context(), Metadata{Name: rel.Name, Namespace: testNamespace, Version: 1, Status: helmreleasecommon.StatusDeployed.String()}, history)
	legacy.body.metadata.Annotations = nil
	annotations, err = legacy.Annotations(ctx)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"owner": "team", storageAnnotationReleaseVersion: storageAnnotationReleaseVersionV1}, annotations)
	assert.Equal(t, 1, countActions(s.client.Actions(), "get"), "a release that keeps annotations only in its body is read")
}

func TestRelease_StoredChartPatchesNeedNoArchive(t *testing.T) {
	ctx := t.Context()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rel := multipartTestRelease(t, 1)
	rel.Chart.Files = []*chartcommon.File{{Name: "patches.yaml", Data: []byte("diffPatches:\n- patch: '.data.value += \"R\"'\nrenderPatches:\n- patch: '.metadata.name = \"renamed\"'\n")}}
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

	history, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)

	revision, found := lo.Last(historyRevisions(t, history))
	require.True(t, found)

	stored := NewReleaseFromRevision(ctx, revision, history)

	s.client.ClearActions()

	patches, err := stored.ChartPatches(ctx)
	require.NoError(t, err)
	require.Len(t, patches.Diff, 1)
	assert.Equal(t, `.data.value += "R"`, patches.Diff[0].Patch)
	require.Len(t, patches.Render, 1)
	assert.Equal(t, `.metadata.name = "renamed"`, patches.Render[0].Patch)
	assert.Empty(t, groupPartReads(s, "archive"))
}

func TestRelease_StoredLabelsNeedNoHeadRead(t *testing.T) {
	ctx := t.Context()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rel := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

	history, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)

	revision, found := lo.Last(historyRevisions(t, history))
	require.True(t, found)

	s.client.ClearActions()
	s.metadataClient.ClearActions()

	stored := NewReleaseFromRevision(ctx, revision, history)
	labels, err := stored.Labels(ctx)
	require.NoError(t, err)
	assert.Equal(t, "helm", labels["owner"], "the storage labels are kept")
	assert.NotContains(t, labels, multipartRoleLabel, "the multipart markers are not release labels")
	assert.Zero(t, countActions(s.client.Actions(), "get"), "labels come from the history metadata, not from the head")
	assert.Zero(t, countActions(s.metadataClient.Actions(), "list"))

	require.NoError(t, stored.LoadFull(ctx))
	loaded, err := stored.Labels(ctx)
	require.NoError(t, err)
	assert.Equal(t, labels, loaded)
}

func TestRelease_StoredMetadataIsNotShared(t *testing.T) {
	data := testFakeRevisionData("app", 1)
	data.Metadata.Annotations = map[string]string{storageAnnotationReleaseVersion: storageAnnotationReleaseVersionV1, "user": "annotation"}
	data.Config = map[string]any{"nested": map[string]any{"user": "config"}}
	loader := &fakeRevisionLoader{data: map[int]*RevisionData{1: data}}
	rel := NewReleaseFromRevision(t.Context(), Metadata{Name: "app", Namespace: testNamespace, Version: 1, Labels: map[string]string{"user": "label"}}, loader)

	annotations, err := rel.Annotations(t.Context())
	require.NoError(t, err)

	annotations["user"] = "changed"

	assert.NotContains(t, data.Metadata.Annotations, "changed")

	labels, err := rel.Labels(t.Context())
	require.NoError(t, err)

	labels["user"] = "changed"

	assert.Equal(t, "label", ReleaseToMetadata(rel).Labels["user"])

	config, err := rel.Config(t.Context())
	require.NoError(t, err)

	nested, err := rel.Config(t.Context())
	require.NoError(t, err)
	assert.Equal(t, reflect.ValueOf(config["nested"]).Pointer(), reflect.ValueOf(nested["nested"]).Pointer(), "the configuration of the revision is returned as is and must not be modified")
}

func TestRelease_StoredMultipartReadsEachGroupOnce(t *testing.T) {
	ctx := t.Context()
	s := newTestMultipartStorage(t, kubeStorageKindSecret)
	rel := multipartTestRelease(t, 1)
	require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rel)))

	history, err := BuildHistory(ctx, rel.Name, s.storage, BuildHistoryOptions{SkipHandleFailedHelmOperations: true})
	require.NoError(t, err)

	revision, found := lo.Last(historyRevisions(t, history))
	require.True(t, found)

	stored := NewReleaseFromRevision(ctx, revision, history)
	superseded := stored.WithStatus(ctx, helmreleasecommon.StatusSuperseded)

	s.client.ClearActions()

	notes, err := stored.Notes(ctx)
	require.NoError(t, err)
	assert.Equal(t, rel.Info.Notes, notes)
	assertEachPartReadOnce(t, s, "resources")
	assert.Empty(t, groupPartReads(s, "archive"))

	config, err := stored.Config(ctx)
	require.NoError(t, err)
	assert.Equal(t, rel.Config["large"], config["large"])

	specs, err := stored.ResourceSpecs(ctx)
	require.NoError(t, err)
	assert.Len(t, specs, 1)
	assertEachPartReadOnce(t, s, "resources")
	assert.Empty(t, groupPartReads(s, "archive"))

	_, err = json.Marshal(superseded)
	require.ErrorContains(t, err, "not loaded as a whole")

	require.NoError(t, superseded.LoadFull(ctx))
	assertEachPartReadOnce(t, s, "archive")
	assertEachPartReadOnce(t, s, "resources")

	s.client.ClearActions()

	payload, err := json.Marshal(superseded)
	require.NoError(t, err)
	assert.Contains(t, string(payload), `"status":"superseded"`)
	assert.Contains(t, string(payload), `"name":"chart"`)

	payload, err = json.Marshal(stored)
	require.NoError(t, err)
	assert.Contains(t, string(payload), `"status":"deployed"`)

	require.NoError(t, stored.LoadFull(ctx))
	assert.Empty(t, testGetNames(s.client.Actions()), "a whole revision is not read again")

	chrt, err := stored.Chart(ctx)
	require.NoError(t, err)
	assert.Equal(t, rel.Chart.Metadata.Name, chrt.Name())
	assert.Empty(t, testGetNames(s.client.Actions()))
}

func TestRelease_UnknownVersionFails(t *testing.T) {
	var restored Release

	err := json.Unmarshal([]byte(`{"version":"v9","release":{}}`), &restored)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown release version")
}

func TestRelease_WithStatusKeepsSharedBodyStatus(t *testing.T) {
	ctx := t.Context()
	acc, err := helmrel.NewAccessor(newTestReleaseWithStatus("app", 2, helmreleasecommon.StatusDeployed))
	require.NoError(t, err)

	deployed := NewReleaseFromAccessor(acc)
	superseded := deployed.WithStatus(ctx, helmreleasecommon.StatusSuperseded)

	got, err := testFullRelease(ctx, superseded)
	require.NoError(t, err)
	assert.Equal(t, helmreleasecommon.StatusSuperseded.String(), got.Status())

	data, err := json.Marshal(superseded)
	require.NoError(t, err)
	assert.Contains(t, string(data), `"status":"superseded"`)

	assert.Equal(t, helmreleasecommon.StatusDeployed, deployed.Status())
	assert.Equal(t, helmreleasecommon.StatusDeployed.String(), acc.Status(), "the wrapped release is not changed")

	got, err = testFullRelease(ctx, deployed)
	require.NoError(t, err)
	assert.Equal(t, helmreleasecommon.StatusDeployed.String(), got.Status())
}

func assertEachPartReadOnce(t *testing.T, s *testKubeStorage, group string) {
	t.Helper()

	reads := groupPartReads(s, group)
	assert.NotEmpty(t, reads)

	for part, count := range lo.CountValues(reads) {
		assert.Equal(t, 1, count, part)
	}
}

func configMapUnstruct(name string) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata":   map[string]any{"name": name, "namespace": testNamespace},
	}}
}

func groupPartReads(s *testKubeStorage, group string) []string {
	return lo.Filter(testGetNames(s.client.Actions()), func(name string, _ int) bool {
		return strings.Contains(name, "."+group+".part-")
	})
}

func testFakeRevisionData(name string, version int) *RevisionData {
	return &RevisionData{
		Metadata:  Metadata{Name: name, Namespace: testNamespace, Version: version, Status: helmreleasecommon.StatusDeployed.String()},
		Archive:   &v2chart.Chart{Metadata: &v2chart.Metadata{Name: fmt.Sprintf("chart-%d", version), Version: "1.0.0"}},
		Resources: &RevisionResources{Manifest: fmt.Sprintf("# revision %d", version)},
	}
}
