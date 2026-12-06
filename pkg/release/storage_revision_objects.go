package release

import (
	"context"
	"fmt"
	"maps"
)

func cachedObjectMatches(observed, expected *storedObject) bool {
	return expected != nil && observed != nil && expected.UID != "" && expected.ResourceVersion != "" &&
		observed.Namespace == expected.Namespace && observed.Key == expected.Key && sameHistoryObject(observed, expected)
}

func mutableMultipartState(obj *storedObject, state *multipartState) (*storedObject, *multipartState) {
	copyObject, copyState := *obj, *state
	copyObject.Labels = maps.Clone(obj.Labels)

	return &copyObject, &copyState
}

func copyMultipartChartSummary(summary *ReleaseSummaryChart) *ReleaseSummaryChart {
	if summary == nil {
		return nil
	}

	copied := *summary

	return &copied
}

func (b *kubeStorageBackend) loadHistoryState(ctx context.Context, head *storedObject, revision Revision, snapshot *historyMetadata) (*storedObject, *multipartState, error) {
	entry := snapshot.entry(revision.Version)
	if entry != nil && !snapshot.readOnly && entry.state != nil &&
		!head.deleting && cachedObjectMatches(head, entry.head) &&
		entry.state.object.head == entry.head && entry.state.decoded != nil {
		return entry.state.object, entry.state.decoded, nil
	}

	obj, state, err := b.linkedMultipartState(ctx, head, revision)
	if err != nil {
		return obj, state, fmt.Errorf("read multipart state linked to head %q: %w", head.Key, err)
	}

	if state == nil {
		return obj, nil, nil
	}

	if entry != nil && entry.state != nil && cachedObjectMatches(head, entry.head) && entry.state.object.UID != obj.UID {
		return nil, nil, fmt.Errorf("multipart state %q changed since the history was read; retry the command", obj.Key)
	}

	if snapshot != nil {
		if err := snapshot.recordRevision(head, obj); err != nil {
			return nil, nil, fmt.Errorf("record multipart revision: %w", err)
		}

		if !snapshot.readOnly {
			if err := snapshot.recordState(obj, state, false); err != nil {
				return nil, nil, fmt.Errorf("cache multipart state: %w", err)
			}
		}
	}

	return obj, state, nil
}
