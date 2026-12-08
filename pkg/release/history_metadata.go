package release

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
)

type historyMetadata struct {
	name    string
	entries []*historyEntry
	stale   bool
}

type historyEntry struct {
	version  int
	revision Revision

	// helmHead holds metadata without the body.
	helmHead *storedObject
	// multipartState is set only from a verified multipart head with the UID and resourceVersion of helmHead.
	multipartState *multipartState

	visible          bool
	ordinaryObserved bool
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
		if entry.visible {
			revision := entry.revision
			revision.Annotations = maps.Clone(revision.Annotations)
			revisions = append(revisions, revision)
		}
	}

	return revisions
}

func newHistoryMetadata(name string, heads []*storedObject) (*historyMetadata, error) {
	m := &historyMetadata{name: name, entries: make([]*historyEntry, 0, len(heads))}

	for _, head := range heads {
		if err := m.recordRevision(head, nil); err != nil {
			return nil, fmt.Errorf("record revision from %q: %w", head.Key, err)
		}
	}

	return m, nil
}

func (m *historyMetadata) head(namespace string, version int) *storedObject {
	entry := m.entry(version)
	if entry == nil || entry.helmHead == nil || entry.helmHead.Namespace != namespace {
		return nil
	}

	return entry.helmHead
}

// recordRevision accepts decoded only for a head verified as a genuine multipart head.
func (m *historyMetadata) recordRevision(head *storedObject, decoded *multipartState) error {
	revision, valid, err := revisionFromStoredObject(head, false)
	if err != nil {
		return fmt.Errorf("read revision from head %q: %w", head.Key, err)
	}

	if !valid || revision.Name != m.name {
		return nil
	}

	classified, visible, err := revisionFromHead(head, true)
	if err != nil {
		return fmt.Errorf("classify revision %d: %w", revision.Version, err)
	}

	head = historyObjectMetadata(head)
	entry := m.ensureEntry(revision.Version)

	unchanged := cachedObjectMatches(head, entry.helmHead)
	if decoded == nil && unchanged {
		decoded = entry.multipartState
	}

	if decoded != nil {
		classified.Multipart = true
	} else if unchanged && entry.ordinaryObserved {
		classified.Multipart = false
	}

	entry.ordinaryObserved = unchanged && entry.ordinaryObserved && decoded == nil
	entry.helmHead, entry.revision, entry.visible, entry.multipartState = head, classified, visible, decoded

	return nil
}

// observeHead records the head read for a known revision after its body was classified. The state is
// nil for an ordinary head.
func (m *historyMetadata) observeHead(version int, head *storedObject, state *multipartState) error {
	if m.entry(version) == nil {
		return nil
	}

	if err := m.recordRevision(head, state); err != nil {
		m.stale = true

		return fmt.Errorf("record observed revision %d: %w", version, err)
	}

	if entry := m.entry(version); entry != nil {
		entry.ordinaryObserved = state == nil
		entry.revision.Multipart = state != nil
	}

	return nil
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
