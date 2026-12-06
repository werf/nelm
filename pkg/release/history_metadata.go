package release

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"

	"github.com/samber/lo"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

type historyMetadata struct {
	name            string
	entries         []*historyEntry
	readOnly        bool
	mutationChecked bool
}

type historyEntry struct {
	version                int
	head                   *storedObject
	state                  *historyState
	revision               Revision
	revisionErr            error
	visible                bool
	ignored                bool
	ordinaryObserved       bool
	ordinaryPayloadChanged bool
}

type historyState struct {
	object          *storedObject
	decoded         *multipartState
	pinnedForRescue bool
	unresolvedHead  bool
}

func (m *historyMetadata) require(name string) error {
	if m == nil || m.entries == nil || m.name != name {
		return fmt.Errorf("loaded release history snapshot is required for release %q", name)
	}

	return nil
}

func (m *historyMetadata) snapshotError() error {
	if entry, found := lo.Find(m.entries, func(entry *historyEntry) bool { return entry.revisionErr != nil }); found {
		return entry.revisionErr
	}

	return nil
}

func (m *historyMetadata) index(version int) (int, bool) {
	return slices.BinarySearchFunc(m.entries, version, func(entry *historyEntry, version int) int { return cmp.Compare(entry.version, version) })
}

func (m *historyMetadata) entry(version int) *historyEntry {
	if m == nil {
		return nil
	}

	if i, found := m.index(version); found {
		return m.entries[i]
	}

	return nil
}

func (m *historyMetadata) ensureEntry(version int) *historyEntry {
	i, found := m.index(version)
	if found {
		return m.entries[i]
	}

	entry := &historyEntry{version: version}
	m.entries = slices.Insert(m.entries, i, entry)

	return entry
}

func (m *historyMetadata) revisions() []Revision {
	var revisions []Revision
	for _, entry := range m.entries {
		if entry.visible && !entry.ignored {
			revision := entry.revision
			revision.Annotations = maps.Clone(revision.Annotations)
			revisions = append(revisions, revision)
		}
	}

	return revisions
}

func newHistoryMetadata(name string, objects, orphans []*storedObject) (*historyMetadata, error) {
	m := &historyMetadata{name: name, entries: make([]*historyEntry, 0, len(objects)+len(orphans))}

	for _, obj := range objects {
		head, state := obj.head, obj
		if head == nil {
			head, state = obj, nil
		}

		if err := m.recordRevision(head, state); err != nil {
			return nil, fmt.Errorf("record revision from %q: %w", obj.Key, err)
		}
	}

	for _, obj := range orphans {
		if err := m.recordState(obj, nil, false); err != nil {
			return nil, fmt.Errorf("record orphan state %q: %w", obj.Key, err)
		}
	}

	return m, nil
}

func (m *historyMetadata) objects() []*storedObject {
	var objects []*storedObject
	for _, entry := range m.entries {
		if !entry.visible || entry.head == nil {
			continue
		}

		obj := entry.head
		if entry.state != nil && entry.state.object.head == entry.head {
			obj = entry.state.object
		}

		objects = append(objects, obj)
	}

	return objects
}

func (m *historyMetadata) orphans() []*storedObject {
	var orphans []*storedObject
	for _, entry := range m.entries {
		if entry.state == nil || entry.state.object.head != nil || entry.state.unresolvedHead {
			continue
		}

		if attempt := multipartPlaceholderAttempt(entry.head); attempt != "" && attempt == entry.state.object.Labels[multipartGenerationLabel] {
			continue
		}

		orphans = append(orphans, entry.state.object)
	}

	return orphans
}

func (m *historyMetadata) pinRescue(source *storedObject) {
	for _, entry := range m.entries {
		if entry.state != nil {
			entry.state.pinnedForRescue = source != nil && source.UID == entry.state.object.UID
		}
	}
}

