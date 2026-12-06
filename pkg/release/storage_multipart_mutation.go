package release

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"time"

	"k8s.io/apimachinery/pkg/labels"

	v2release "github.com/werf/nelm/v2/pkg/helm/intern/release/v2"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

type updateRevisionStateOptions struct {
	DeployedAt time.Time
	// FullRelease is the complete ordinary payload, not a read projection.
	FullRelease helmrel.Accessor
	// Release supplies the desired lifecycle fields. The stored revision supplies the payload.
	Release helmrel.Accessor

	readLive bool
}

type revisionMetadataUpdate struct {
	full     helmrel.Accessor
	labels   map[string]string
	readLive bool
	state    *RevisionState
}

func (s *ReleaseStorage) updateRevisionState(ctx context.Context, revision Revision, state RevisionState, metadata *historyMetadata, opts updateRevisionStateOptions) error {
	if err := metadata.require(revision.Name); err != nil {
		return fmt.Errorf("check history before updating revision: %w", err)
	}

	if opts.Release != nil {
		if opts.Release.Name() != revision.Name || opts.Release.Namespace() != revision.Namespace || opts.Release.Version() != revision.Version {
			return errors.New("release identity differs from selected revision")
		}

		var info *helmrelease.Info
		switch r := opts.Release.Releaser().(type) {
		case *helmrelease.Release:
			info = r.Info
		case *v2release.Release:
			info = (*helmrelease.Info)(r.Info)
		}

		if info == nil {
			return errors.New("release info is required for state update")
		}

		state = revisionStateFromInfo(info)
	}

	if !opts.DeployedAt.IsZero() {
		state.FirstDeployed, state.LastDeployed = opts.DeployedAt, opts.DeployedAt
	}

	update := revisionMetadataUpdate{full: opts.FullRelease, readLive: opts.readLive, state: &state}
	if err := s.updateRevisionMetadata(ctx, revision, update, metadata); err != nil {
		return fmt.Errorf("update metadata for revision %d: %w", revision.Version, err)
	}

	entry := metadata.entry(revision.Version)
	if entry == nil {
		return fmt.Errorf("updated revision %d is missing from release history", revision.Version)
	}

	if entry.revisionErr != nil {
		return fmt.Errorf("read updated revision %d: %w", revision.Version, entry.revisionErr)
	}

	stored := entry.revision
	if !entry.visible || stored.Deleting || stored.Status != state.Status.String() {
		return fmt.Errorf("updated revision %d of release %q was not stored as a readable %s revision", revision.Version, revision.Name, state.Status)
	}

	return nil
}

func (s *ReleaseStorage) FinalizeUninstall(ctx context.Context, name string) error {
	b, ok := s.backend.(*kubeStorageBackend)
	if !ok {
		return nil
	}

	namespace, err := s.requireNamespace()
	if err != nil {
		return fmt.Errorf("get namespace for uninstall cleanup: %w", err)
	}

	selector := labels.Set{storageLabelOwner: storageOwner, storageLabelName: name}.AsSelector().String() + "," + multipartPlaceholderLabel
	if err := b.listMetadataPages(ctx, namespace, selector, func(head *storedObject) error {
		if multipartPlaceholderAttempt(head) == "" {
			return nil
		}

		return b.discardMultipartPlaceholder(ctx, head)
	}); err != nil {
		return fmt.Errorf("clean multipart placeholders: %w", err)
	}

	objects, err := b.multipartMetadata(ctx, namespace, name, 0)
	if err != nil {
		return fmt.Errorf("list multipart objects of release %q: %w", name, err)
	}

	inventory := multipartCleanupInventory{}
	versions := map[int]bool{}

	for _, obj := range objects {
		revision, _, err := multipartObjectRevision(obj)
		if err != nil {
			return fmt.Errorf("identify multipart object %q for cleanup: %w", obj.Key, err)
		}

		if revision.Name == name && revision.Version > 0 {
			versions[revision.Version] = true
			inventory[strconv.Itoa(revision.Version)] = append(inventory[strconv.Itoa(revision.Version)], obj)
		}
	}

	for version := range versions {
		if err := b.deleteRevision(ctx, namespace, name, version, true, nil, inventory); err != nil {
			return fmt.Errorf("remove remaining objects of revision %d: %w", version, err)
		}
	}

	return nil
}

