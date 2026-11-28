package release

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"

	apierrors "k8s.io/apimachinery/pkg/api/errors"

	"github.com/werf/logboek"
)

type historyMetadata struct {
	changes map[int]*storedObject
	name    string
	storage *releaseStorage
	objects []*storedObject
	orphans []*storedObject
}

type historyMetadataKey struct{}

type historyMetadataCall struct {
	metadata *historyMetadata
	used     bool
}

func (h *History) metadataContext(ctx context.Context) (context.Context, *historyMetadataCall) {
	if ctx == context.Background() {
		ctx = logboek.NewContext(ctx, logboek.DefaultLogger())
	}

	call := &historyMetadataCall{metadata: &h.metadata}

	return context.WithValue(ctx, historyMetadataKey{}, call), call
}

func (s *releaseStorage) historyMetadata(ctx context.Context, name string) *historyMetadata {
	call, _ := ctx.Value(historyMetadataKey{}).(*historyMetadataCall)
	if call == nil || call.metadata.name != name || call.metadata.storage != s {
		return nil
	}

	call.used = true

	return call.metadata
}

func (m *historyMetadata) revisionObjects(namespace string, version int) (*storedObject, *storedObject) {
	var head, state *storedObject

	key, stateKey := storageKey(m.name, version), multipartStateName(m.name, version)
	for _, obj := range m.objects {
		if obj.Namespace != namespace {
			continue
		}

		switch obj.Key {
		case key:
			head = obj
		case stateKey:
			state, head = obj, obj.head
		}

		if head != nil {
			break
		}
	}

	if state == nil {
		for _, obj := range m.orphans {
			if obj.Namespace == namespace && obj.Key == stateKey {
				state = obj
				break
			}
		}
	}

	return head, state
}

func (m *historyMetadata) recordRevision(version int, head, state *storedObject) {
	obj := historyObjectMetadata(head)
	if state != nil {
		state = historyObjectMetadata(state)
		state.head = obj
		obj = state
		m.removeOrphan(state)
	}

	if m.changes != nil {
		m.changes[version] = obj
	}

	for i, current := range m.objects {
		if current.Namespace == head.Namespace && (current.Key == head.Key || current.head != nil && current.head.Key == head.Key) {
			m.objects[i] = obj
			return
		}
	}

	m.objects = append(m.objects, obj)
}

func (m *historyMetadata) removeOrphan(obj *storedObject) {
	m.orphans = slices.DeleteFunc(m.orphans, func(orphan *storedObject) bool {
		return orphan.Namespace == obj.Namespace && orphan.Key == obj.Key && orphan.UID == obj.UID
	})
}

func (m *historyMetadata) deleteRevision(namespace string, version int) {
	if m.changes != nil {
		m.changes[version] = nil
	}

	head, state := m.revisionObjects(namespace, version)
	if state != nil {
		m.removeOrphan(state)
	}

	m.objects = slices.DeleteFunc(m.objects, func(obj *storedObject) bool { return obj == head || obj == state })
}

func historyObjectMetadata(obj *storedObject) *storedObject {
	metadata := *obj
	metadata.Body, metadata.kubeMeta, metadata.head = nil, nil, nil

	return &metadata
}

func (h *History) applyMetadata() error {
	defer clear(h.metadata.changes)

	for version, obj := range h.metadata.changes {
		i, found := slices.BinarySearchFunc(h.revisions, version, func(revision Revision, version int) int {
			return cmp.Compare(revision.Version, version)
		})
		if obj == nil {
			delete(h.ordinary, version)

			if found {
				h.revisions = slices.Delete(h.revisions, i, i+1)
			}

			continue
		}

		revision, valid, err := logicalObjectRevision(obj)
		if err != nil {
			return fmt.Errorf("apply release history change for revision %d: %w", version, err)
		}

		if !valid || revision.Version != version {
			return fmt.Errorf("stored object %q has an unexpected revision; expected %d", obj.Key, version)
		}

		if revision.Multipart {
			delete(h.ordinary, version)
		}

		if found {
			h.revisions[i] = revision
		} else {
			h.revisions = slices.Insert(h.revisions, i, revision)
		}
	}

	return nil
}

func sameHistoryObject(observed, expected *storedObject) bool {
	if observed == nil || expected == nil {
		return observed == expected
	}

	return observed.UID == expected.UID && observed.ResourceVersion == expected.ResourceVersion
}

func unresolvedHistoryWrite(err error) error {
	if errors.Is(err, ErrReleaseNotFound) || apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) || apierrors.IsInvalid(err) || apierrors.IsBadRequest(err) || apierrors.IsTooManyRequests(err) {
		return err
	}

	return fmt.Errorf("%w: %w", errUnconfirmedHistoryMutation, err)
}
