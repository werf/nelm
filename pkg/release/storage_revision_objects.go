package release

import (
	"context"
	"fmt"
)

func (b *kubeStorageBackend) classifyRevisionHead(ctx context.Context, head *storedObject, revision Revision) (helmHeadDiagnostic, *multipartState, error) {
	var diagnostic helmHeadDiagnostic
	if err := decodeReleaseBody(head.Body, &diagnostic); err != nil {
		return diagnostic, nil, fmt.Errorf("%w: inspect release head %q: %w", ErrReleaseUndecodable, head.Key, err)
	}

	if diagnostic.MultipartManifest {
		state, err := decodeMultipartState(head)
		if err != nil {
			return diagnostic, nil, fmt.Errorf("decode multipart state: %w", err)
		}

		return diagnostic, state, nil
	}

	if err := b.checkOrdinaryHead(ctx, head, revision); err != nil {
		return diagnostic, nil, fmt.Errorf("check ordinary release head: %w", err)
	}

	return diagnostic, nil, nil
}

// loadHistoryState returns the head and its decoded multipart payload index, or a nil index for
// an ordinary revision. The head has no body when the result comes from the snapshot cache.
func (b *kubeStorageBackend) loadHistoryState(ctx context.Context, head *storedObject, revision Revision, snapshot *historyMetadata) (*storedObject, *multipartState, error) {
	if head.deleting {
		revision.deletingObject = head.Key

		return nil, nil, deletingRevisionError(revision)
	}

	entry := snapshot.entry(revision.Version)
	if entry != nil && cachedObjectMatches(head, entry.helmHead) {
		if entry.multipartState != nil {
			return entry.helmHead, entry.multipartState, nil
		}

		if entry.ordinaryObserved {
			return head, nil, nil
		}
	}

	if head.Body == nil {
		expected := head

		var err error

		head, err = b.get(ctx, revision.Namespace, expected.Key)
		if err != nil {
			return nil, nil, fmt.Errorf("get body of release head %q: %w", expected.Key, err)
		}

		if expected.UID != "" && !cachedObjectMatches(head, expected) {
			return nil, nil, fmt.Errorf("release head %q changed since the history was read; retry the command", expected.Key)
		}

		if head.deleting {
			revision.deletingObject = head.Key

			return nil, nil, deletingRevisionError(revision)
		}
	}

	_, state, err := b.classifyRevisionHead(ctx, head, revision)
	if err != nil {
		return nil, nil, fmt.Errorf("identify payload of release head %q: %w", head.Key, err)
	}

	if err := snapshot.observeHead(revision.Version, head, state); err != nil {
		return nil, nil, err
	}

	return head, state, nil
}

func cachedObjectMatches(observed, expected *storedObject) bool {
	return expected != nil && observed != nil && expected.UID != "" && expected.ResourceVersion != "" &&
		observed.Namespace == expected.Namespace && observed.Key == expected.Key && sameHistoryObject(observed, expected)
}

func copyMultipartChartSummary(summary *ReleaseSummaryChart) *ReleaseSummaryChart {
	if summary == nil {
		return nil
	}

	copied := *summary

	return &copied
}
