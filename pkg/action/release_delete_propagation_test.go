package action

import (
	"context"
	"testing"
	"time"

	"github.com/samber/lo"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/werf/nelm/v2/pkg/common"
	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
)

func TestReleaseActions_DefaultDeletePropagation(t *testing.T) {
	tests := []struct {
		name string
		run  func(t *testing.T, ctx context.Context, api *progressPhasesAPI, chartPath, propagation string) error
	}{
		{
			name: "install",
			run: func(t *testing.T, ctx context.Context, api *progressPhasesAPI, chartPath, propagation string) error {
				opts := newStuckRevisionInstallOptions(t, api)
				opts.Chart = chartPath
				opts.DefaultDeletePropagation = propagation
				_, err := ReleaseInstall(ctx, "progress-release", "progress-ns", opts)

				return err
			},
		},
		{
			name: "install of a plan",
			run: func(t *testing.T, ctx context.Context, api *progressPhasesAPI, chartPath, propagation string) error {
				opts := newStuckRevisionInstallOptions(t, api)
				planOpts := ReleasePlanInstallOptions{
					KubeConnectionOptions: api.kubeOpts, Chart: chartPath, TempDirPath: t.TempDir(), ReleaseInstallRuntimeOptions: opts.ReleaseInstallRuntimeOptions,
				}
				planOpts.DefaultDeletePropagation = propagation

				var err error

				opts.LegacyPlanArtifact, err = ReleasePlanInstall(ctx, "progress-release", "progress-ns", planOpts)
				require.NoError(t, err)

				opts.PlanArtifactLifetime = time.Hour
				_, err = ReleaseInstall(ctx, "progress-release", "progress-ns", opts)

				return err
			},
		},
		{
			name: "rollback",
			run: func(t *testing.T, ctx context.Context, api *progressPhasesAPI, _, propagation string) error {
				opts := newTestRollbackOptions(t, api, 1)
				opts.DefaultDeletePropagation = propagation

				return ReleaseRollback(ctx, "progress-release", "progress-ns", opts)
			},
		},
		{
			name: "uninstall",
			run: func(t *testing.T, ctx context.Context, api *progressPhasesAPI, _, propagation string) error {
				opts := newTestUninstallOptions(t, api)
				opts.DefaultDeletePropagation = propagation

				return ReleaseUninstall(ctx, "progress-release", "progress-ns", opts)
			},
		},
	}

	for _, tt := range tests {
		for _, propagation := range []metav1.DeletionPropagation{"", metav1.DeletePropagationOrphan} {
			t.Run(tt.name+lo.Ternary(propagation == "", " by default", " "+string(propagation)), func(t *testing.T) {
				api := newProgressPhasesAPI(t)
				api.state.RWTransaction(func(s *progressPhasesAPIState) { s.allowApply = true })

				manifest := addReleaseConfigMap(t, api, "progress-resource", nil)
				addProgressPhaseRevisionWithStatus(t, api, 1, manifest, helmreleasestatus.StatusSuperseded)
				addProgressPhaseRevision(t, api, 2, manifest+"\n---\n"+addReleaseConfigMap(t, api, "deleted-resource", nil))

				require.NoError(t, tt.run(t, newStuckRevisionContext(t), api, newDeleteCandidatesChart(t, manifest), string(propagation)))
				api.state.RTransaction(func(s *progressPhasesAPIState) {
					assert.Equal(t, lo.CoalesceOrEmpty(propagation, common.DefaultDeletePropagation), s.deletePropagations["deleted-resource"])
				})
			})
		}
	}
}