const multipartCleanupObjectLimit = 2 * kubeStoragePageSize

var errMultipartCleanupLimit = errors.New("multipart cleanup metadata limit exceeded")

type multipartCleanupInventory map[string][]*storedObject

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

func (b *kubeStorageBackend) cleanupRevisionObjects(ctx context.Context, namespace, name string, version int, inventory multipartCleanupInventory) (*storedObject, []*storedObject, error) {
	var objects []*storedObject
	if inventory != nil {
		objects = inventory[strconv.Itoa(version)]
	} else {
		var err error

		objects, err = b.multipartMetadata(ctx, namespace, name, version)
		if err != nil {
			return nil, nil, fmt.Errorf("list multipart objects of revision %d: %w", version, err)
		}
	}

	var (
		state *storedObject
		parts []*storedObject
	)
	for _, obj := range objects {
		r, isState, err := multipartObjectRevision(obj)
		if err != nil {
			return nil, nil, fmt.Errorf("identify multipart object %q for revision cleanup: %w", obj.Key, err)
		}

		if r.Name != name || r.Version != version || obj.Namespace != namespace {
			continue
		}

		if isState {
			state = obj
		} else {
			parts = append(parts, obj)
		}
	}

	return state, parts, nil
}

func (b *kubeStorageBackend) deleteRevision(ctx context.Context, namespace, name string, version int, headlessOnly bool, metadata *historyMetadata, inventory multipartCleanupInventory) error {
	if name == "" || version <= 0 {
		return errors.New("release name and positive revision are required")
	}

	var head, expectedState *storedObject
	if metadata != nil {
		head, expectedState = metadata.revisionObjects(namespace, version)
	}

	if head == nil {
		var err error

		head, err = b.getObjectMetadata(ctx, namespace, storageKey(name, version))
		if err != nil && !errors.Is(err, ErrReleaseNotFound) {
			return fmt.Errorf("read head before deleting revision %d: %w", version, err)
		}

		if metadata != nil && head != nil {
			return fmt.Errorf("release %q revision %d gained a head since the history was read; retry the command", name, version)
		}
	}

	if head != nil {
		if headlessOnly {
			return fmt.Errorf("release %q revision %d still has a head after uninstall", name, version)
		}

		r, ok, err := revisionFromStoredObject(head)
		if err != nil || !ok || head.Labels[storageLabelOwner] != storageOwner || r.Name != name || r.Version != version || head.Namespace != namespace {
			return fmt.Errorf("invalid identity of release head %q", head.Key)
		}
	}

	state, parts, err := b.cleanupRevisionObjects(ctx, namespace, name, version, inventory)
	if err != nil {
		return fmt.Errorf("collect objects for deletion: %w", err)
	}

	if metadata != nil && !sameHistoryObject(state, expectedState) {
		return fmt.Errorf("state of release %q revision %d changed since the history was read; retry the command", name, version)
	}

	if head == nil && state == nil && len(parts) == 0 {
		return ErrReleaseNotFound
	}

	if head != nil {
		if err := b.deleteMultipartObject(ctx, head); err != nil {
			return fmt.Errorf("delete revision head %q: %w", head.Key, err)
		}

		if metadata != nil {
			metadata.deleteRevision(version)

			if state != nil {
				if err := metadata.recordState(state, nil, false); err != nil {
					return fmt.Errorf("%w: record state after deleting revision head: %w", errUnconfirmedHistoryMutation, err)
				}
			}
		}
	}

	for _, obj := range parts {
		if err := b.deleteMultipartObject(ctx, obj); err != nil {
			return fmt.Errorf("delete revision part %q: %w", obj.Key, err)
		}
	}

	if state != nil {
		return b.deleteMultipartObject(ctx, state)
	}

	return nil
}

