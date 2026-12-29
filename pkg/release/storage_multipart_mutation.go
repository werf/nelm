package release

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
	"time"

	jsonpatch "github.com/evanphx/json-patch/v5"
	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/labels"

	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/log"
)

const multipartCleanupObjectLimit = 2 * kubeStoragePageSize

var errMultipartCleanupLimit = errors.New("multipart cleanup metadata limit exceeded")

type multipartCleanupInventory map[string][]*storedObject

// FinalizeUninstall removes the multipart placeholders of interrupted publications of the release.
// Parts whose head is gone are removed by the next creation of the release.
func (s *ReleaseStorage) FinalizeUninstall(ctx context.Context, name string) error {
	b, ok := s.backend.(*kubeStorageBackend)
	if !ok {
		return nil
	}

	namespace, err := s.requireNamespace()
	if err != nil {
		return fmt.Errorf("get namespace for uninstall cleanup: %w", err)
	}

	var placeholders []*storedObject

	selector := labels.Set{storageLabelOwner: storageOwner, storageLabelName: name}.AsSelector().String() + "," + multipartPlaceholderLabel
	if err := b.listMetadataPages(ctx, namespace, selector, func(head *storedObject) error {
		if multipartPlaceholderAttempt(head) != "" {
			placeholders = append(placeholders, head)
		}

		return nil
	}); err != nil {
		return fmt.Errorf("list multipart placeholders: %w", err)
	}

	for _, listed := range placeholders {
		head, err := b.get(ctx, namespace, listed.Key)
		if errors.Is(err, ErrReleaseNotFound) {
			continue
		}

		if err != nil {
			return fmt.Errorf("read multipart placeholder %q: %w", listed.Key, err)
		}

		if !sameHistoryObject(head, listed) || multipartPlaceholderAttempt(head) == "" {
			return fmt.Errorf("multipart placeholder %q changed; retry the command", listed.Key)
		}

		version, err := strconv.Atoi(head.Labels[storageLabelVersion])
		if err != nil {
			return fmt.Errorf("parse revision of multipart placeholder %q: %w", head.Key, err)
		}

		if err := b.deleteRevisionHead(ctx, head, name, version, nil); err != nil {
			return fmt.Errorf("remove multipart placeholder %q: %w", head.Key, err)
		}
	}

	return nil
}

// deleteOrdinaryRevision removes an ordinary head without reading its body. Parts of the revision
// can only be left by an interrupted promotion and are removed after the head.
func (b *kubeStorageBackend) deleteOrdinaryRevision(ctx context.Context, head *storedObject, name string, version int, inventory multipartCleanupInventory) error {
	if err := b.deleteMultipartObject(ctx, head); err != nil {
		return fmt.Errorf("delete revision head %q: %w", head.Key, err)
	}

	parts := inventory[strconv.Itoa(version)]
	if inventory == nil {
		var err error
		if parts, err = b.multipartMetadata(ctx, head.Namespace, name, version); err != nil {
			return fmt.Errorf("list leftover parts of revision %d: %w", version, err)
		}
	}

	leftovers := leftoverParts(parts)
	for _, part := range leftovers {
		if err := b.deleteMultipartObject(ctx, part); err != nil {
			return fmt.Errorf("delete leftover part %q: %w", part.Key, err)
		}
	}

	if len(leftovers) > 0 {
		log.FromContext(ctx).Debug(ctx, "Removed %d leftover parts of revision %d of release %q", len(leftovers), version, name)
	}

	return nil
}

// deleteRevision removes the Helm head of a revision together with its parts. A head the history
// lists as ordinary is deleted without reading its body. A nil inventory lists the parts of the revision.
func (b *kubeStorageBackend) deleteRevision(ctx context.Context, namespace, name string, version int, metadata *historyMetadata, inventory multipartCleanupInventory) error {
	if name == "" || version <= 0 {
		return errors.New("release name and positive revision are required")
	}

	if metadata != nil {
		if listed := metadata.head(namespace, version); listed != nil && ordinaryRevisionHead(listed) {
			head, err := b.getObjectMetadata(ctx, namespace, storageKey(name, version))
			if err != nil {
				return fmt.Errorf("read head metadata before deleting revision %d: %w", version, err)
			}

			if !sameHistoryObject(head, listed) {
				return fmt.Errorf("release %q revision %d changed since the history was read; retry the command", name, version)
			}

			return b.deleteOrdinaryRevision(ctx, head, name, version, inventory)
		}
	}

	head, err := b.get(ctx, namespace, storageKey(name, version))
	if err != nil {
		return fmt.Errorf("read head before deleting revision %d: %w", version, err)
	}

	if metadata != nil && !sameHistoryObject(head, metadata.head(namespace, version)) {
		return fmt.Errorf("release %q revision %d changed since the history was read; retry the command", name, version)
	}

	return b.deleteRevisionHead(ctx, head, name, version, inventory)
}

