package release

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strconv"
)

type historyMetadata struct {
	name     string
	entries  []*historyEntry
	readOnly bool
	stale    bool
}

type historyEntry struct {
	version  int
	revision Revision

	helmHead       *storedObject
	multipartState *cachedMultipartState

	visible          bool
	hiddenByRecovery bool
	ordinaryObserved bool
}

func (e *historyEntry) hasLinkedMultipartState() bool {
	return e.helmHead != nil && e.multipartState != nil && linkedMultipartHead(e.helmHead, e.multipartState.object)
}

type cachedMultipartState struct {
	object          *storedObject
	decoded         *multipartState
	pinnedForRescue bool
}

func (m *historyMetadata) require(name string) error {
	if m == nil || m.entries == nil || m.name != name {
		return fmt.Errorf("loaded release history snapshot is required for release %q", name)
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
		if entry.visible && !entry.hiddenByRecovery {
			revision := entry.revision
			revision.Annotations = maps.Clone(revision.Annotations)
			revisions = append(revisions, revision)
		}
	}

	return revisions
}

func newHistoryMetadata(name string, objects []revisionObjects, orphans []*storedObject) (*historyMetadata, error) {
	m := &historyMetadata{name: name, entries: make([]*historyEntry, 0, len(objects)+len(orphans))}

	for _, obj := range objects {
		if err := m.recordRevision(obj.helmHead, obj.multipartState, nil); err != nil {
			return nil, fmt.Errorf("record revision from %q: %w", obj.primary().Key, err)
		}
	}

	for _, obj := range orphans {
		if err := m.recordState(obj, nil); err != nil {
			return nil, fmt.Errorf("record orphan state %q: %w", obj.Key, err)
		}
	}

	return m, nil
}

func (m *historyMetadata) objects() []revisionObjects {
	var objects []revisionObjects
	for _, entry := range m.entries {
		if !entry.visible || entry.helmHead == nil {
			continue
		}

		obj := revisionObjects{helmHead: entry.helmHead}
		if entry.hasLinkedMultipartState() {
			obj.multipartState = entry.multipartState.object
		}

		objects = append(objects, obj)
	}

	return objects
}

func (m *historyMetadata) orphans() []*storedObject {
	var orphans []*storedObject
	for _, entry := range m.entries {
		if entry.multipartState == nil || entry.hasLinkedMultipartState() {
			continue
		}

		if attempt := multipartPlaceholderAttempt(entry.helmHead); attempt != "" && attempt == entry.multipartState.object.Labels[multipartGenerationLabel] {
			continue
		}

		orphans = append(orphans, entry.multipartState.object)
	}

	return orphans
}

func (m *historyMetadata) pinRescue(source *storedObject) {
	for _, entry := range m.entries {
		if entry.multipartState != nil {
			entry.multipartState.pinnedForRescue = source != nil && source.UID == entry.multipartState.object.UID
		}
	}
}

func (m *historyMetadata) rescueRevision() (int, string) {
	for _, entry := range m.entries {
		if entry.multipartState != nil && entry.multipartState.pinnedForRescue {
			return entry.version, entry.multipartState.object.UID
		}
	}

	return 0, ""
}

func (m *historyMetadata) revisionObjects(namespace string, version int) (*storedObject, *storedObject) {
	entry := m.entry(version)
	if entry == nil {
		return nil, nil
	}

	if entry.helmHead != nil && entry.helmHead.Namespace != namespace || entry.multipartState != nil && entry.multipartState.object.Namespace != namespace {
		return nil, nil
	}

	if entry.multipartState != nil {
		return entry.helmHead, entry.multipartState.object
	}

	return entry.helmHead, nil
}

func (m *historyMetadata) recordState(obj *storedObject, decoded *multipartState) error {
	version, err := strconv.Atoi(obj.Labels[storageLabelVersion])
	if err != nil {
		return fmt.Errorf("parse revision of state %q: %w", obj.Key, err)
	}

	entry := m.ensureEntry(version)
	previous := entry.multipartState

	entry.multipartState = &cachedMultipartState{object: historyObjectMetadata(obj), decoded: decoded}
	if previous != nil && previous.object.UID == obj.UID {
		entry.multipartState.pinnedForRescue = previous.pinnedForRescue
		if decoded == nil && sameHistoryObject(previous.object, obj) {
			entry.multipartState.decoded = previous.decoded
		}
	}

	return nil
}

func (m *historyMetadata) recordRevision(head, state *storedObject, decoded *multipartState) error {
	revision, valid, err := revisionFromStoredObject(head)
	if err != nil {
		return fmt.Errorf("read revision from head %q: %w", head.Key, err)
	}

	if !valid || revision.Name != m.name {
		return nil
	}

	head = historyObjectMetadata(head)

	storedState := state
	if storedState == nil {
		_, storedState = m.revisionObjects(head.Namespace, revision.Version)
	}

	obj := revisionObjects{helmHead: head}
	if storedState != nil && linkedMultipartHead(head, storedState) {
		obj.multipartState = storedState
	}

	logical, visible, err := logicalObjectRevision(obj)
	if err != nil {
		return fmt.Errorf("read logical revision %d: %w", revision.Version, err)
	}

	if state != nil {
		if err := m.recordState(state, decoded); err != nil {
			return fmt.Errorf("record state for revision %d: %w", revision.Version, err)
		}
	}

	entry := m.ensureEntry(revision.Version)

	entry.helmHead, entry.revision, entry.visible = head, logical, visible

	return nil
}

func (m *historyMetadata) removeOrphan(version int, obj *storedObject) {
	i, found := m.index(version)
	if !found || m.entries[i].multipartState == nil || m.entries[i].multipartState.object.UID != obj.UID {
		return
	}

	m.entries[i].multipartState = nil
	if m.entries[i].helmHead == nil {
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

	metadata.Body = nil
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