func (b *kubeStorageBackend) multipartMetadata(ctx context.Context, namespace, name string, version int) ([]*storedObject, error) {
	set := labels.Set{storageLabelOwner: multipartOwner, storageLabelName: name}
	if version > 0 {
		set[storageLabelVersion] = strconv.Itoa(version)
	}

	selector := set.AsSelector().String()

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

func (b *kubeStorageBackend) removeOrphanStates(ctx context.Context, metadata *historyMetadata, pinnedUID string, inventory multipartCleanupInventory) error {
	for _, obj := range metadata.orphans() {
		if obj.UID == pinnedUID {
			continue
		}

		revision, _, err := multipartObjectRevision(obj)
		if err != nil {
			return fmt.Errorf("identify orphan state %q: %w", obj.Key, err)
		}

		key := storageKey(revision.Name, revision.Version)

		head, _ := metadata.revisionObjects(obj.Namespace, revision.Version)

		current, err := b.getObjectMetadata(ctx, obj.Namespace, key)
		if err != nil && !errors.Is(err, ErrReleaseNotFound) {
			return fmt.Errorf("check release head before orphan cleanup: %w", err)
		}

		if !sameHistoryObject(current, head) {
			return fmt.Errorf("head %q changed since the history was read; retry the command", key)
		}

		if head != nil {
			current, err = b.fencePromotion(ctx, head, obj)
			if err != nil {
				return fmt.Errorf("fence promotion before orphan cleanup: %w", err)
			}

			if err := metadata.recordRevision(current, nil); err != nil {
				return fmt.Errorf("%w: record fenced revision: %w", errUnconfirmedHistoryMutation, err)
			}
		}

		parts, err := b.snapshotMultipartParts(ctx, obj.Namespace, revision.Name, revision.Version, obj, inventory)
		if err != nil {
			return fmt.Errorf("list parts of orphan state %q: %w", obj.Key, err)
		}

		for _, part := range parts {
			if err := b.deleteMultipartObject(ctx, part); err != nil {
				return fmt.Errorf("delete orphan part %q: %w", part.Key, err)
			}
		}

		if err := b.deleteMultipartObject(ctx, obj); err != nil {
			return fmt.Errorf("delete orphan state %q: %w", obj.Key, err)
		}

		metadata.removeOrphan(revision.Version, obj)
		delete(inventory, strconv.Itoa(revision.Version))
	}

	return nil
}

func (b *kubeStorageBackend) snapshotMultipartParts(ctx context.Context, namespace, name string, version int, state *storedObject, inventory multipartCleanupInventory) ([]*storedObject, error) {
	listedState, parts, err := b.cleanupRevisionObjects(ctx, namespace, name, version, inventory)
	if err != nil {
		return nil, fmt.Errorf("collect parts for release %q revision %d: %w", name, version, err)
	}

	if state != nil && !sameHistoryObject(listedState, state) {
		return nil, fmt.Errorf("multipart state %q changed since the history was read; retry the command", state.Key)
	}

	return parts, nil
}

func (s *ReleaseStorage) updateRevisionMetadata(ctx context.Context, revision Revision, update revisionMetadataUpdate, metadata *historyMetadata) error {
	if revision.Name == "" || revision.Namespace == "" || revision.Version <= 0 {
		return errors.New("release name, namespace and a positive revision are required")
	}

	namespace, err := s.requireNamespace()
	if err != nil {
		return fmt.Errorf("get namespace for revision metadata update: %w", err)
	}

	if revision.Namespace != namespace {
		return fmt.Errorf("release namespace %q differs from storage namespace %q", revision.Namespace, namespace)
	}

	if metadata != nil && metadata.name != revision.Name {
		return errors.New("release name differs from history")
	}

	snapshot := metadata
	if update.readLive {
		snapshot = nil
	}

	var (
		head *storedObject
		full helmrel.Accessor
	)

	backend, kubernetes := s.backend.(*kubeStorageBackend)
	if entry := snapshot.entry(revision.Version); kubernetes && entry != nil && entry.head != nil {
		switch {
		case update.full != nil && entry.ordinaryObserved && !entry.ordinaryPayloadChanged && !entry.revision.Multipart:
			head, full = entry.head, update.full
		case entry.state != nil && entry.state.decoded != nil && entry.state.object.head == entry.head:
			head = entry.head
		}
	}

	key := storageKey(revision.Name, revision.Version)
	if head == nil && (kubernetes || update.state != nil) {
		head, err = s.backend.get(ctx, namespace, key)
		if err != nil {
			return fmt.Errorf("get release object %q (namespace: %q): %w", key, namespace, err)
		}
	}

	if kubernetes {
		if multipartPlaceholderAttempt(head) != "" {
			return ErrReleaseNotFound
		}

		obj, stored, err := backend.loadHistoryState(ctx, head, revision, snapshot)
		if err != nil {
			return fmt.Errorf("read state before updating revision metadata: %w", err)
		}

		if stored != nil {
			return backend.updateMultipartRevisionMetadata(ctx, head, obj, stored, update, metadata)
		}
	}

	if update.state != nil {
		return s.updateOrdinaryRevisionState(ctx, revision, head, *update.state, full, metadata)
	}

	if err := s.backend.updateLabels(ctx, namespace, key, withoutSystemLabels(update.labels)); err != nil {
		return fmt.Errorf("update labels of release object %q: %w", key, err)
	}

	return nil
}

func (b *kubeStorageBackend) updateMultipartRevisionMetadata(ctx context.Context, head, obj *storedObject, stored *multipartState, update revisionMetadataUpdate, metadata *historyMetadata) error {
	if err := validateMultipartUserLabels(update.labels); err != nil {
		return fmt.Errorf("validate multipart label update: %w", err)
	}

	obj, stored = mutableMultipartState(obj, stored)
	if update.state != nil {
		stored.Info = *update.state
	}

	maps.Copy(obj.Labels, withoutSystemLabels(update.labels))

	if err := b.validateMultipartProjection(stored, obj); err != nil {
		return fmt.Errorf("validate updated Helm projection: %w", err)
	}

	next, err := b.changeMultipartState(ctx, obj, stored)
	if err != nil {
		return unresolvedHistoryWrite(err)
	}

	if metadata != nil {
		if err := metadata.recordState(next, stored, true); err != nil {
			return fmt.Errorf("%w: record updated multipart state: %w", errUnconfirmedHistoryMutation, err)
		}
	}

	newHead, err := b.syncMultipartStub(ctx, stored, next, head)
	if err != nil {
		return fmt.Errorf("%w: release metadata was saved, but its Helm projection is incomplete: %w", errUnconfirmedHistoryMutation, err)
	}

	if metadata != nil {
		if err := metadata.recordRevision(newHead, next); err != nil {
			return fmt.Errorf("%w: record updated multipart revision: %w", errUnconfirmedHistoryMutation, err)
		}
	}

	return nil
}

func (s *ReleaseStorage) updateOrdinaryRevisionState(ctx context.Context, revision Revision, head *storedObject, state RevisionState, full helmrel.Accessor, metadata *historyMetadata) error {
	if full == nil && head.Body == nil {
		stored, err := s.backend.get(ctx, revision.Namespace, head.Key)
		if err != nil {
			return fmt.Errorf("get body of release object %q (namespace: %q): %w", head.Key, revision.Namespace, err)
		}

		if stored.deleting || stored.Labels[multipartStateUIDLabel] != "" {
			return fmt.Errorf("release head %q changed while reading its body; retry the command", head.Key)
		}

		head = stored
	}

	rls, err := ordinaryReleaseForStateUpdate(revision, head, full)
	if err != nil {
		return fmt.Errorf("prepare ordinary release for state update: %w", err)
	}

	if rls.Manifest == multipartManifest {
		origin, err := multipartStubOrigin(rls)
		if err != nil {
			return fmt.Errorf("inspect multipart stub before state update: %w", err)
		}

		if origin.Name != revision.Name || origin.Namespace != revision.Namespace || origin.Revision != revision.Version {
			return fmt.Errorf("%w: revision %d of release %q is a copied Helm multipart stub", ErrRevisionUnpublished, revision.Version, revision.Name)
		}

		return fmt.Errorf("%w: multipart state for release %q revision %d is unavailable", ErrReleaseUndecodable, revision.Name, revision.Version)
	}

	rls.Info.Status = state.Status
	rls.Info.FirstDeployed = state.FirstDeployed
	rls.Info.LastDeployed = state.LastDeployed
	rls.Info.Deleted = state.Deleted
	rls.Info.Description = state.Description

	next := *head

	next.Labels, next.Annotations = maps.Clone(head.Labels), maps.Clone(head.Annotations)
	if next.Labels == nil {
		next.Labels = map[string]string{}
	}

	next.Labels[storageLabelStatus] = rls.Info.Status.String()
	next.Labels[storageLabelModifiedAt] = strconv.FormatInt(time.Now().Unix(), 10)

	next.Body, err = encodeRelease(rls)
	if err != nil {
		return fmt.Errorf("encode release metadata: %w", err)
	}

	return s.updateOrdinaryRelease(ctx, rls, &next, head, metadata)
}

func ordinaryReleaseForStateUpdate(revision Revision, head *storedObject, fullRelease helmrel.Accessor) (*helmrelease.Release, error) {
	if fullRelease == nil {
		rls, err := decodeStoredObject(head)
		if err != nil {
			return nil, fmt.Errorf("decode stored release for state update: %w", err)
		}

		return rls, nil
	}

	if fullRelease.Name() != revision.Name || fullRelease.Namespace() != revision.Namespace || fullRelease.Version() != revision.Version {
		return nil, errors.New("full release identity differs from selected revision")
	}

	full, err := ReleaserToV1Release(fullRelease.Releaser())
	if err != nil {
		return nil, fmt.Errorf("convert supplied release for state update: %w", err)
	}

	if full.Info == nil {
		return nil, errors.New("full release info is required for state update")
	}

	copied, info := *full, *full.Info
	copied.Info = &info

	copied.Labels = maps.Clone(head.Labels)
	if head.Annotations[storageAnnotationReleaseVersion] == storageAnnotationReleaseVersionV1 {
		info.Annotations = maps.Clone(head.Annotations)
	}

	return &copied, nil
}

func (b *kubeStorageBackend) validateMultipartProjection(state *multipartState, obj *storedObject) error {
	stub, err := newMultipartStub(state, obj, "")
	if err != nil {
		return fmt.Errorf("build Helm projection for validation: %w", err)
	}

	return b.validateMultipartObject(stub)
}

func (b *kubeStorageBackend) readMultipartPlaceholder(ctx context.Context, expected *storedObject) (multipartOrigin, error) {
	head, err := b.get(ctx, expected.Namespace, expected.Key)
	if err != nil {
		return multipartOrigin{}, fmt.Errorf("get multipart placeholder %q: %w", expected.Key, err)
	}

	if !sameHistoryObject(head, expected) {
		return multipartOrigin{}, fmt.Errorf("multipart placeholder %q changed; retry the command", head.Key)
	}

	rel, err := decodeStoredObject(head)
	if err != nil {
		return multipartOrigin{}, fmt.Errorf("decode multipart placeholder %q: %w", head.Key, err)
	}

	origin, err := multipartStubOrigin(rel)
	if err != nil {
		return multipartOrigin{}, fmt.Errorf("read origin of placeholder %q: %w", head.Key, err)
	}

	if origin.Attempt == "" || origin.Namespace != head.Namespace || origin.Name != head.Labels[storageLabelName] ||
		head.Key != storageKey(origin.Name, origin.Revision) || multipartPlaceholderAttempt(head) != origin.Attempt {
		return multipartOrigin{}, fmt.Errorf("invalid multipart placeholder %q; preserving its data", head.Key)
	}

	return origin, nil
}

func (b *kubeStorageBackend) discardMultipartPlaceholder(ctx context.Context, head *storedObject) error {
	origin, err := b.readMultipartPlaceholder(ctx, head)
	if err != nil {
		return fmt.Errorf("check multipart placeholder before deletion: %w", err)
	}

	if err := b.deleteMultipartObject(ctx, head); err != nil {
		return fmt.Errorf("delete multipart placeholder %q: %w", head.Key, err)
	}

	state, parts, err := b.cleanupRevisionObjects(ctx, head.Namespace, origin.Name, origin.Revision, nil)
	if err != nil {
		return fmt.Errorf("collect objects of unpublished revision: %w", err)
	}

	for _, obj := range append(parts, state) {
		if obj != nil && obj.Labels[multipartGenerationLabel] == origin.Attempt {
			if err := b.deleteMultipartObject(ctx, obj); err != nil {
				return fmt.Errorf("delete unpublished object %q: %w", obj.Key, err)
			}
		}
	}

	return nil
}

func (b *kubeStorageBackend) discardStagedRevision(ctx context.Context, namespace, name string, version int, head *storedObject, metadata *historyMetadata, inventory multipartCleanupInventory) (*storedObject, error) {
	state, parts, err := b.cleanupRevisionObjects(ctx, namespace, name, version, inventory)
	if err != nil {
		return nil, fmt.Errorf("collect staged revision objects: %w", err)
	}

	if state != nil {
		entry := metadata.entry(version)

		pinned := entry != nil && entry.state != nil && entry.state.pinnedForRescue && entry.state.object.UID == state.UID
		if head == nil || linkedMultipartHead(head, state) || pinned {
			return nil, fmt.Errorf("multipart state %q is still present; retry the command", state.Key)
		}

		current, err := b.getObjectMetadata(ctx, namespace, head.Key)
		if err != nil {
			return nil, fmt.Errorf("check head before discarding staged revision: %w", err)
		}

		if !sameHistoryObject(current, head) {
			return nil, fmt.Errorf("release head %q changed since promotion began; retry the command", head.Key)
		}

		head, err = b.fencePromotion(ctx, head, state)
		if err != nil {
			return nil, fmt.Errorf("fence promotion before discarding staged revision: %w", err)
		}

		parts = append(parts, state)
	}

	for _, obj := range parts {
		if err := b.deleteMultipartObject(ctx, obj); err != nil {
			return nil, fmt.Errorf("delete staged revision object %q: %w", obj.Key, err)
		}
	}

	return head, nil
}

func (b *kubeStorageBackend) fencePromotion(ctx context.Context, head, state *storedObject) (*storedObject, error) {
	_, index, err := b.readSnapshotState(ctx, state)
	if err != nil {
		return nil, fmt.Errorf("read state before fencing promotion: %w", err)
	}

	if !multipartMatchesPredecessor(head, index.Predecessor) {
		return head, nil
	}

	current, err := b.get(ctx, head.Namespace, head.Key)
	if err != nil {
		return nil, fmt.Errorf("read head before fencing promotion: %w", err)
	}

	if !sameHistoryObject(current, head) {
		return nil, fmt.Errorf("release head %q changed during promotion; retry the command", head.Key)
	}

	// Advance the head before removing parts referenced by a possibly outstanding publication.
	modifiedAt := time.Now().Unix()
	if current.Labels[storageLabelModifiedAt] == strconv.FormatInt(modifiedAt, 10) {
		modifiedAt++
	}

	current.Labels[storageLabelModifiedAt] = strconv.FormatInt(modifiedAt, 10)
	if err := b.writeMultipartObject(ctx, current, false); err != nil {
		return nil, unresolvedHistoryWrite(err)
	}

	if current.UID != head.UID || current.ResourceVersion == head.ResourceVersion {
		return nil, fmt.Errorf("%w: release head %q did not advance", errUnconfirmedHistoryMutation, head.Key)
	}

	return current, nil
}

func (b *kubeStorageBackend) readSnapshotState(ctx context.Context, expected *storedObject) (*storedObject, *multipartState, error) {
	obj, err := b.get(ctx, expected.Namespace, expected.Key)
	if err != nil {
		return nil, nil, fmt.Errorf("read multipart state %q: %w", expected.Key, err)
	}

	if expected.UID == "" || !sameHistoryObject(obj, expected) {
		return nil, nil, fmt.Errorf("multipart state %q changed since history was read", expected.Key)
	}

	state, err := decodeMultipartState(obj)
	if err != nil {
		return nil, nil, fmt.Errorf("decode snapshot state %q: %w", obj.Key, err)
	}

	return obj, state, nil
}