// deleteRevisionHead expects the head with its body. Everything is classified before the first
// deletion: only a valid ordinary head with any parts of its revision, a published multipart head
// or a placeholder of its own revision is removed, the latter two together with exactly the parts
// their group index names. The head goes first, and parts only once it is gone.
func (b *kubeStorageBackend) deleteRevisionHead(ctx context.Context, head *storedObject, name string, version int, inventory multipartCleanupInventory) error {
	namespace := head.Namespace

	groups, err := deletableRevisionGroups(head, name, version)
	if err != nil {
		return fmt.Errorf("check release head %q before deletion; preserving its data: %w", head.Key, err)
	}

	objects := inventory[strconv.Itoa(version)]
	if inventory == nil {
		objects, err = b.multipartMetadata(ctx, namespace, name, version)
		if err != nil {
			return fmt.Errorf("list multipart objects of revision %d: %w", version, err)
		}
	}

	own, foreign := splitMultipartParts(objects, namespace, name, version, groups)
	if len(groups) == 0 {
		own, foreign = leftoverParts(objects), nil
	}

	if len(foreign) > 0 {
		return fmt.Errorf("release %q revision %d has storage object %q that its head %q does not describe; preserving their data", name, version, foreign[0].Key, head.Key)
	}

	if err := b.deleteMultipartObject(ctx, head); err != nil {
		return fmt.Errorf("delete revision head %q: %w", head.Key, err)
	}

	if len(own) == 0 {
		return nil
	}

	if _, err := b.getObjectMetadata(ctx, namespace, head.Key); err == nil {
		return fmt.Errorf("deletion of release head %q is still pending; its parts are retained", head.Key)
	} else if !errors.Is(err, ErrReleaseNotFound) {
		return fmt.Errorf("confirm deletion of release head %q; its parts are retained: %w", head.Key, err)
	}

	for _, part := range own {
		if err := b.deleteMultipartObject(ctx, part); err != nil {
			return fmt.Errorf("delete revision part %q: %w", part.Key, err)
		}
	}

	if len(groups) == 0 {
		log.FromContext(ctx).Debug(ctx, "Removed %d leftover parts of revision %d of release %q", len(own), version, name)
	} else {
		log.FromContext(ctx).Debug(ctx, "Deleted multipart revision %d of release %q with %d parts", version, name, len(own))
	}

	return nil
}

func (b *kubeStorageBackend) multipartMetadata(ctx context.Context, namespace, name string, version int) ([]*storedObject, error) {
	selector := labels.Set{storageLabelOwner: multipartOwner, storageLabelName: name, storageLabelVersion: strconv.Itoa(version)}.AsSelector().String()

	var objects []*storedObject

	visit := func(obj *storedObject) error {
		objects = append(objects, obj)

		return nil
	}
	if err := b.listMetadataPages(ctx, namespace, selector, visit); err != nil {
		return nil, fmt.Errorf("list multipart object metadata: %w", err)
	}

	return objects, nil
}

