package release

import (
	"context"
	"fmt"

	"github.com/werf/nelm/v2/pkg/log"
)

type revisionHead struct {
	metadata Metadata
	object   *storedObject
}

func listedHeadRevision(ctx context.Context, head *storedObject) (Metadata, bool, error) {
	revision, ok, err := revisionFromHead(head)
	if err != nil {
		if multipartMarked(head) {
			return Metadata{}, false, fmt.Errorf("read multipart revision from %q: %w", head.Key, err)
		}

		log.FromContext(ctx).Error(ctx, "Skipped storage object: %s", err)

		return Metadata{}, false, nil
	}

	return revision, ok, nil
}

func checkHeadIdentity(head revisionHead, body *storedObject) error {
	obj := head.object
	if (obj.UID != "" && body.UID != "" && obj.UID != body.UID) ||
		(obj.ResourceVersion != "" && body.ResourceVersion != "" && obj.ResourceVersion != body.ResourceVersion) {
		return fmt.Errorf("storage object %q for release %s/%s revision %d changed since its metadata was read; retry reading", obj.Key, head.metadata.Namespace, head.metadata.Name, head.metadata.Version)
	}

	return nil
}

func multipartMarked(head *storedObject) bool {
	_, reserved := head.Labels[multipartPlaceholderLabel]

	return reserved || head.Labels[multipartRoleLabel] != ""
}

// revisionFromHead reads revision metadata of a Helm head without its body. Only the role label
// together with the external release-version annotation confirms a multipart head: Helm copies
// labels, but not annotations, to the revisions it writes, so the label alone is ambiguous until
// the body is read.
func revisionFromHead(head *storedObject) (Metadata, bool, error) {
	if _, placeholder := head.Labels[multipartPlaceholderLabel]; placeholder {
		if multipartPlaceholderAttempt(head) == "" {
			return Metadata{}, false, fmt.Errorf("%w: malformed multipart reservation on %q", ErrReleaseUndecodable, head.Key)
		}

		return Metadata{}, false, nil
	}

	revision, ok, err := revisionFromStoredObject(head)
	if err != nil {
		return revision, ok, fmt.Errorf("read revision metadata: %w", err)
	}

	if !ok {
		return revision, false, nil
	}

	if role := head.Labels[multipartRoleLabel]; role != "" && role != multipartHeadRole {
		return revision, false, fmt.Errorf("%w: release head %q has unexpected storage role %q", ErrReleaseUndecodable, head.Key, role)
	}

	return revision, true, nil
}
