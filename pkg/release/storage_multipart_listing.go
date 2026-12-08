package release

import (
	"context"
	"fmt"
	"maps"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/werf/nelm/v2/pkg/log"
)

var multipartPartKeyPattern = regexp.MustCompile(`^nelm\.release\.v1\..+\.v[1-9][0-9]*\.(resources|config|defaults|archive)\.part-(0|[1-9][0-9]*)$`)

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

// listHelmHeads returns the metadata of Helm heads. Multipart parts are not listed.
func (b *kubeStorageBackend) listHelmHeads(ctx context.Context, namespace, name string) ([]*storedObject, error) {
	selector, err := headListSelector(name)
	if err != nil {
		return nil, fmt.Errorf("build selector for revision metadata: %w", err)
	}

	var heads []*storedObject
	if err := b.listMetadataPages(ctx, namespace, selector, func(obj *storedObject) error {
		heads = append(heads, obj)

		return nil
	}); err != nil {
		return nil, fmt.Errorf("list revision metadata matching selector %q: %w", selector, err)
	}

	return heads, nil
}

func (s *ReleaseStorage) historySummary(ctx context.Context, body *storedObject, selected map[string]summaryHead) (RevisionSummary, bool, error) {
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

// objectRevisions skips malformed ordinary heads unless strict. Errors of heads with multipart
// markers are always returned, so that an unreadable multipart revision never yields its number.
func objectRevisions(ctx context.Context, heads []*storedObject, withAnnotations, strict bool) ([]Revision, error) {
	var revisions []Revision
	for _, head := range heads {
		revision, ok, err := revisionFromHead(head)
		if err != nil {
			if strict || multipartMarked(head) {
				return nil, fmt.Errorf("read revision from storage object %q: %w", head.Key, err)
			}

			log.Default.Error(ctx, "Skipped storage object: %s", err)

			continue
		}

		if !ok {
			continue
		}

		if !withAnnotations {
			revision.Annotations = nil
		}

		revisions = append(revisions, revision)
	}

	sort.Slice(revisions, func(i, j int) bool { return revisions[i].Version < revisions[j].Version })

	return revisions, nil
}

// revisionFromHead reads revision metadata of a Helm head without its body. Multipart is only
// a hint from the role label, since Helm copies labels to ordinary revisions.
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
		revision.Multipart = true
	default:
		return revision, false, fmt.Errorf("%w: release head %q has unexpected storage role %q", ErrReleaseUndecodable, head.Key, role)
	}

	return revision, true, nil
}

func multipartMarked(head *storedObject) bool {
	_, reserved := head.Labels[multipartPlaceholderLabel]

	return reserved || head.Labels[multipartRoleLabel] != ""
}

func headListSelector(name string) (string, error) {
	selector := storageLabelOwner + "=" + storageOwner
	if name != "" {
		if problems := validation.IsValidLabelValue(name); len(problems) > 0 {
			return "", fmt.Errorf("invalid release name %q: %v", name, problems)
		}

		selector += "," + storageLabelName + "=" + name
	}

	return selector, nil
}

// multipartPartRevision validates the identity of a multipart part. Any other Nelm-owned object,
// including a state object of the unsupported format, is rejected.
func multipartPartRevision(obj *storedObject) (Revision, error) {
	if obj.Labels[storageLabelOwner] != multipartOwner || obj.Labels[multipartRoleLabel] != "part" || !multipartPartKeyPattern.MatchString(obj.Key) {
		return Revision{}, fmt.Errorf("%w: unrecognized multipart object %q; preserving its data", ErrReleaseUndecodable, obj.Key)
	}

	name := obj.Labels[storageLabelName]

	version, err := strconv.Atoi(obj.Labels[storageLabelVersion])
	if err != nil || name == "" || version <= 0 || obj.Labels[storageLabelVersion] != strconv.Itoa(version) {
		return Revision{}, fmt.Errorf("%w: invalid multipart object identity %q", ErrReleaseUndecodable, obj.Key)
	}

	group := obj.Labels[multipartGroupLabel]
	state := &multipartState{Name: name, Revision: version}

	indexStart := strings.LastIndex(obj.Key, ".part-")

	index, err := strconv.Atoi(obj.Key[indexStart+len(".part-"):])
	if err != nil || !lo.Contains(multipartGroups, group) || obj.Key != multipartPartName(state, group, index) {
		return Revision{}, fmt.Errorf("%w: unrecognized multipart object %q; preserving its data", ErrReleaseUndecodable, obj.Key)
	}

	return Revision{
		Name:        name,
		Namespace:   obj.Namespace,
		Version:     version,
		Status:      obj.Labels[storageLabelStatus],
		Annotations: maps.Clone(obj.Annotations),
		Multipart:   true,
		Deleting:    obj.deleting,
	}, nil
}