func (m *historyMetadata) rescueRevision() (int, string) {
	for _, entry := range m.entries {
		if entry.state != nil && entry.state.pinnedForRescue {
			return entry.version, entry.state.object.UID
		}
	}

	return 0, ""
}

func (m *historyMetadata) revisionObjects(namespace string, version int) (*storedObject, *storedObject) {
	entry := m.entry(version)
	if entry == nil {
		return nil, nil
	}

	if entry.head != nil && entry.head.Namespace != namespace || entry.state != nil && entry.state.object.Namespace != namespace {
		return nil, nil
	}

	if entry.state != nil {
		return entry.head, entry.state.object
	}

	return entry.head, nil
}

func (m *historyMetadata) recordState(obj *storedObject, decoded *multipartState, unresolvedHead bool) error {
	version, err := strconv.Atoi(obj.Labels[storageLabelVersion])
	if err != nil {
		return fmt.Errorf("parse revision of state %q: %w", obj.Key, err)
	}

	entry := m.ensureEntry(version)
	previous := entry.state

	entry.state = &historyState{object: historyObjectMetadata(obj), decoded: decoded, unresolvedHead: unresolvedHead}
	if previous != nil && previous.object.UID == obj.UID {
		entry.state.pinnedForRescue = previous.pinnedForRescue
		if decoded == nil && sameHistoryObject(previous.object, obj) {
			entry.state.decoded = previous.decoded
		}
	}

	if !unresolvedHead && entry.head != nil && linkedMultipartHead(entry.head, obj) {
		entry.state.object.head = entry.head
	}

	return nil
}

func (m *historyMetadata) recordRevision(head, state *storedObject) error {
	revision, valid, err := revisionFromStoredObject(head)
	if err != nil {
		return fmt.Errorf("read revision from head %q: %w", head.Key, err)
	}

	if !valid || revision.Name != m.name {
		return nil
	}

	if state != nil {
		if err := m.recordState(state, nil, false); err != nil {
			return fmt.Errorf("record state for revision %d: %w", revision.Version, err)
		}
	}

	entry := m.ensureEntry(revision.Version)
	entry.head = historyObjectMetadata(head)

	obj := entry.head
	if entry.state != nil {
		entry.state.object.head = nil
		if !entry.state.unresolvedHead && linkedMultipartHead(entry.head, entry.state.object) {
			entry.state.object.head = entry.head
			obj = entry.state.object
		}
	}

	entry.revision, entry.visible, entry.revisionErr = logicalObjectRevision(obj)

	return entry.revisionErr
}

func (m *historyMetadata) removeOrphan(version int, obj *storedObject) {
	i, found := m.index(version)
	if !found || m.entries[i].state == nil || m.entries[i].state.object.UID != obj.UID {
		return
	}

	m.entries[i].state = nil
	if m.entries[i].head == nil {
		m.entries = slices.Delete(m.entries, i, i+1)
	}
}

func (m *historyMetadata) deleteRevision(version int) {
	if i, found := m.index(version); found {
		m.entries = slices.Delete(m.entries, i, i+1)
	}
}

func historyObjectMetadata(obj *storedObject) *storedObject {
	metadata := *obj

	metadata.Body, metadata.head = nil, nil
	if metadata.kubeMeta != nil {
		meta := *metadata.kubeMeta
		meta.ManagedFields = nil
		metadata.kubeMeta = &meta
	}

	return &metadata
}

func sameHistoryObject(observed, expected *storedObject) bool {
	if observed == nil || expected == nil {
		return observed == expected
	}

	return observed.UID == expected.UID && observed.ResourceVersion == expected.ResourceVersion
}

func unresolvedHistoryWrite(err error) error {
	if errors.Is(err, ErrReleaseNotFound) || apierrors.IsConflict(err) || apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) || apierrors.IsInvalid(err) || apierrors.IsBadRequest(err) || apierrors.IsTooManyRequests(err) {
		return err
	}

	return fmt.Errorf("%w: %w", errUnconfirmedHistoryMutation, err)
}
