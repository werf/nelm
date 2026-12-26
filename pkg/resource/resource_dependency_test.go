package resource_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/werf/logboek"
	"github.com/werf/nelm/v2/pkg/common"
	"github.com/werf/nelm/v2/pkg/resource"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func TestBuildResourcesDependencyFallbackForAllResources(t *testing.T) {
	for _, dependency := range []struct {
		annotation string
		state      string
	}{
		{annotation: deployDependencyAnnotation, state: "ready"},
		{annotation: deleteDependencyAnnotation, state: "absent"},
	} {
		for _, deployType := range []common.DeployType{
			common.DeployTypeInitial, common.DeployTypeInstall, common.DeployTypeUpgrade, common.DeployTypeRollback, common.DeployTypeUninstall,
		} {
			for _, tt := range []struct {
				name         string
				value        string
				wantWarn     bool
				wantExternal bool
				wantErr      string
			}{
				{name: "missing name", value: "group=apps,version=v1,kind=Deployment", wantWarn: true},
				{name: "missing kind", value: "group=apps,version=v1,name=target", wantWarn: true},
				{name: "missing version", value: "group=apps,kind=Deployment,name=target", wantWarn: true},
				{name: "complete target", value: "group=apps,version=v1,kind=Deployment,name=target", wantExternal: true},
				{name: "explicit internal", value: "kind=Deployment,name=target,external=false"},
				{name: "explicit external", value: "kind=Deployment,name=target,external=true", wantErr: `must have "version" property set`},
				{name: "explicit auto", value: "kind=Deployment,name=target,external=auto", wantErr: `must have "version" property set`},
				{name: "invalid external", value: "kind=Deployment,name=target,external=invalid", wantErr: `invalid value "invalid" for property "external"`},
				{name: "unknown property", value: "kind=Deployment,name=target,unknown=value", wantErr: `unknown property "unknown"`},
			} {
				t.Run(dependency.annotation+"/"+string(deployType)+"/"+tt.name, func(t *testing.T) {
					value := "state=" + dependency.state + "," + tt.value
					resSpec := newDependentConfigMapSpec(testReleaseNamespace, map[string]string{dependency.annotation: value})
					current := []*spec.ResourceSpec{resSpec}

					var previous []*spec.ResourceSpec
					switch deployType {
					case common.DeployTypeUninstall:
						previous, current = current, nil
					case common.DeployTypeUpgrade, common.DeployTypeRollback:
						previous = []*spec.ResourceSpec{newDependentConfigMapSpec(testReleaseNamespace, nil)}
					}

					var out bytes.Buffer

					ctx := logboek.NewContext(context.Background(), logboek.NewLogger(&out, &out))

					_, err := resource.BuildResources(ctx, deployType, testRelease(t, deployType), previous, current, nil, resource.BuildResourcesOptions{})
					if tt.wantErr != "" {
						require.ErrorContains(t, err, tt.wantErr)
						require.Empty(t, out.String())

						return
					}

					require.NoError(t, err)

					var deps []*resource.Dependency
					if dependency.annotation == deployDependencyAnnotation {
						res, err := resource.NewInstallableResource(ctx, resSpec, nil, testReleaseNamespace, resource.InstallableResourceOptions{})
						require.NoError(t, err)

						deps = res.ManualDependencies
					} else {
						res, err := resource.NewDeletableResource(ctx, resSpec, nil, testReleaseNamespace, resource.DeletableResourceOptions{})
						require.NoError(t, err)

						deps = res.ManualDependencies
					}

					require.Len(t, deps, 1)
					require.Equal(t, tt.wantExternal, deps[0].External)
					require.Equal(t, value, resSpec.Annotations[dependency.annotation])

					if tt.wantWarn && (deployType != common.DeployTypeUninstall || dependency.annotation != deployDependencyAnnotation) {
						require.Equal(t, 1, strings.Count(out.String(), dependency.annotation))
						require.Contains(t, out.String(), "treated as internal")
						require.NotContains(t, out.String(), "previous release")
					} else {
						require.Empty(t, out.String())
					}
				})
			}
		}
	}
}

func TestBuildResourcesDependencyFallbackWarningsAreNotDuplicated(t *testing.T) {
	for _, annotation := range []string{deployDependencyAnnotation, deleteDependencyAnnotation} {
		t.Run(annotation, func(t *testing.T) {
			state := "ready"
			if annotation == deleteDependencyAnnotation {
				state = "absent"
			}

			annotations := map[string]string{annotation: "state=" + state + ",kind=Deployment,name=target"}
			previous := newDependentConfigMapSpec(testReleaseNamespace, annotations)
			current := newDependentConfigMapSpec(testReleaseNamespace, annotations)

			var out bytes.Buffer

			ctx := logboek.NewContext(context.Background(), logboek.NewLogger(&out, &out))
			_, err := resource.BuildResources(ctx, common.DeployTypeUpgrade, testRelease(t, common.DeployTypeUpgrade),
				[]*spec.ResourceSpec{previous}, []*spec.ResourceSpec{current}, nil, resource.BuildResourcesOptions{})
			require.NoError(t, err)
			require.Equal(t, 1, strings.Count(out.String(), annotation))
		})
	}
}

