package release

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	helmchart "github.com/werf/nelm/v2/pkg/helm/pkg/chart"
	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	chartv2 "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func TestMultipartLargeDescriptionStaysInState(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			rls.Info.Description = rls.Config["large"].(string)[:multipartObjectLimit-2000]
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			data, err := s.storage.LoadRevision(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}, LoadRevisionOptions{})
			require.NoError(t, err)
			assert.Equal(t, rls.Info.Description, data.State.Description)
			head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
			require.NoError(t, err)
			stub, err := decodeStoredObject(head)
			require.NoError(t, err)
			assert.Equal(t, multipartMessage, stub.Info.Description)
		})
	}
}

func TestMultipartPatchesMatchOrdinaryCodec(t *testing.T) {
	for _, fixture := range []string{"root", "dependencies", "runtime files", "lookalike files", "parent", "missing", "empty", "nil chart"} {
		t.Run(fixture, func(t *testing.T) {
			ctx := context.Background()
			s := newTestMultipartStorage(t, kubeStorageKindSecret)
			rls := multipartTestRelease(t, 1)
			rootPatch := &chartcommon.File{Name: "patches.yaml", Data: []byte("diffPatches:\n- patch: '.data.value += \"R\"'\n")}

			rls.Chart.Files = []*chartcommon.File{rootPatch}
			switch fixture {
			case "dependencies":
				rls.Chart.AddDependency(&chartv2.Chart{
					Metadata: &chartv2.Metadata{Name: "sub"},
					Files: []*chartcommon.File{
						{
							Name: "patches.yaml",
							Data: []byte("diffPatches:\n- patch: '.data.value += \"S\"'\n"),
						},
					},
				})
			case "runtime files":
				rls.Chart.WerfDataFiles = []*chartcommon.File{
					{
						Name: ".werf-data/metadata.yaml",
						Data: []byte("apiVersion: v2\ndefaultPatchesDisable: true\npatches:\n- patches/p.yaml\n"),
					},
					{
						Name: ".werf-data/patches/p.yaml",
						Data: []byte("diffPatches:\n- patch: '.data.value += \"P\"'\n"),
					},
				}
				rls.Chart.RuntimeFiles = []*chartcommon.File{{Name: "patches.yaml", Data: []byte("invalid runtime patch data")}}
			case "lookalike files":
				rls.Chart.Files = append(rls.Chart.Files, &chartcommon.File{
					Name: ".werf-data/metadata.yaml",
					Data: []byte("invalid arbitrary archive data"),
				})
			case "parent":
				parent := &chartv2.Chart{Metadata: &chartv2.Metadata{Name: "runtime-parent"}}
				parent.AddDependency(rls.Chart)
			case "missing":
				rls.Chart.Files = nil
			case "empty":
				rootPatch.Data = []byte{}
			case "nil chart":
				rls.Chart = nil
			}

			encoded, err := encodeRelease(rls)
			require.NoError(t, err)
			ordinary, err := decodeRelease(encoded)
			require.NoError(t, err)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			revision := Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}
			data, err := s.storage.LoadRevision(ctx, revision, LoadRevisionOptions{Resources: true})
			require.NoError(t, err)

			for _, disabled := range []bool{false, true} {
				var expectedRules, actualRules []spec.Patch
				if !disabled && ordinary.Chart != nil {
					accessor, err := helmchart.NewAccessor(ordinary.Chart)
					require.NoError(t, err)
					patches, err := spec.CollectChartPatches(accessor)
					require.NoError(t, err)

					expectedRules = patches.Diff
				}

				if !disabled {
					for _, file := range data.Resources.Patches {
						patches, err := spec.ParseChartPatchesData(ctx, file.Data, file.ChartScope)
						require.NoError(t, err)

						actualRules = append(actualRules, patches.Diff...)
					}
				}

				expected, err := spec.CompilePatches(expectedRules)
				require.NoError(t, err)
				actual, err := spec.CompilePatches(actualRules)
				require.NoError(t, err)

				for _, filePath := range []string{"chart/templates/a.yaml", "chart/charts/sub/templates/a.yaml", "unrelated/templates/a.yaml"} {
					obj := &unstructured.Unstructured{
						Object: map[string]any{
							"apiVersion": "v1",
							"kind":       "ConfigMap",
							"metadata":   map[string]any{"name": "a"},
							"data":       map[string]any{"value": ""},
						},
					}
					meta := spec.NewResourceMetaFromUnstructured(obj, testNamespace, filePath)
					want, err := spec.ApplyPatches(ctx, expected, meta, testNamespace, obj.DeepCopy(), spec.ApplyPatchesOptions{})
					require.NoError(t, err)
					got, err := spec.ApplyPatches(ctx, actual, meta, testNamespace, obj.DeepCopy(), spec.ApplyPatchesOptions{})
					require.NoError(t, err)
					assert.Equal(t, want, got)
				}
			}

			full, err := getTestRelease(ctx, s.storage, revision.Name, revision.Version)
			require.NoError(t, err)

			if fixture != "nil chart" {
				assert.Empty(t, full.Chart().(*chartv2.Chart).Dependencies())
				assert.Empty(t, full.Chart().(*chartv2.Chart).WerfDataFiles)
			}
		})
	}
}

func TestMultipartEmptyFieldsMatchOrdinaryCodec(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		for _, empty := range []bool{false, true} {
			name := "nil"
			if empty {
				name = "empty"
			}

			t.Run(string(kind)+"/"+name, func(t *testing.T) {
				s := newTestMultipartStorage(t, kind)
				rls := multipartTestRelease(t, 1)
				rls.Manifest = rls.Config["large"].(string)
				rls.Config, rls.Hooks, rls.Info.Resources = nil, nil, nil

				var fileData []byte
				if empty {
					rls.Config = map[string]any{}
					rls.Hooks = []*helmrelease.Hook{}
					rls.Info.Resources = map[string][]runtime.Object{}
					fileData = []byte{}
				}

				rls.Chart.Files = []*chartcommon.File{{Name: "patches.yaml", Data: fileData}}
				body, err := encodeRelease(rls)
				require.NoError(t, err)
				ordinary, err := decodeRelease(body)
				require.NoError(t, err)
				require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
				full, err := getTestRelease(ctx, s.storage, rls.Name, 1)
				require.NoError(t, err)

				multipart := full.Releaser().(*helmrelease.Release)
				assert.Equal(t, ordinary.Config, multipart.Config)
				assert.Equal(t, ordinary.Hooks, multipart.Hooks)
				assert.Equal(t, ordinary.Info.Resources, multipart.Info.Resources)
				data, err := s.storage.LoadRevision(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}, LoadRevisionOptions{Resources: true})
				require.NoError(t, err)
				require.Len(t, data.Resources.Patches, 1)
				assert.Equal(t, ordinary.Chart.Files[0].Data, data.Resources.Patches[0].Data)
			})
		}
	}
}

func TestMultipartStubDescriptionIsDiagnostic(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			rls.Info.Description = "native deployment description"
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
			require.NoError(t, err)
			stub, err := decodeStoredObject(head)
			require.NoError(t, err)
			assert.Equal(t, multipartMessage, stub.Info.Description)

			full, err := getTestRelease(ctx, s.storage, rls.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, rls.Info.Description, full.Releaser().(*helmrelease.Release).Info.Description)
		})
	}
}
