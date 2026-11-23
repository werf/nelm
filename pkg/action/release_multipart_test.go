package action

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func TestSavedPatchesPreserveScopeOrderAndDisable(t *testing.T) {
	for _, disable := range []bool{false, true} {
		t.Run(map[bool]string{false: "enabled", true: "disabled"}[disable], func(t *testing.T) {
			ctx := context.Background()
			resources := &release.RevisionResources{Patches: []release.RevisionPatchFile{
				{ChartScope: "app/charts/sub", Data: []byte("diffPatches:\n- patch: '.data.value += \"S\"'\n")},
				{ChartScope: "app", Data: []byte("diffPatches:\n- patch: '.data.value += \"R\"'\n")},
			}}
			file := filepath.Join(t.TempDir(), "patches.yaml")
			require.NoError(t, os.WriteFile(file, []byte("diffPatches:\n- patch: '.data.value += \"P\"'\n"), 0o600))
			patches, err := resolveSavedDiffPatches(ctx, resources, disable, []string{file}, spec.Patches{
				Diff: []spec.Patch{{Patch: `.data.value += "L"`}},
			})
			require.NoError(t, err)

			for _, chartScope := range []string{"app", "app/charts/sub"} {
				obj := &unstructured.Unstructured{
					Object: map[string]any{
						"apiVersion": "v1",
						"kind":       "ConfigMap",
						"metadata":   map[string]any{"name": "app"},
						"data":       map[string]any{"value": ""},
					},
				}
				meta := spec.NewResourceMetaFromUnstructured(obj, "ns", chartScope+"/templates/app.yaml")
				result, err := spec.ApplyPatches(ctx, patches.Diff, meta, "ns", obj, spec.ApplyPatchesOptions{})
				require.NoError(t, err)

				expected := "RPL"
				if chartScope == "app/charts/sub" {
					expected = "SRPL"
				}

				if disable {
					expected = "PL"
				}

				assert.Equal(t, expected, result.Object["data"].(map[string]any)["value"])
			}
		})
	}
}
