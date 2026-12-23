package release_test

import (
	"encoding/json"
	"testing"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/werf/nelm/v2/pkg/common"
	v3chart "github.com/werf/nelm/v2/pkg/helm/intern/chart/v3"
	helmchart "github.com/werf/nelm/v2/pkg/helm/pkg/chart"
	v2chart "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/helm/pkg/strvals"
	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func TestIsReleaseUpToDate(t *testing.T) {
	cmManifest := func(dataVal string) string {
		return `apiVersion: v1
kind: ConfigMap
metadata:
  name: test-cm
data:
  key: ` + dataVal + "\n"
	}

	nonTriggeringCMManifest := func(dataVal, triggersRelease string) string {
		return `apiVersion: v1
kind: ConfigMap
metadata:
  name: non-triggering-cm
  annotations:
    werf.io/triggers-release: "` + triggersRelease + `"
data:
  key: ` + dataVal + "\n"
	}

	baseOldRel := func() *helmrelease.Release {
		return &helmrelease.Release{
			Info:     &helmrelease.Info{Status: helmreleasecommon.StatusDeployed},
			Config:   map[string]interface{}{},
			Manifest: cmManifest("value1"),
			Hooks:    []*helmrelease.Hook{{Manifest: cmManifest("hookval1")}},
		}
	}

	baseNewRel := func() *helmrelease.Release {
		return &helmrelease.Release{
			Info:     &helmrelease.Info{Status: helmreleasecommon.StatusDeployed},
			Config:   map[string]interface{}{},
			Manifest: cmManifest("value1"),
			Hooks:    []*helmrelease.Hook{{Manifest: cmManifest("hookval1")}},
		}
	}

	setValues := func(set string) map[string]interface{} {
		vals := map[string]interface{}{}
		require.NoError(t, strvals.ParseInto(set, vals))

		return vals
	}

	storedValues := func(vals map[string]interface{}) map[string]interface{} {
		data, err := json.Marshal(vals)
		require.NoError(t, err)

		var stored map[string]interface{}
		require.NoError(t, json.Unmarshal(data, &stored))

		return stored
	}

	withConfig := func(r *helmrelease.Release, config map[string]interface{}) *helmrelease.Release {
		r.Config = config

		return r
	}

	tests := []struct {
		name             string
		oldRel           *helmrelease.Release
		newRel           *helmrelease.Release
		expectedUpToDate bool
		expectedReason   release.ReleaseOutdatedReason
	}{
		{
			name:             "up-to-date",
			oldRel:           baseOldRel(),
			newRel:           baseNewRel(),
			expectedUpToDate: true,
			expectedReason:   release.ReleaseOutdatedReasonNone,
		},
		{
			name:             "no-previous-release",
			oldRel:           nil,
			newRel:           baseNewRel(),
			expectedUpToDate: false,
			expectedReason:   release.ReleaseOutdatedReasonNoPreviousRelease,
		},
		{
			name: "status-not-deployed",
			oldRel: func() *helmrelease.Release {
				r := baseOldRel()
				r.Info.Status = helmreleasecommon.StatusFailed

				return r
			}(),
			newRel:           baseNewRel(),
			expectedUpToDate: false,
			expectedReason:   release.ReleaseOutdatedReasonReleaseStatusNotDeployed,
		},
		{
			name: "notes-changed",
			oldRel: func() *helmrelease.Release {
				r := baseOldRel()
				r.Info.Notes = "old"

				return r
			}(),
			newRel: func() *helmrelease.Release {
				r := baseNewRel()
				r.Info.Notes = "new"

				return r
			}(),
			expectedUpToDate: false,
			expectedReason:   release.ReleaseOutdatedReasonNotesChanged,
		},
		{
			name: "values-changed",
			oldRel: func() *helmrelease.Release {
				r := baseOldRel()
				r.Config = map[string]interface{}{"a": 1}

				return r
			}(),
			newRel: func() *helmrelease.Release {
				r := baseNewRel()
				r.Config = map[string]interface{}{"a": 2}

				return r
			}(),
			expectedUpToDate: false,
			expectedReason:   release.ReleaseOutdatedReasonValuesChanged,
		},
		{
			name:             "set-number-unchanged-after-storage-round-trip",
			oldRel:           withConfig(baseOldRel(), storedValues(setValues("replicas=3,ratio=0.5,enabled=true"))),
			newRel:           withConfig(baseNewRel(), setValues("replicas=3,ratio=0.5,enabled=true")),
			expectedUpToDate: true,
			expectedReason:   release.ReleaseOutdatedReasonNone,
		},
		{
			name:             "set-number-changed",
			oldRel:           withConfig(baseOldRel(), storedValues(setValues("replicas=3"))),
			newRel:           withConfig(baseNewRel(), setValues("replicas=4")),
			expectedUpToDate: false,
			expectedReason:   release.ReleaseOutdatedReasonValuesChanged,
		},
		{
			name:             "set-number-replaced-with-string",
			oldRel:           withConfig(baseOldRel(), storedValues(setValues("replicas=3"))),
			newRel:           withConfig(baseNewRel(), map[string]interface{}{"replicas": "3"}),
			expectedUpToDate: false,
			expectedReason:   release.ReleaseOutdatedReasonValuesChanged,
		},
		{
			name:             "set-nested-numbers-unchanged-after-storage-round-trip",
			oldRel:           withConfig(baseOldRel(), storedValues(setValues("app.replicas=3,app.ports[0]=80,app.ports[1]=443,app.backends[0].weight=10"))),
			newRel:           withConfig(baseNewRel(), setValues("app.replicas=3,app.ports[0]=80,app.ports[1]=443,app.backends[0].weight=10")),
			expectedUpToDate: true,
			expectedReason:   release.ReleaseOutdatedReasonNone,
		},
		{
			name:             "set-nested-number-changed",
			oldRel:           withConfig(baseOldRel(), storedValues(setValues("app.replicas=3,app.ports[0]=80,app.ports[1]=443,app.backends[0].weight=10"))),
			newRel:           withConfig(baseNewRel(), setValues("app.replicas=3,app.ports[0]=80,app.ports[1]=8443,app.backends[0].weight=10")),
			expectedUpToDate: false,
			expectedReason:   release.ReleaseOutdatedReasonValuesChanged,
		},
		{
			name: "hooks-changed",
			oldRel: func() *helmrelease.Release {
				r := baseOldRel()
				r.Hooks = []*helmrelease.Hook{{Manifest: cmManifest("hookval1")}}

				return r
			}(),
			newRel: func() *helmrelease.Release {
				r := baseNewRel()
				r.Hooks = []*helmrelease.Hook{{Manifest: cmManifest("hookval2")}}

				return r
			}(),
			expectedUpToDate: false,
			expectedReason:   release.ReleaseOutdatedReasonHooksChanged,
		},
		{
			name: "manifests-changed",
			oldRel: func() *helmrelease.Release {
				r := baseOldRel()
				r.Hooks = nil
				r.Manifest = cmManifest("value1")

				return r
			}(),
			newRel: func() *helmrelease.Release {
				r := baseNewRel()
				r.Hooks = nil
				r.Manifest = cmManifest("value2")

				return r
			}(),
			expectedUpToDate: false,
			expectedReason:   release.ReleaseOutdatedReasonManifestsChanged,
		},
		{
			name: "non-triggering-manifest-changed",
			oldRel: func() *helmrelease.Release {
				r := baseOldRel()
				r.Manifest = cmManifest("value1") + "---\n" + nonTriggeringCMManifest("value1", "false")

				return r
			}(),
			newRel: func() *helmrelease.Release {
				r := baseNewRel()
				r.Manifest = cmManifest("value1") + "---\n" + nonTriggeringCMManifest("value2", "false")

				return r
			}(),
			expectedUpToDate: true,
			expectedReason:   release.ReleaseOutdatedReasonNone,
		},
		{
			name:   "non-triggering-manifest-added",
			oldRel: baseOldRel(),
			newRel: func() *helmrelease.Release {
				r := baseNewRel()
				r.Manifest = cmManifest("value1") + "---\n" + nonTriggeringCMManifest("value1", "false")

				return r
			}(),
			expectedUpToDate: true,
			expectedReason:   release.ReleaseOutdatedReasonNone,
		},
		{
			name: "non-triggering-manifest-removed",
			oldRel: func() *helmrelease.Release {
				r := baseOldRel()
				r.Manifest = cmManifest("value1") + "---\n" + nonTriggeringCMManifest("value1", "false")

				return r
			}(),
			newRel:           baseNewRel(),
			expectedUpToDate: true,
			expectedReason:   release.ReleaseOutdatedReasonNone,
		},
		{
			name: "non-triggering-hook-changed",
			oldRel: func() *helmrelease.Release {
				r := baseOldRel()
				r.Hooks = append(r.Hooks, &helmrelease.Hook{Manifest: nonTriggeringCMManifest("hookval1", "false")})

				return r
			}(),
			newRel: func() *helmrelease.Release {
				r := baseNewRel()
				r.Hooks = append(r.Hooks, &helmrelease.Hook{Manifest: nonTriggeringCMManifest("hookval2", "false")})

				return r
			}(),
			expectedUpToDate: true,
			expectedReason:   release.ReleaseOutdatedReasonNone,
		},
		{
			name: "triggers-release-switched-to-true",
			oldRel: func() *helmrelease.Release {
				r := baseOldRel()
				r.Manifest = cmManifest("value1") + "---\n" + nonTriggeringCMManifest("value1", "false")

				return r
			}(),
			newRel: func() *helmrelease.Release {
				r := baseNewRel()
				r.Manifest = cmManifest("value1") + "---\n" + nonTriggeringCMManifest("value1", "true")

				return r
			}(),
			expectedUpToDate: false,
			expectedReason:   release.ReleaseOutdatedReasonManifestsChanged,
		},
		{
			name: "triggering-manifest-changed-next-to-non-triggering",
			oldRel: func() *helmrelease.Release {
				r := baseOldRel()
				r.Manifest = cmManifest("value1") + "---\n" + nonTriggeringCMManifest("value1", "false")

				return r
			}(),
			newRel: func() *helmrelease.Release {
				r := baseNewRel()
				r.Manifest = cmManifest("value2") + "---\n" + nonTriggeringCMManifest("value1", "false")

				return r
			}(),
			expectedUpToDate: false,
			expectedReason:   release.ReleaseOutdatedReasonManifestsChanged,
		},
		{
			name: "empty-or-null-metadata-maps-equal-absent",
			oldRel: func() *helmrelease.Release {
				r := baseOldRel()
				r.Manifest = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: test-cm\n  annotations: {}\n  labels: null\ndata:\n  key: value1\n"

				return r
			}(),
			newRel:           baseNewRel(),
			expectedUpToDate: true,
			expectedReason:   release.ReleaseOutdatedReasonNone,
		},
		{
			name: "label-changed",
			oldRel: func() *helmrelease.Release {
				r := baseOldRel()
				r.Manifest = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: test-cm\n  labels:\n    tier: blue\ndata:\n  key: value1\n"

				return r
			}(),
			newRel: func() *helmrelease.Release {
				r := baseNewRel()
				r.Manifest = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: test-cm\n  labels:\n    tier: green\ndata:\n  key: value1\n"

				return r
			}(),
			expectedUpToDate: false,
			expectedReason:   release.ReleaseOutdatedReasonManifestsChanged,
		},
		{
			name: "label-changed-next-to-invalid-label",
			oldRel: func() *helmrelease.Release {
				r := baseOldRel()
				r.Manifest = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: test-cm\n  labels:\n    tier: blue\n    build: 1\ndata:\n  key: value1\n"

				return r
			}(),
			newRel: func() *helmrelease.Release {
				r := baseNewRel()
				r.Manifest = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: test-cm\n  labels:\n    tier: green\n    build: 1\ndata:\n  key: value1\n"

				return r
			}(),
			expectedUpToDate: false,
			expectedReason:   release.ReleaseOutdatedReasonManifestsChanged,
		},
	}

	accessor := func(t *testing.T, rel *helmrelease.Release) helmrel.Accessor {
		t.Helper()

		if rel == nil {
			return nil
		}

		acc, err := helmrel.NewAccessor(rel)
		require.NoError(t, err)

		return acc
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var oldRel *release.Release
			if tt.oldRel != nil {
				oldRel = release.NewReleaseFromAccessor(accessor(t, tt.oldRel))
			}

			result, err := release.IsReleaseUpToDate(t.Context(), oldRel, release.NewReleaseFromAccessor(accessor(t, tt.newRel)))
			require.NoError(t, err)
			assert.Equal(t, tt.expectedUpToDate, result.UpToDate)
			assert.Equal(t, tt.expectedReason, result.Reason)
		})
	}
}