func (b *kubeStorageBackend) snapshotCleanup(ctx context.Context, namespace, name string) (multipartCleanupInventory, error) {
	inventory := make(multipartCleanupInventory)
	selector := labels.Set{storageLabelOwner: multipartOwner, storageLabelName: name}.AsSelector().String()
	seen := 0

	err := b.listMetadataPages(ctx, namespace, selector, func(obj *storedObject) error {
		seen++
		if seen > multipartCleanupObjectLimit {
			return errMultipartCleanupLimit
		}

		obj.Annotations = nil
		version := obj.Labels[storageLabelVersion]
		inventory[version] = append(inventory[version], obj)

		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list multipart metadata for cleanup: %w", err)
	}

	return inventory, nil
}

func (b *kubeStorageBackend) updateMultipartRevisionState(ctx context.Context, head *storedObject, stored *multipartState, status helmreleasecommon.Status, deployedAt time.Time, metadata *historyMetadata) error {
	nextState := *stored

	nextState.Info.Status = status
	if !deployedAt.IsZero() {
		nextState.Info.FirstDeployed, nextState.Info.LastDeployed = deployedAt, deployedAt
	}

	next, err := newMultipartStub(&nextState, revisionHeadWithStatus(head, status.String()), "")
	if err != nil {
		return fmt.Errorf("build updated multipart head: %w", err)
	}

	next.kubeMeta, next.UID, next.ResourceVersion = head.kubeMeta, head.UID, head.ResourceVersion
	if err := b.writeMultipartObject(ctx, next, false); err != nil {
		return fmt.Errorf("update multipart head %q: %w", next.Key, err)
	}

	decoded, err := decodeMultipartState(next)
	if err != nil {
		return fmt.Errorf("release metadata was saved, but the stored head cannot be confirmed: %w", err)
	}

	if !maps.Equal(decoded.Groups, stored.Groups) {
		return fmt.Errorf("release metadata was saved, but the stored head %q changed its payload index", next.Key)
	}

	if err := metadata.recordRevision(next, decoded); err != nil {
		return fmt.Errorf("record updated multipart revision: %w", err)
	}

	log.FromContext(ctx).Debug(ctx, "Set status %q on multipart revision %d of release %q", status, stored.Revision, stored.Name)

	return nil
}

// updateRevisionHeadState sets deployment times to deployedAt unless it is zero.
func (s *ReleaseStorage) updateRevisionHeadState(ctx context.Context, entry *historyEntry, rel *Release, deployedAt time.Time, metadata *historyMetadata) error {
	if entry.metadata.Deleting {
		return deletingRevisionError(entry.metadata)
	}

	head := entry.helmHead
	if backend, ok := s.backend.(*kubeStorageBackend); ok && multipartMarked(head) {
		current, state, err := backend.loadHistoryState(ctx, head, entry.metadata, metadata)
		if err != nil {
			return fmt.Errorf("load multipart head: %w", err)
		}

		if state != nil {
			return backend.updateMultipartRevisionState(ctx, current, state, rel.Status(), deployedAt, metadata)
		}

		head = current
	}

	// The history lock is held, so the body is read through the snapshot directly.
	full, err := rel.fullAccessor(ctx, func(ctx context.Context, revision Metadata, opts LoadRevisionOptions) (*RevisionData, error) {
		return s.loadRevision(ctx, revision, metadata, opts)
	})
	if err != nil {
		return fmt.Errorf("get ordinary revision body: %w", err)
	}

	if !deployedAt.IsZero() {
		full.SetFirstDeployed(deployedAt)
		full.SetLastDeployed(deployedAt)
	}

	return s.updateOrdinaryRevisionState(ctx, head, full, metadata)
}

// deletableRevisionGroups returns the group index of a multipart head or placeholder, or an empty
// index for a decodable ordinary head. Any other head is an error.
func deletableRevisionGroups(head *storedObject, name string, version int) (map[string]multipartGroup, error) {
	r, valid, err := revisionFromStoredObject(head)
	if err != nil || !valid || head.Labels[storageLabelOwner] != storageOwner || r.Name != name || r.Version != version || head.Key != storageKey(name, version) {
		return nil, errors.New("invalid identity of release head")
	}

	if _, placeholder := head.Labels[multipartPlaceholderLabel]; placeholder {
		return multipartPlaceholderGroups(head)
	}

	rls, err := decodeStoredObject(head)
	if err != nil {
		return nil, fmt.Errorf("decode release head: %w", err)
	}

	if rls.Manifest == multipartManifest {
		state, err := multipartStateFromRelease(head, rls)
		if err != nil {
			return nil, fmt.Errorf("verify multipart head: %w", err)
		}

		return state.Groups, nil
	}

	if role := head.Labels[multipartRoleLabel]; (role != "" && role != multipartHeadRole) || rls.Name != name || rls.Version != version || rls.Namespace != head.Namespace {
		return nil, fmt.Errorf("%w: ordinary release head with inconsistent identity or multipart labels", ErrReleaseUndecodable)
	}

	return map[string]multipartGroup{}, nil
}

func leftoverParts(objects []*storedObject) []*storedObject {
	return lo.Filter(objects, func(obj *storedObject, _ int) bool {
		return obj.Labels[multipartRoleLabel] == "part"
	})
}

// multipartPlaceholderGroups returns the group index of a placeholder that reserves its own revision.
func multipartPlaceholderGroups(head *storedObject) (map[string]multipartGroup, error) {
	rls, err := decodeStoredObject(head)
	if err != nil {
		return nil, fmt.Errorf("decode multipart placeholder %q: %w", head.Key, err)
	}

	if rls.Chart == nil || rls.Chart.Metadata == nil {
		return nil, fmt.Errorf("%w: missing chart metadata in multipart placeholder %q", ErrReleaseUndecodable, head.Key)
	}

	file, err := readMultipartReleaseFile(rls.Chart.Files)
	if err != nil {
		return nil, fmt.Errorf("read metadata of placeholder %q: %w", head.Key, err)
	}

	if rls.Manifest != multipartManifest || file.Attempt == "" || multipartPlaceholderAttempt(head) != file.Attempt ||
		file.Namespace != head.Namespace || file.Name != rls.Name || file.Revision != rls.Version ||
		head.Key != storageKey(file.Name, file.Revision) || head.Labels[storageLabelName] != file.Name || head.Labels[multipartRoleLabel] != "" {
		return nil, fmt.Errorf("invalid multipart placeholder %q; preserving its data", head.Key)
	}

	return file.Groups, nil
}

func ordinaryReleaseForPromotion(obj *storedObject) (*helmrelease.Release, error) {
	var raw json.RawMessage
	if err := decodeReleaseBody(obj.Body, &raw); err != nil {
		return nil, fmt.Errorf("decode ordinary head: %w", err)
	}

	var rls helmrelease.Release

	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()

	if err := decoder.Decode(&rls); err != nil {
		return nil, fmt.Errorf("decode ordinary release: %w", err)
	}

	body, err := json.Marshal(&rls)
	if err != nil {
		return nil, fmt.Errorf("encode release before promotion: %w", err)
	}

	if rls.Info == nil || !jsonpatch.Equal(raw, body) {
		return nil, errors.New("cannot promote ordinary release to multipart without losing stored fields")
	}

	if rls.Namespace == "" {
		rls.Namespace = obj.Namespace
	}

	rls.Labels = obj.Labels
	if obj.Annotations[storageAnnotationReleaseVersion] == storageAnnotationReleaseVersionV1 {
		rls.Info.Annotations = obj.Annotations
	}

	return &rls, nil
}

func ordinaryRevisionHead(head *storedObject) bool {
	_, placeholder := head.Labels[multipartPlaceholderLabel]

	return !placeholder && head.Labels[multipartRoleLabel] == ""
}

func revisionHeadWithStatus(head *storedObject, status string) *storedObject {
	next := *head
	next.Labels = labels.Merge(head.Labels, labels.Set{
		storageLabelStatus:     status,
		storageLabelModifiedAt: strconv.FormatInt(time.Now().Unix(), 10),
	})

	return &next
}

// splitMultipartParts separates the parts named and labeled exactly as the group index of the
// revision describes from any other object.
func splitMultipartParts(objects []*storedObject, namespace, name string, version int, groups map[string]multipartGroup) (own, foreign []*storedObject) {
	identity := &multipartState{Name: name, Revision: version}
	revisionPrefix := fmt.Sprintf("nelm.release.v1.%s.v%d.", name, version)

	for _, obj := range objects {
		if _, marked := obj.Labels[multipartRoleLabel]; !marked && !strings.HasPrefix(obj.Key, revisionPrefix) {
			continue
		}

		group := obj.Labels[multipartGroupLabel]
		descriptor, found := groups[group]

		prefix := strings.TrimSuffix(multipartPartName(identity, group, 0), "0")
		suffix, prefixed := strings.CutPrefix(obj.Key, prefix)
		index, err := strconv.Atoi(suffix)

		if found && prefixed && err == nil && strconv.Itoa(index) == suffix && index >= 0 && index < descriptor.PartCount &&
			obj.Namespace == namespace &&
			obj.Labels[storageLabelOwner] == multipartOwner &&
			obj.Labels[storageLabelName] == name &&
			obj.Labels[storageLabelVersion] == strconv.Itoa(version) &&
			obj.Labels[multipartRoleLabel] == "part" {
			own = append(own, obj)
		} else {
			foreign = append(foreign, obj)
		}
	}

	return own, foreign
}