func TestBuildResourcesDependencyWarningsUseRelevantRevisions(t *testing.T) {
	for _, deployType := range []common.DeployType{common.DeployTypeUpgrade, common.DeployTypeRollback} {
		for _, correction := range []string{"external=false", "annotation removed", "resource removed", "target added", "unchanged"} {
			t.Run(string(deployType)+"/"+correction, func(t *testing.T) {
				annotations := map[string]string{
					deployDependencyAnnotation: "state=ready,kind=Deployment,name=test-deployment",
					deleteDependencyAnnotation: "state=absent,kind=Deployment,name=test-deployment",
				}
				previous := []*spec.ResourceSpec{newDependentConfigMapSpec(testReleaseNamespace, annotations)}

				var current []*spec.ResourceSpec
				switch correction {
				case "external=false":
					current = []*spec.ResourceSpec{newDependentConfigMapSpec(testReleaseNamespace, map[string]string{
						deployDependencyAnnotation: annotations[deployDependencyAnnotation] + ",external=false",
						deleteDependencyAnnotation: annotations[deleteDependencyAnnotation] + ",external=false",
					})}
				case "annotation removed":
					current = []*spec.ResourceSpec{newDependentConfigMapSpec(testReleaseNamespace, nil)}
				case "resource removed":
					current = []*spec.ResourceSpec{defaultDeploymentResourceSpec(testReleaseNamespace)}
				case "target added":
					current = []*spec.ResourceSpec{newDependentConfigMapSpec(testReleaseNamespace, annotations), defaultDeploymentResourceSpec(testReleaseNamespace)}
				case "unchanged":
					current = []*spec.ResourceSpec{newDependentConfigMapSpec(testReleaseNamespace, annotations)}
				}

				var out bytes.Buffer

				ctx := logboek.NewContext(context.Background(), logboek.NewLogger(&out, &out))
				_, err := resource.BuildResources(ctx, deployType, testRelease(t, deployType), previous, current, nil, resource.BuildResourcesOptions{})
				require.NoError(t, err)

				var deployWarnings int
				if correction == "unchanged" {
					deployWarnings = 1
				}

				require.Equal(t, deployWarnings, strings.Count(out.String(), deployDependencyAnnotation))
				require.Equal(t, 1, strings.Count(out.String(), deleteDependencyAnnotation))
			})
		}
	}
}

func TestBuildResourcesDependencyWarningsWithCanceledContext(t *testing.T) {
	for _, dependency := range []struct {
		annotation string
		state      string
	}{
		{annotation: deployDependencyAnnotation, state: "ready"},
		{annotation: deleteDependencyAnnotation, state: "absent"},
	} {
		for _, contextState := range []string{"canceled", "deadline exceeded"} {
			for _, tt := range []struct {
				name     string
				value    string
				wantWarn bool
				wantErr  string
			}{
				{name: "legacy fallback", value: "kind=Deployment,name=target", wantWarn: true},
				{name: "complete external target", value: "group=apps,version=v1,kind=Deployment,name=target"},
				{name: "explicit internal", value: "kind=Deployment,name=target,external=false"},
				{name: "explicit external", value: "kind=Deployment,name=target,external=true", wantErr: `must have "version" property set`},
				{name: "explicit auto", value: "kind=Deployment,name=target,external=auto", wantErr: `must have "version" property set`},
			} {
				t.Run(dependency.annotation+"/"+contextState+"/"+tt.name, func(t *testing.T) {
					var out bytes.Buffer

					logCtx := logboek.NewContext(context.Background(), logboek.NewLogger(&out, &out))

					var (
						ctx    context.Context
						cancel context.CancelFunc
					)
					if contextState == "canceled" {
						ctx, cancel = context.WithCancel(logCtx)
						cancel()
						require.ErrorIs(t, ctx.Err(), context.Canceled)
					} else {
						ctx, cancel = context.WithDeadline(logCtx, time.Unix(0, 0))
						require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
					}

					t.Cleanup(cancel)

					prev := []*spec.ResourceSpec{newDependentConfigMapSpec(testReleaseNamespace, map[string]string{
						dependency.annotation: "state=" + dependency.state + "," + tt.value,
					})}

					var err error

					require.NotPanics(t, func() {
						_, err = resource.BuildResources(ctx, common.DeployTypeUpgrade, testRelease(t, common.DeployTypeUpgrade), prev, prev, nil, resource.BuildResourcesOptions{})
					})

					if tt.wantErr != "" {
						require.ErrorContains(t, err, tt.wantErr)
						require.Empty(t, out.String())

						return
					}

					require.NoError(t, err)

					if tt.wantWarn {
						require.Contains(t, out.String(), dependency.annotation)
						require.Contains(t, out.String(), "treated as internal")
					} else {
						require.Empty(t, out.String())
					}
				})
			}
		}
	}
}

