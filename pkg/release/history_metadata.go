package release

import (
	"errors"
	"fmt"
	"slices"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

type historyMetadata struct {
	name        string
	objects     []*storedObject
	orphans     []*storedObject
	loaded      bool
	readOnly    bool
	readErr     error
	mutationErr error
}

func (s *releaseStorage) withHistoryMetadata(name string, action func(*historyMetadata) error) error {
	if s.metadata == nil || s.snapshotRelease != name {
		return action(nil)
	}

	var err error
	s.metadata.RWTransaction(func(metadata *historyMetadata) {
		err = action(metadata)
	})

	return err
}

func (m *historyMetadata) recordUnconfirmedMutation(err error) {
	if m.readErr == nil && errors.Is(err, errUnconfirmedHistoryMutation) {
		m.readErr = err
		if m.mutationErr == nil {
			m.mutationErr = err
		}
	}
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

func (m *historyMetadata) recordRevision(head, state *storedObject) {
	obj := historyObjectMetadata(head)
	if state != nil {
		state = historyObjectMetadata(state)
		state.head = obj
		obj = state
		m.removeOrphan(state)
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
