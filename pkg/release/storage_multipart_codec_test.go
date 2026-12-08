package release

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	helmchart "github.com/werf/nelm/v2/pkg/helm/pkg/chart"
	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	chartv2 "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

func TestDecodeMultipartStateRejectsUnauthenticHeads(t *testing.T) {
	for name, corrupt := range map[string]func(t *testing.T, head *storedObject){
		"empty placeholder label": func(t *testing.T, head *storedObject) {
			head.Labels[multipartPlaceholderLabel] = ""
		},
		"placeholder label of another revision": func(t *testing.T, head *storedObject) {
			head.Labels[multipartPlaceholderLabel] = "2.attempt"
		},
		"missing role": func(t *testing.T, head *storedObject) {
			delete(head.Labels, multipartRoleLabel)
		},
		"nelm owner": func(t *testing.T, head *storedObject) {
			head.Labels[storageLabelOwner] = multipartOwner
		},
		"status label differs": func(t *testing.T, head *storedObject) {
			head.Labels[storageLabelStatus] = helmreleasecommon.StatusFailed.String()
		},
		"inherited role on ordinary upgrade": func(t *testing.T, head *storedObject) {
			rls := newTestReleaseWithStatus("multipart", 1, helmreleasecommon.StatusDeployed)
			ordinary, err := newStoredObject(testNamespace, rls, storageLabelCreatedAt)
			require.NoError(t, err)

			head.Body = ordinary.Body
		},
		"copied by rollback": func(t *testing.T, head *storedObject) {
			editTestMultipartHead(t, head, func(rls *helmrelease.Release) { rls.Version = 2 })
			head.Key, head.Labels[storageLabelVersion] = storageKey("multipart", 2), "2"
		},
		"attempt origin": func(t *testing.T, head *storedObject) {
			editTestHeadBody(t, head, func(body map[string]any) {
				editTestMultipartReleaseFile(t, body, func(file map[string]any) { file["attempt"] = "x" })
			})
		},
		"missing release file": func(t *testing.T, head *storedObject) {
			editTestMultipartHead(t, head, func(rls *helmrelease.Release) { rls.Chart.Files = nil })
		},
		"duplicate release file": func(t *testing.T, head *storedObject) {
			editTestMultipartHead(t, head, func(rls *helmrelease.Release) {
				data := multipartTestReleaseFileData(t, rls)
				rls.Chart.Files = append(rls.Chart.Files, &chartcommon.File{Name: ".nelm/release.json", Data: data})
			})
		},
		"malformed release file": func(t *testing.T, head *storedObject) {
			editTestHeadBody(t, head, func(body map[string]any) {
				multipartTestReleaseFileEntry(t, body)["data"] = base64.StdEncoding.EncodeToString([]byte("{"))
			})
		},
		"release file of another release": func(t *testing.T, head *storedObject) {
			editTestHeadBody(t, head, func(body map[string]any) {
				editTestMultipartReleaseFile(t, body, func(file map[string]any) { file["name"] = "other" })
			})
		},
		"release file of another namespace": func(t *testing.T, head *storedObject) {
			editTestHeadBody(t, head, func(body map[string]any) {
				editTestMultipartReleaseFile(t, body, func(file map[string]any) { file["namespace"] = "other" })
			})
		},
		"missing index": func(t *testing.T, head *storedObject) {
			editTestHeadBody(t, head, func(body map[string]any) {
				editTestMultipartReleaseFile(t, body, func(file map[string]any) { delete(file, "groups") })
			})
		},
		"unknown index version": func(t *testing.T, head *storedObject) {
			editTestHeadBody(t, head, func(body map[string]any) {
				editTestMultipartReleaseFile(t, body, func(file map[string]any) { file["formatVersion"] = "v2" })
			})
		},
		"incomplete index": func(t *testing.T, head *storedObject) {
			editTestHeadBody(t, head, func(body map[string]any) {
				editTestMultipartReleaseFile(t, body, func(file map[string]any) {
					file["groups"] = map[string]any{"config": map[string]any{"partCount": 1, "compressedSize": 1, "sha256": strings.Repeat("0", 64)}}
				})
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, head := newTestMultipartHead(t, multipartTestRelease(t, 1))
			_, err := decodeMultipartState(head)
			require.NoError(t, err)

			corrupt(t, head)
			_, err = decodeMultipartState(head)
			require.ErrorIs(t, err, ErrReleaseUndecodable)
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

func TestMultipartHeadRoundTrip(t *testing.T) {
	rls := multipartTestRelease(t, 3)
	rls.Info.Description = "Upgrade complete"
	rls.Info.Annotations = map[string]string{"example.org/note": "kept"}
	rls.Labels = map[string]string{"team": "a"}
	state, head := newTestMultipartHead(t, rls)
	head.UID, head.ResourceVersion = "uid", "1"

	decoded, err := decodeMultipartState(head)
	require.NoError(t, err)
	assert.Equal(t, state, decoded)
	assert.Equal(t, multipartHeadRole, head.Labels[multipartRoleLabel])
	assert.Equal(t, "a", head.Labels["team"])
	assert.Equal(t, "kept", head.Annotations["example.org/note"])
	assert.NotContains(t, head.Labels, multipartPlaceholderLabel)

	stub, err := decodeStoredObject(head)
	require.NoError(t, err)
	assert.Equal(t, multipartManifest, stub.Manifest)
	assert.Equal(t, multipartMessage, stub.Info.Description)
	assert.Equal(t, multipartMessage, stub.Info.Notes)

	state.Info.Status, state.Info.Description = helmreleasecommon.StatusSuperseded, "Superseded by 4"
	head.Labels["external"] = "yes"
	updated, err := newMultipartStub(state, head, "")
	require.NoError(t, err)
	assert.Equal(t, "yes", updated.Labels["external"])
	assert.Equal(t, "kept", updated.Annotations["example.org/note"])
	decoded, err = decodeMultipartState(updated)
	require.NoError(t, err)
	assert.Equal(t, state, decoded)

	state.Info.Description = ""
	updated, err = newMultipartStub(state, head, "")
	require.NoError(t, err)
	stub, err = decodeStoredObject(updated)
	require.NoError(t, err)
	assert.NotContains(t, string(multipartTestReleaseFileData(t, stub)), `"description"`)

	decoded, err = decodeMultipartState(updated)
	require.NoError(t, err)
	assert.Empty(t, decoded.Info.Description)
}

func TestMultipartHeadStatusComesFromHelmInfo(t *testing.T) {
	created := multipartTestRelease(t, 1)
	created.Info.Description = "description"
	_, head := newTestMultipartHead(t, created)
	rls, err := decodeStoredObject(head)
	require.NoError(t, err)

	// Helm marks a superseded head through its own release info and status label.
	rls.Info.Status = helmreleasecommon.StatusSuperseded
	head.Body, err = encodeRelease(rls)
	require.NoError(t, err)

	head.Labels[storageLabelStatus] = rls.Info.Status.String()

	state, err := decodeMultipartState(head)
	require.NoError(t, err)
	assert.Equal(t, helmreleasecommon.StatusSuperseded, state.Info.Status)
	assert.Equal(t, "description", state.Info.Description)
}

func TestMultipartLargeDescriptionStaysInHead(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []kubeStorageKind{kubeStorageKindSecret, kubeStorageKindConfigMap} {
		t.Run(string(kind), func(t *testing.T) {
			s := newTestMultipartStorage(t, kind)
			rls := multipartTestRelease(t, 1)
			rls.Info.Description = strings.Repeat("Upgrade complete. ", multipartObjectLimit/18)
			require.NoError(t, createTestRevision(ctx, t, s.storage, multipartTestAccessor(t, rls)))
			data, err := s.storage.LoadRevision(ctx, Revision{Name: rls.Name, Namespace: testNamespace, Version: 1}, LoadRevisionOptions{})
			require.NoError(t, err)
			assert.Equal(t, rls.Info.Description, data.State.Description)
			head, err := s.backend.get(ctx, testNamespace, storageKey(rls.Name, 1))
			require.NoError(t, err)
			stub, err := decodeStoredObject(head)
			require.NoError(t, err)
			assert.Equal(t, multipartMessage, stub.Info.Description)

			var file struct {
				Description string `json:"description"`
			}
			require.NoError(t, json.Unmarshal(multipartTestReleaseFileData(t, stub), &file))
			assert.Equal(t, rls.Info.Description, file.Description)

			full, err := getTestRelease(ctx, s.storage, rls.Name, 1)
			require.NoError(t, err)
			assert.Equal(t, rls.Info.Description, full.Releaser().(*helmrelease.Release).Info.Description)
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

			var expectedRules, actualRules []spec.Patch
			if ordinary.Chart != nil {
				accessor, err := helmchart.NewAccessor(ordinary.Chart)
				require.NoError(t, err)
				patches, err := spec.CollectChartPatches(accessor)
				require.NoError(t, err)

				expectedRules = patches.Diff
			}

			for _, file := range data.Resources.Patches {
				patches, err := spec.ParseChartPatchesData(ctx, file.Data, file.ChartScope)
				require.NoError(t, err)

				actualRules = append(actualRules, patches.Diff...)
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

			full, err := getTestRelease(ctx, s.storage, revision.Name, revision.Version)
			require.NoError(t, err)

			if fixture != "nil chart" {
				assert.Empty(t, full.Chart().(*chartv2.Chart).Dependencies())
				assert.Empty(t, full.Chart().(*chartv2.Chart).WerfDataFiles)
			}
		})
	}
}

func TestMultipartPlaceholderIsNotPublishedHead(t *testing.T) {
	rls := multipartTestRelease(t, 2)
	state, head := newTestMultipartHead(t, rls)

	placeholder, err := newMultipartStub(state, head, "attempt")
	require.NoError(t, err)
	assert.Equal(t, "attempt", multipartPlaceholderAttempt(placeholder))
	assert.NotContains(t, placeholder.Labels, multipartRoleLabel)

	stub, err := decodeStoredObject(placeholder)
	require.NoError(t, err)
	assert.True(t, stub.Info.Status.IsPending())

	_, err = decodeMultipartState(placeholder)
	require.ErrorIs(t, err, ErrReleaseNotFound)

	placeholder.Body = []byte("not a release")
	_, err = decodeMultipartState(placeholder)
	require.ErrorIs(t, err, ErrReleaseNotFound)
}

func TestMultipartReleaseFileWireFormat(t *testing.T) {
	rls := multipartTestRelease(t, 3)
	rls.Info.Description = "Upgrade complete"
	state, head := newTestMultipartHead(t, rls)

	wire := func(t *testing.T, obj *storedObject) (map[string]any, map[string]json.RawMessage) {
		t.Helper()

		var body map[string]any
		require.NoError(t, decodeReleaseBody(obj.Body, &body))

		chart := body["chart"].(map[string]any)
		files, _ := chart["files"].([]any)
		require.Len(t, files, 1)
		entry := files[0].(map[string]any)
		assert.Equal(t, ".nelm/release.json", entry["name"])

		data, err := base64.StdEncoding.DecodeString(entry["data"].(string))
		require.NoError(t, err)

		var file map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(data, &file))

		return body, file
	}

	body, file := wire(t, head)
	assert.Equal(t, "This release uses Nelm multipart storage. Manage it with Nelm.", body["info"].(map[string]any)["description"])

	metadata := body["chart"].(map[string]any)["metadata"].(map[string]any)
	assert.NotContains(t, metadata, "annotations")
	assert.Equal(t, "chart", metadata["name"])
	assert.Equal(t, "1.2.3", metadata["version"])

	assert.ElementsMatch(t, []string{"formatVersion", "name", "namespace", "revision", "groups", "description"}, slices.Collect(maps.Keys(file)))
	assert.JSONEq(t, `"v1"`, string(file["formatVersion"]))
	assert.JSONEq(t, `"multipart"`, string(file["name"]))
	assert.JSONEq(t, `"`+testNamespace+`"`, string(file["namespace"]))
	assert.JSONEq(t, `3`, string(file["revision"]))
	assert.JSONEq(t, `"Upgrade complete"`, string(file["description"]))

	var groups map[string]map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(file["groups"], &groups))
	assert.ElementsMatch(t, []string{"resources", "config", "defaults", "archive"}, slices.Collect(maps.Keys(groups)))

	for name, group := range groups {
		assert.ElementsMatch(t, []string{"partCount", "compressedSize", "sha256"}, slices.Collect(maps.Keys(group)), name)
		assert.JSONEq(t, fmt.Sprint(state.Groups[name].PartCount), string(group["partCount"]), name)
		assert.JSONEq(t, fmt.Sprint(state.Groups[name].CompressedSize), string(group["compressedSize"]), name)
		assert.JSONEq(t, `"`+state.Groups[name].SHA256+`"`, string(group["sha256"]), name)
	}

	state.Info.Description = ""
	placeholder, err := newMultipartStub(state, head, "attempt")
	require.NoError(t, err)

	_, file = wire(t, placeholder)
	assert.ElementsMatch(t, []string{"formatVersion", "name", "namespace", "revision", "groups", "attempt"}, slices.Collect(maps.Keys(file)))
	assert.JSONEq(t, `"attempt"`, string(file["attempt"]))
}

func editTestMultipartHead(t *testing.T, head *storedObject, edit func(rls *helmrelease.Release)) {
	t.Helper()

	rls, err := decodeStoredObject(head)
	require.NoError(t, err)
	edit(rls)
	head.Body, err = encodeRelease(rls)
	require.NoError(t, err)
}

func newTestMultipartHead(t *testing.T, rls *helmrelease.Release) (*multipartState, *storedObject) {
	t.Helper()

	ordinary, err := newStoredObject(testNamespace, rls, storageLabelCreatedAt)
	require.NoError(t, err)
	write, err := newTestMultipartStorage(t, kubeStorageKindSecret).backend.prepareMultipart(rls, ordinary)
	require.NoError(t, err)

	return write.state, write.object
}