func TestBuildResourcesUninstallDeployWarningsOnlyForInstalledResources(t *testing.T) {
	for _, tt := range []struct {
		name         string
		hook         string
		deployOn     string
		withPeer     bool
		patch        bool
		wantInstall  bool
		wantWarnings int
	}{
		{name: "ordinary resource"},
		{name: "install hook", hook: "pre-install"},
		{name: "pre-delete hook", hook: "pre-delete", wantInstall: true, wantWarnings: 1},
		{name: "post-delete hook", hook: "post-delete", wantInstall: true, wantWarnings: 1},
		{name: "deploy-on delete", deployOn: "delete", wantInstall: true, wantWarnings: 1},
		{name: "overridden delete hook", hook: "pre-delete", deployOn: "install"},
		{name: "delete hook with ordinary peer", hook: "pre-delete", withPeer: true, wantInstall: true},
		{name: "patched delete hook", hook: "pre-delete", patch: true, wantInstall: true, wantWarnings: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			annotations := map[string]string{
				deployDependencyAnnotation: "state=ready,kind=Deployment,name=test-deployment",
				deleteDependencyAnnotation: "state=absent,kind=Deployment,name=absent-delete-target",
			}
			if tt.hook != "" {
				annotations["helm.sh/hook"] = tt.hook
			}

			if tt.deployOn != "" {
				annotations["werf.io/deploy-on"] = tt.deployOn
			}

			var patchers []spec.ResourcePatcher
			if tt.patch {
				delete(annotations, deployDependencyAnnotation)
				patchers = []spec.ResourcePatcher{spec.NewExtraMetadataPatcher(map[string]string{
					deployDependencyAnnotation: "state=ready,kind=Deployment,name=test-deployment",
				}, nil)}
			}

			previous := []*spec.ResourceSpec{newDependentConfigMapSpec(testReleaseNamespace, annotations)}
			if tt.withPeer {
				previous = append(previous, defaultDeploymentResourceSpec(testReleaseNamespace))
			}

			var out bytes.Buffer

			ctx := logboek.NewContext(context.Background(), logboek.NewLogger(&out, &out))
			resources, err := resource.BuildResources(ctx, common.DeployTypeUninstall, testRelease(t, common.DeployTypeUninstall), previous, nil, patchers, resource.BuildResourcesOptions{})
			require.NoError(t, err)
			require.Equal(t, tt.wantWarnings, strings.Count(out.String(), deployDependencyAnnotation))
			require.Equal(t, 1, strings.Count(out.String(), deleteDependencyAnnotation))

			inst := resources.Installable

			if tt.wantInstall {
				require.Len(t, inst, 1)
				require.Equal(t, "dependent", inst[0].Name)
			} else {
				require.Empty(t, inst)
			}
		})
	}
}

func TestBuildResourcesWarnsOnPatchedDependencyFallback(t *testing.T) {
	resSpec := newDependentConfigMapSpec(testReleaseNamespace, nil)
	patcher := spec.NewExtraMetadataPatcher(map[string]string{
		deployDependencyAnnotation: "state=ready,kind=Deployment,name=target",
	}, nil)

	var out bytes.Buffer

	ctx := logboek.NewContext(context.Background(), logboek.NewLogger(&out, &out))
	resources, err := resource.BuildResources(ctx, common.DeployTypeInitial, testRelease(t, common.DeployTypeInitial), nil,
		[]*spec.ResourceSpec{resSpec}, []spec.ResourcePatcher{patcher}, resource.BuildResourcesOptions{})
	require.NoError(t, err)
	require.Len(t, resources.Installable, 1)
	require.Len(t, resources.Installable[0].ManualDependencies, 1)
	require.False(t, resources.Installable[0].ManualDependencies[0].External)
	require.Equal(t, 1, strings.Count(out.String(), deployDependencyAnnotation))
	require.NotContains(t, resSpec.Annotations, deployDependencyAnnotation)
}