func TestNewRelease_PreservesInfoAnnotations(t *testing.T) {
	charts := []struct {
		name  string
		chart helmchart.Charter
	}{
		{
			name: "chart v2",
			chart: &v2chart.Chart{Metadata: &v2chart.Metadata{
				Name: "mychart", Version: "1.0.0", APIVersion: v2chart.APIVersionV2,
			}},
		},
		{
			name: "chart v3",
			chart: &v3chart.Chart{Metadata: &v3chart.Metadata{
				Name: "mychart", Version: "1.0.0", APIVersion: v3chart.APIVersionV3,
			}},
		},
	}
	annotationCases := []struct {
		name   string
		values map[string]string
	}{
		{
			name: "populated",
			values: map[string]string{
				"packages.deckhouse.io/managed-by": "deckhouse",
				"description":                      "релиз",
				"empty":                            "",
			},
		},
		{name: "nil"},
		{name: "empty", values: map[string]string{}},
	}

	for _, chrt := range charts {
		t.Run(chrt.name, func(t *testing.T) {
			chartAccessor, err := helmchart.NewAccessor(chrt.chart)
			require.NoError(t, err)

			for _, tt := range annotationCases {
				t.Run(tt.name, func(t *testing.T) {
					original, err := release.NewRelease("myrelease", "myns", 1, common.DeployTypeInstall, []*spec.ResourceSpec{}, chartAccessor, map[string]any{}, release.ReleaseOptions{
						InfoAnnotations: tt.values,
					})
					require.NoError(t, err)
					annotations, err := original.Annotations(t.Context())
					require.NoError(t, err)
					assert.Equal(t, tt.values, annotations)

					data, err := json.Marshal(original)
					require.NoError(t, err)

					var env struct {
						Version string          `json:"version"`
						Release json.RawMessage `json:"release"`
					}
					require.NoError(t, json.Unmarshal(data, &env))

					storageRelease := &helmrelease.Release{}
					require.NoError(t, json.Unmarshal(env.Release, storageRelease))
					require.NotNil(t, storageRelease.Info)

					var restored release.Release
					require.NoError(t, json.Unmarshal(data, &restored))

					annotations, err = restored.Annotations(t.Context())
					require.NoError(t, err)

					if len(tt.values) == 0 {
						assert.NotContains(t, string(data), `"annotations"`)
						assert.Nil(t, annotations)
						assert.Empty(t, storageRelease.Info.Annotations)
					} else {
						assert.Equal(t, tt.values, annotations)
						assert.Equal(t, tt.values, storageRelease.Info.Annotations)
					}
				})
			}
		})
	}
}

