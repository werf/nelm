package release

import (
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"

	"github.com/mitchellh/copystructure"

	kdutil "github.com/werf/kubedog/pkg/dyntracker/util"
	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	chartv2 "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

type revisionCache struct {
	stateObject *storedObject
	state       *multipartState
	head        *storedObject
	groups      map[string]cachedRevisionGroup
	ordinary    cachedOrdinaryRevision
}

func (s *releaseStorage) revisionCache(namespace, name string, version int, create bool) *kdutil.Concurrent[*revisionCache] {
	if s.revisionCaches == nil || s.namespace != namespace || s.snapshotRelease != name {
		return nil
	}

	var cache *kdutil.Concurrent[*revisionCache]
	s.revisionCaches.RWTransaction(func(caches map[int]*kdutil.Concurrent[*revisionCache]) {
		cache = caches[version]
		if cache == nil && create {
			cache = kdutil.NewConcurrent(&revisionCache{})
			caches[version] = cache
		}
	})

	return cache
}

func (s *releaseStorage) cachedRevisionMetadata(revision Revision) (*storedObject, *storedObject, bool) {
	var (
		head, state *storedObject
		readOnly    bool
	)
	if s.metadata != nil && s.snapshotRelease == revision.Name && s.namespace == revision.Namespace {
		s.metadata.RTransaction(func(metadata *historyMetadata) {
			readOnly = metadata.readOnly
			if metadata.loaded && metadata.readErr == nil {
				head, state = metadata.revisionObjects(revision.Namespace, revision.Version)
			}
		})
	}

	return head, state, readOnly
}

func cachedObjectMatches(observed, expected *storedObject) bool {
	return expected != nil && observed != nil && expected.UID != "" && expected.ResourceVersion != "" &&
		observed.Namespace == expected.Namespace && observed.Key == expected.Key && sameHistoryObject(observed, expected)
}

func (b *kubeStorageBackend) currentStateMetadata(ctx context.Context, expected *storedObject, cache *kdutil.Concurrent[*revisionCache]) (*storedObject, error) {
	var known bool
	cache.RTransaction(func(c *revisionCache) { known = c.stateObject != nil })

	if !known {
		return expected, nil
	}

	return b.getObjectMetadata(ctx, expected.Namespace, expected.Key)
}

func (b *kubeStorageBackend) loadLinkedMultipartState(ctx context.Context, head *storedObject, revision Revision, expected *storedObject, cache *kdutil.Concurrent[*revisionCache]) (*storedObject, *multipartState, error) {
	if cache == nil || expected == nil || head.deleting || !linkedMultipartHead(head, expected) {
		return b.linkedMultipartState(ctx, head, revision)
	}

	var (
		obj   *storedObject
		state *multipartState
	)

	err := cache.RWTransactionErr(func(c *revisionCache) error {
		if cachedObjectMatches(c.stateObject, expected) {
			obj, state = c.stateObject, c.state
			if state == nil {
				var err error

				state, err = decodeMultipartState(obj)
				if err != nil {
					return err
				}

				if obj.deleting || state.Deleting {
					revision.deletingObject = obj.Key
					return deletingRevisionError(revision)
				}

				obj = retainDecodedState(c, obj, state)
			}

			return nil
		}

		var err error

		obj, state, err = b.linkedMultipartState(ctx, head, revision)
		if err != nil {
			return err
		}

		if !cachedObjectMatches(obj, expected) {
			return fmt.Errorf("multipart state %q changed since the history was read; retry the command", expected.Key)
		}

		obj = retainDecodedState(c, obj, state)

		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("load state for revision %d: %w", revision.Version, err)
	}

	return obj, state, nil
}

func (b *kubeStorageBackend) knownMultipartHead(ctx context.Context, namespace, key string, expected *storedObject, cache *kdutil.Concurrent[*revisionCache]) (*storedObject, error) {
	if cache == nil || expected == nil {
		return b.get(ctx, namespace, key)
	}

	var head *storedObject

	err := cache.RWTransactionErr(func(c *revisionCache) error {
		if cachedObjectMatches(c.head, expected) {
			head = c.head
			return nil
		}

		var err error

		head, err = b.get(ctx, namespace, key)
		if err == nil && cachedObjectMatches(head, expected) {
			c.head = head
		}

		return err
	})
	if err != nil {
		return nil, fmt.Errorf("read Helm head %q: %w", key, err)
	}

	return head, nil
}

func mutableMultipartState(obj *storedObject, state *multipartState) (*storedObject, *multipartState) {
	copyObject, copyState := *obj, *state
	copyObject.Labels = maps.Clone(obj.Labels)

	return &copyObject, &copyState
}

func retainDecodedState(cache *revisionCache, obj *storedObject, state *multipartState) *storedObject {
	metadata := *obj
	metadata.Body = nil
	metadata.kubeMeta = obj.kubeMeta.DeepCopy()
	cache.stateObject, cache.state = &metadata, state

	return &metadata
}

func rememberMultipartWrite(cache *kdutil.Concurrent[*revisionCache], head, state *storedObject) {
	if cache != nil {
		cache.RWTransaction(func(c *revisionCache) {
			c.stateObject, c.state = state, nil

			c.ordinary = cachedOrdinaryRevision{}
			if head != nil && head.kubeMeta != nil {
				c.head = head
			}
		})
	}
}

func copyMultipartChartSummary(summary *ReleaseSummaryChart) *ReleaseSummaryChart {
	if summary == nil {
		return nil
	}

	copied := *summary

	return &copied
}

func (s *releaseStorage) forgetRevisionCache(namespace, name string, version int) {
	if s.revisionCaches != nil && s.namespace == namespace && s.snapshotRelease == name {
		s.revisionCaches.RWTransaction(func(caches map[int]*kdutil.Concurrent[*revisionCache]) {
			delete(caches, version)
		})
	}
}

type cachedRevisionGroup struct {
	uid        string
	descriptor multipartGroup
	data       *RevisionData
}

func (b *kubeStorageBackend) loadRevisionGroup(ctx context.Context, obj *storedObject, state *multipartState, name string, cache *kdutil.Concurrent[*revisionCache]) (*RevisionData, error) {
	if cache == nil || obj.UID == "" {
		return b.decodeRevisionGroup(ctx, obj, state, name)
	}

	var data *RevisionData

	descriptor := state.Groups[name]

	err := cache.RWTransactionErr(func(c *revisionCache) error {
		if entry := c.groups[name]; entry.uid == obj.UID && entry.descriptor == descriptor {
			data = entry.data
			return nil
		}

		var err error

		data, err = b.decodeRevisionGroup(ctx, obj, state, name)
		if err != nil {
			return err
		}

		if c.groups == nil {
			c.groups = make(map[string]cachedRevisionGroup)
		}

		c.groups[name] = cachedRevisionGroup{uid: obj.UID, descriptor: descriptor, data: data}

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("load group: %w", err)
	}

	return cloneRevisionData(data)
}

type cachedOrdinaryRevision struct {
	object *storedObject
	data   *helmrelease.Release
	digest string
}

func hasOrdinaryRevision(cache *kdutil.Concurrent[*revisionCache]) bool {
	if cache == nil {
		return false
	}

	var cached bool
	cache.RTransaction(func(c *revisionCache) { cached = c.ordinary.object != nil })

	return cached
}

func (s *releaseStorage) loadOrdinaryRevision(ctx context.Context, head *storedObject, cache *kdutil.Concurrent[*revisionCache]) (*storedObject, *helmrelease.Release, string, error) {
	load := func() (*helmrelease.Release, error) {
		if _, kubernetes := s.backend.(*kubeStorageBackend); kubernetes && head.kubeMeta == nil && head.Body == nil {
			expected := head

			var err error

			head, err = s.backend.get(ctx, head.Namespace, head.Key)
			if err != nil {
				return nil, err
			}

			if head.deleting {
				return nil, fmt.Errorf("%w: storage object %q", ErrRevisionDeleting, head.Key)
			}

			if !cachedObjectMatches(head, expected) {
				return nil, fmt.Errorf("release head %q changed while reading its body; retry the command", head.Key)
			}
		}

		return decodeStoredObject(head)
	}
	if cache == nil {
		rls, err := load()
		return head, rls, "", err
	}

	var (
		digest string
		rls    *helmrelease.Release
	)

	err := cache.RWTransactionErr(func(c *revisionCache) error {
		if cachedObjectMatches(c.ordinary.object, head) {
			head, rls, digest = c.ordinary.object, c.ordinary.data, c.ordinary.digest
			return nil
		}

		var err error

		rls, err = load()
		if err != nil {
			return err
		}

		if rls.Manifest == multipartManifest {
			return nil
		}

		c.ordinary = newCachedOrdinaryRevision(head, rls)
		head, digest = c.ordinary.object, c.ordinary.digest

		return nil
	})
	if err != nil {
		return nil, nil, "", fmt.Errorf("load ordinary release: %w", err)
	}

	return head, rls, digest, nil
}

func (s *releaseStorage) rememberOrdinaryCreate(obj *storedObject, rls *helmrelease.Release) error {
	cache := s.revisionCache(obj.Namespace, rls.Name, rls.Version, true)
	if cache == nil {
		return nil
	}

	source := *rls

	var chart *chartv2.Chart
	if rls.Chart != nil {
		var err error

		chart, err = cloneStoredChart(rls.Chart)
		if err != nil {
			return err
		}
	}

	source.Chart = nil
	if len(source.Config) == 0 {
		source.Config = nil
	}

	if len(source.Hooks) == 0 {
		source.Hooks = nil
	}

	if len(rls.Info.Resources) == 0 {
		info := *rls.Info
		info.Resources = nil
		source.Info = &info
	}

	cloned, err := copystructure.Copy(&source)
	if err != nil {
		return fmt.Errorf("copy stored release: %w", err)
	}

	stored := cloned.(*helmrelease.Release)

	stored.Chart = chart
	if stored.Namespace == "" {
		stored.Namespace = obj.Namespace
	}

	rememberOrdinaryWrite(cache, obj, stored)

	return nil
}

func newCachedOrdinaryRevision(obj *storedObject, rls *helmrelease.Release) cachedOrdinaryRevision {
	meta := *obj
	meta.Body = nil
	meta.kubeMeta = obj.kubeMeta.DeepCopy()

	return cachedOrdinaryRevision{object: &meta, data: rls, digest: fmt.Sprintf("%x", sha256.Sum256(obj.Body))}
}

func rememberOrdinaryWrite(cache *kdutil.Concurrent[*revisionCache], obj *storedObject, rls *helmrelease.Release) {
	rls.Labels = maps.Clone(obj.Labels)
	if obj.Annotations[storageAnnotationReleaseVersion] == storageAnnotationReleaseVersionV1 {
		rls.Info.Annotations = maps.Clone(obj.Annotations)
	}

	cached := newCachedOrdinaryRevision(obj, rls)
	cache.RWTransaction(func(c *revisionCache) { c.ordinary = cached })
}

func cloneRevisionData(data *RevisionData) (*RevisionData, error) {
	source := *data
	source.Archive = nil

	var patches []RevisionPatchFile
	if source.Resources != nil {
		resources := *source.Resources
		patches, resources.Patches = resources.Patches, nil
		source.Resources = &resources
	}

	cloned, err := copystructure.Copy(&source)
	if err != nil {
		return nil, fmt.Errorf("copy revision data: %w", err)
	}

	out := cloned.(*RevisionData)

	if data.Archive != nil {
		out.Archive, err = cloneStoredChart(data.Archive)
		if err != nil {
			return nil, err
		}
	}

	if patches != nil {
		out.Resources.Patches = slices.Clone(patches)
		for i := range out.Resources.Patches {
			out.Resources.Patches[i].Data = slices.Clone(patches[i].Data)
		}
	}

	return out, nil
}

func cloneStoredChart(chart *chartv2.Chart) (*chartv2.Chart, error) {
	source := *chart
	source.Schema, source.Templates, source.Files = nil, nil, nil
	source.Raw, source.RuntimeFiles, source.WerfDataFiles, source.ExtraValues, source.SecretsRuntimeData = nil, nil, nil, nil, nil

	cloned, err := copystructure.Copy(&source)
	if err != nil {
		return nil, fmt.Errorf("copy stored chart: %w", err)
	}

	stored := cloned.(*chartv2.Chart)
	stored.Schema = slices.Clone(chart.Schema)
	stored.Templates = cloneChartFiles(chart.Templates)
	stored.Files = cloneChartFiles(chart.Files)

	return stored, nil
}

func cloneChartFiles(files []*chartcommon.File) []*chartcommon.File {
	cloned := slices.Clone(files)
	for i, file := range files {
		if file != nil {
			value := *file
			value.Data = slices.Clone(file.Data)
			cloned[i] = &value
		}
	}

	return cloned
}
