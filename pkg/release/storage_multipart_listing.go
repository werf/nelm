package release

import (
	"context"
	"fmt"

	"github.com/werf/nelm/v2/pkg/log"
)

type revisionHead struct {
	object   *storedObject
	revision Revision
}

func (s *ReleaseStorage) historySummary(ctx context.Context, body *storedObject, selected map[string]revisionHead) (RevisionSummary, bool, error) {
	if selected == nil {
		revision, ok, err := listedHeadRevision(ctx, body)
		if err != nil || !ok {
			return RevisionSummary{}, false, err
		}

		return s.revisionSummary(ctx, revision, body), true, nil
	}

	head, ok := selected[body.Key]
	if !ok {
		return RevisionSummary{}, false, nil
	}

	obj, rev := head.object, head.revision
	if (obj.UID != "" && body.UID != "" && obj.UID != body.UID) ||
		(obj.ResourceVersion != "" && body.ResourceVersion != "" && obj.ResourceVersion != body.ResourceVersion) {
		err := fmt.Errorf("storage object %q for release %s/%s revision %d changed since its metadata was read; retry reading", obj.Key, rev.Namespace, rev.Name, rev.Version)

		return RevisionSummary{Revision: rev, DecodeErr: err}, true, nil
	}

	return s.revisionSummary(ctx, rev, body), true, nil
}

func listedHeadRevision(ctx context.Context, head *storedObject) (Revision, bool, error) {
	revision, ok, err := revisionFromHead(head)
	if err != nil {
		if multipartMarked(head) {
			return Revision{}, false, fmt.Errorf("read multipart revision from %q: %w", head.Key, err)
		}

		log.Default.Error(ctx, "Skipped storage object: %s", err)

		return Revision{}, false, nil
	}

	return revision, ok, nil
}

func multipartMarked(head *storedObject) bool {
	_, reserved := head.Labels[multipartPlaceholderLabel]

	return reserved || head.Labels[multipartRoleLabel] != ""
}

// revisionFromHead reads revision metadata of a Helm head without its body. Only the role label
// together with the external release-version annotation confirms a multipart head: Helm copies
// labels, but not annotations, to the revisions it writes, so the label alone is ambiguous until
// the body is read.
func revisionFromHead(head *storedObject) (Revision, bool, error) {
	if _, placeholder := head.Labels[multipartPlaceholderLabel]; placeholder {
		if multipartPlaceholderAttempt(head) == "" {
			return Revision{}, false, fmt.Errorf("%w: malformed multipart reservation on %q", ErrReleaseUndecodable, head.Key)
		}

		return Revision{}, false, nil
	}

	revision, ok, err := revisionFromStoredObject(head)
	if err != nil {
		return revision, ok, fmt.Errorf("read revision metadata: %w", err)
	}

	if !ok {
		return revision, false, nil
	}

	switch role := head.Labels[multipartRoleLabel]; role {
	case "":
	case multipartHeadRole:
		revision.Multipart = head.Annotations[storageAnnotationReleaseVersion] == storageAnnotationReleaseVersionV1
	default:
		return revision, false, fmt.Errorf("%w: release head %q has unexpected storage role %q", ErrReleaseUndecodable, head.Key, role)
	}

	return revision, true, nil
}
