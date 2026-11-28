package release

import (
	"context"
	"fmt"
	"maps"

	"github.com/mitchellh/copystructure"

	kdutil "github.com/werf/kubedog/pkg/dyntracker/util"
)

type revisionCache struct {
	stateObject *storedObject
	state       *multipartState
	head        *storedObject
	groups      map[string]cachedRevisionGroup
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

func (s *releaseStorage) cachedRevisionMetadata(revision Revision) (*storedObject, *storedObject) {
	var head, state *storedObject
	if s.metadata != nil && s.snapshotRelease == revision.Name && s.namespace == revision.Namespace {
		s.metadata.RTransaction(func(metadata *historyMetadata) {
			if metadata.loaded && metadata.readErr == nil {
				head, state = metadata.revisionObjects(revision.Namespace, revision.Version)
			}
		})
	}

	return head, state
}

func cachedObjectMatches(observed, expected *storedObject) bool {
	return expected != nil && observed != nil && expected.UID != "" && expected.ResourceVersion != "" &&
		observed.Namespace == expected.Namespace && observed.Key == expected.Key && sameHistoryObject(observed, expected)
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

	cloned, err := copystructure.Copy(data)
	if err != nil {
		return nil, fmt.Errorf("copy group: %w", err)
	}

	return cloned.(*RevisionData), nil
}