func TestReleaseToResourceSpecs_RollbackToSameReleaseIsUpToDate(t *testing.T) {
	tests := []struct {
		name     string
		manifest string
		storeAs  common.StoreAs
	}{
		{
			name: "no annotations and labels",
			manifest: `apiVersion: v1
kind: ConfigMap
metadata:
  name: test-cm
data:
  key: value
`,
		},
		{
			name: "empty annotations and labels",
			manifest: `apiVersion: v1
kind: ConfigMap
metadata:
  name: test-cm
  annotations: {}
  labels: {}
data:
  key: value
`,
		},
		{
			name: "annotations without labels",
			manifest: `apiVersion: v1
kind: ConfigMap
metadata:
  name: test-cm
  annotations:
    key: value
data:
  key: value
`,
		},
		{
			name: "hook without labels",
			manifest: `apiVersion: v1
kind: ConfigMap
metadata:
  name: test-cm
  annotations:
    helm.sh/hook: pre-install
data:
  key: value
`,
			storeAs: common.StoreAsHook,
		},
	}

	chartAccessor, err := helmchart.NewAccessor(&v2chart.Chart{Metadata: &v2chart.Metadata{
		Name: "mychart", Version: "1.0.0", APIVersion: v2chart.APIVersionV2,
	}})
	require.NoError(t, err)

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()

			res, err := spec.NewResourceSpecFromManifest(ctx, tt.manifest, "myns", spec.ResourceSpecOptions{
				FilePath: "templates/cm.yaml",
				StoreAs:  lo.Ternary(tt.storeAs == "", common.StoreAsRegular, tt.storeAs),
			})
			require.NoError(t, err)

			deployedRel, err := release.NewRelease("myrelease", "myns", 1, common.DeployTypeInstall, []*spec.ResourceSpec{res}, chartAccessor, map[string]any{}, release.ReleaseOptions{})
			require.NoError(t, err)

			deployedRel = deployedRel.WithStatus(ctx, helmreleasecommon.StatusDeployed)

			rollbackResources, err := deployedRel.ResourceSpecs(ctx)
			require.NoError(t, err)

			rollbackRel, err := release.NewRelease("myrelease", "myns", 2, common.DeployTypeRollback, rollbackResources, chartAccessor, map[string]any{}, release.ReleaseOptions{})
			require.NoError(t, err)

			rollbackRel = rollbackRel.WithStatus(ctx, helmreleasecommon.StatusDeployed)

			result, err := release.IsReleaseUpToDate(ctx, deployedRel, rollbackRel)
			require.NoError(t, err)
			assert.True(t, result.UpToDate, result.Reason)

			result, err = release.IsReleaseUpToDate(ctx, rollbackRel, deployedRel)
			require.NoError(t, err)
			assert.True(t, result.UpToDate, result.Reason)
		})
	}
}
