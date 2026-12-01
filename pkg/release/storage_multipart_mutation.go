package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"k8s.io/apimachinery/pkg/labels"

	v2release "github.com/werf/nelm/v2/pkg/helm/intern/release/v2"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

type UpdateRevisionStateOptions struct {
	DeployedAt time.Time
	// Release supplies the desired lifecycle fields. The persisted snapshot supplies the payload.
	Release helmrel.Accessor
	// FullRelease is the complete ordinary payload, not a read projection.
	FullRelease helmrel.Accessor

	updatedRevision *Revision
	snapshot        *historyMetadata
}

type revisionMetadataUpdate struct {
	labels map[string]string
	state  *RevisionState
	full   helmrel.Accessor
}

func (s *releaseStorage) FinalizeUninstall(ctx context.Context, name string) error {
	return s.finalizeUninstall(ctx, name, nil)
}

func (s *releaseStorage) UpdateRevisionState(ctx context.Context, revision Revision, state RevisionState, opts UpdateRevisionStateOptions) error {
	metadata := opts.snapshot
	if err := metadata.require(revision.Name); err != nil {
		return err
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

	err := s.updateRevisionMetadata(ctx, revision, revisionMetadataUpdate{state: &state, full: opts.FullRelease}, metadata)
	if err != nil {
		metadata.recordUnconfirmedMutation(err)

		return err
	}

	if opts.updatedRevision != nil {
		head, state := metadata.revisionObjects(revision.Namespace, revision.Version)

		obj := head
		if state != nil && state.head == head && head != nil {
			obj = state
		}

		if obj == nil {
			return fmt.Errorf("updated revision %d is missing from release history", revision.Version)
		}

		stored, valid, err := logicalObjectRevision(obj)
		if err != nil {
			return err
		}

		if !valid || stored.Name != revision.Name || stored.Version != revision.Version {
			return fmt.Errorf("stored object %q does not match updated revision %d", obj.Key, revision.Version)
		}

		*opts.updatedRevision = stored
	}

	return nil
}

func (s *releaseStorage) finalizeUninstall(ctx context.Context, name string, metadata *historyMetadata) error {
	b, ok := s.backend.(*kubeStorageBackend)
	if !ok {
		return nil
	}

	namespace, err := s.requireNamespace()
	if err != nil {
		return err
	}

	objects, err := b.multipartMetadata(ctx, namespace, name, 0)
	if err != nil {
		return err
	}

	versions := map[int]bool{}
	for _, obj := range objects {
		revision, _, err := multipartObjectRevision(obj)
		if err != nil {
			return err
		}

		if revision.Name == name && revision.Version > 0 {
			versions[revision.Version] = true
		}
	}

	for version := range versions {
		if err := b.deleteRevision(ctx, namespace, name, version, true, nil, nil); err != nil {
			return err
		}

		if metadata != nil {
			metadata.deleteRevision(namespace, version)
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
		return nil, err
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
			return nil, nil, err
		}
	}

	var (
		state *storedObject
		parts []*storedObject
	)
	for _, obj := range objects {
		r, isState, err := multipartObjectRevision(obj)
		if err != nil {
			return nil, nil, err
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

func (s *releaseStorage) cleanOldGenerations(ctx context.Context, b *kubeStorageBackend, metadata *historyMetadata, pinnedUID string, inventory multipartCleanupInventory, checkDestination func() error) error {
	if inventory != nil {
		for _, obj := range metadata.objects() {
			if !canCleanMultipartGenerations(obj, pinnedUID) {
				continue
			}

			version, err := strconv.Atoi(obj.Labels[storageLabelVersion])
			if err != nil {
				return fmt.Errorf("read multipart revision: %w", err)
			}

			if _, err := b.snapshotMultipartParts(ctx, obj.Namespace, metadata.name, version, obj, inventory); err != nil {
				return err
			}
		}
	}

	for _, obj := range metadata.objects() {
		if !canCleanMultipartGenerations(obj, pinnedUID) {
			continue
		}

		version, err := strconv.Atoi(obj.Labels[storageLabelVersion])
		if err != nil {
			return fmt.Errorf("read multipart revision: %w", err)
		}

		parts, err := b.snapshotMultipartParts(ctx, obj.Namespace, obj.Labels[storageLabelName], version, obj, inventory)
		if err != nil {
			return err
		}

		if len(parts) == 0 || oneMultipartGenerationPerGroup(parts) {
			continue
		}

		if err := s.cleanRevisionGenerations(ctx, b, metadata, obj, version, parts, checkDestination); err != nil {
			return err
		}
	}

	return nil
}

func canCleanMultipartGenerations(obj *storedObject, pinnedUID string) bool {
	return obj.head != nil && obj.UID != pinnedUID && obj.Labels[multipartPhaseLabel] == multipartPhasePublished
}

func oneMultipartGenerationPerGroup(parts []*storedObject) bool {
	generations := make(map[string]string, len(multipartGroups))
	for _, part := range parts {
		group, generation := part.Labels[multipartGroupLabel], part.Labels[multipartGenerationLabel]
		if known, found := generations[group]; found && known != generation {
			return false
		}

		generations[group] = generation
	}

	return len(generations) == len(multipartGroups)
}

func (s *releaseStorage) cleanRevisionGenerations(ctx context.Context, b *kubeStorageBackend, metadata *historyMetadata, obj *storedObject, version int, parts []*storedObject, checkDestination func() error) error {
	revision := Revision{Name: metadata.name, Namespace: obj.Namespace, Version: version}

	current, state, err := b.loadHistoryState(ctx, obj.head, revision, metadata)
	if err != nil {
		return err
	}

	if state == nil || !cachedObjectMatches(current, obj) {
		return fmt.Errorf("multipart state %q changed during cleanup", obj.Key)
	}

	var stale []*storedObject
	for _, part := range parts {
		if state.Groups[part.Labels[multipartGroupLabel]].Generation != part.Labels[multipartGenerationLabel] {
			stale = append(stale, part)
		}
	}

	if len(stale) == 0 {
		return nil
	}

	if checkDestination != nil {
		if err := checkDestination(); err != nil {
			return err
		}
	}

	// A timed-out publication may still commit against this version. Fence it before removing its parts.
	current, state = mutableMultipartState(current, state)

	groups := state.Groups

	next, err := b.changeMultipartState(ctx, current, state)
	if err != nil {
		metadata.recordUnconfirmedMutation(unresolvedHistoryWrite(err))
		return err
	}

	metadata.recordRevision(obj.head, next)
	metadata.recordState(next, state, false)

	if !maps.Equal(groups, state.Groups) {
		return fmt.Errorf("multipart state %q references different groups after the cleanup fence; retry the command", next.Key)
	}

	for _, part := range stale {
		if err := b.deleteMultipartObject(ctx, part); err != nil {
			return err
		}
	}

	return nil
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
			return err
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
		return err
	}

	if metadata != nil && !sameHistoryObject(state, expectedState) {
		return fmt.Errorf("state of release %q revision %d changed since the history was read; retry the command", name, version)
	}

	if head == nil && state == nil && len(parts) == 0 {
		return ErrReleaseNotFound
	}

	if head != nil {
		if err := b.deleteMultipartObject(ctx, head); err != nil {
			return err
		}

		if metadata != nil {
			metadata.deleteRevision(namespace, version)

			if state != nil {
				metadata.recordState(state, nil, false)
			}
		}
	}

	for _, obj := range parts {
		if err := b.deleteMultipartObject(ctx, obj); err != nil {
			return err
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
		return nil, err
	}

	return objects, nil
}

func (b *kubeStorageBackend) removeOrphanStates(ctx context.Context, metadata *historyMetadata, protected map[int]bool, pinnedUID string, inventory multipartCleanupInventory) error {
	for _, obj := range slices.Clone(metadata.orphans()) {
		if obj.UID == pinnedUID {
			continue
		}

		revision, _, err := multipartObjectRevision(obj)
		if err != nil {
			return err
		}

		key := storageKey(revision.Name, revision.Version)

		head, _ := metadata.revisionObjects(obj.Namespace, revision.Version)

		current, err := b.getObjectMetadata(ctx, obj.Namespace, key)
		if err != nil && !errors.Is(err, ErrReleaseNotFound) {
			return err
		}

		if !sameHistoryObject(current, head) {
			return fmt.Errorf("head %q changed since the history was read; retry the command", key)
		}

		if head != nil {
			current, err := b.get(ctx, obj.Namespace, obj.Key)
			if err != nil {
				return err
			}

			if current.UID == "" || current.ResourceVersion == "" || current.UID != obj.UID || current.ResourceVersion != obj.ResourceVersion {
				return fmt.Errorf("multipart state %q changed during cleanup", obj.Key)
			}

			var index struct {
				Predecessor *multipartPredecessor `json:"predecessor"`
			}
			if err := json.Unmarshal(current.Body, &index); err != nil {
				return fmt.Errorf("read predecessor of multipart state %q: %w", obj.Key, err)
			}

			if pred := index.Predecessor; pred != nil && head.UID != "" && head.ResourceVersion != "" && pred.UID == head.UID && pred.ResourceVersion == head.ResourceVersion {
				protected[revision.Version] = true
				continue
			}
		}

		parts, err := b.snapshotMultipartParts(ctx, obj.Namespace, revision.Name, revision.Version, obj, inventory)
		if err != nil {
			return err
		}

		for _, part := range parts {
			if err := b.deleteMultipartObject(ctx, part); err != nil {
				return err
			}
		}

		if err := b.deleteMultipartObject(ctx, obj); err != nil {
			return err
		}

		metadata.removeOrphan(obj)
		delete(inventory, strconv.Itoa(revision.Version))
	}

	return nil
}

func (b *kubeStorageBackend) snapshotMultipartParts(ctx context.Context, namespace, name string, version int, state *storedObject, inventory multipartCleanupInventory) ([]*storedObject, error) {
	listedState, parts, err := b.cleanupRevisionObjects(ctx, namespace, name, version, inventory)
	if err != nil {
		return nil, err
	}

	if state != nil && !sameHistoryObject(listedState, state) {
		return nil, fmt.Errorf("multipart state %q changed since the history was read; retry the command", state.Key)
	}

	return parts, nil
}

func (s *releaseStorage) updateRevisionMetadata(ctx context.Context, revision Revision, update revisionMetadataUpdate, metadata *historyMetadata) error {
	if revision.Name == "" || revision.Namespace == "" || revision.Version <= 0 {
		return errors.New("release name, namespace and a positive revision are required")
	}

	namespace, err := s.requireNamespace()
	if err != nil {
		return err
	}

	if revision.Namespace != namespace {
		return fmt.Errorf("release namespace %q differs from storage namespace %q", revision.Namespace, namespace)
	}

	var (
		head *storedObject
		rls  *helmrelease.Release
	)

	backend, kubernetes := s.backend.(*kubeStorageBackend)

	if metadata != nil && metadata.name != revision.Name {
		return errors.New("release name differs from history")
	}

	entry := metadata.entry(revision.Version)
	if metadata != nil && metadata.readErr != nil {
		entry = nil
	}

	if kubernetes {
		key := storageKey(revision.Name, revision.Version)
		if entry != nil && entry.head != nil && (update.full != nil && entry.ordinaryObserved && !entry.ordinaryPayloadChanged && !entry.revision.Multipart || entry.state != nil && entry.state.decoded != nil && entry.state.object.head == entry.head) {
			head = entry.head
		} else {
			head, err = backend.get(ctx, namespace, key)
			if err != nil {
				return err
			}
		}

		var snapshot *historyMetadata
		if metadata != nil && metadata.readErr == nil {
			snapshot = metadata
		}

		obj, stored, err := backend.loadHistoryState(ctx, head, revision, snapshot)
		if err != nil {
			return err
		}

		if stored != nil {
			if stored.Phase != multipartPhasePublished {
				return ErrRevisionUnpublished
			}

			for _, key := range []string{multipartRoleLabel, multipartGroupLabel, multipartGenerationLabel, multipartPhaseLabel} {
				if _, found := update.labels[key]; found {
					return fmt.Errorf("release label %q conflicts with multipart storage metadata", key)
				}
			}

			obj, stored = mutableMultipartState(obj, stored)
			if update.state != nil {
				stored.Info = *update.state
			}

			maps.Copy(obj.Labels, withoutSystemLabels(update.labels))

			if err := backend.validateMultipartProjection(stored, obj); err != nil {
				return err
			}

			next, err := backend.changeMultipartState(ctx, obj, stored)
			if err != nil {
				return unresolvedHistoryWrite(err)
			}

			if metadata != nil {
				metadata.recordState(next, stored, true)
			}

			newHead, err := backend.syncMultipartStubUsingHead(ctx, stored, next, head)
			if err != nil {
				return fmt.Errorf("%w: release metadata was saved, but its Helm projection is incomplete: %w", errUnconfirmedHistoryMutation, err)
			}

			if metadata != nil {
				metadata.recordRevision(newHead, next)
			}

			return nil
		}
	}

	key := storageKey(revision.Name, revision.Version)
	if update.state == nil {
		if metadata != nil {
			obj, err := backend.updateLabelsWithResult(ctx, namespace, key, withoutSystemLabels(update.labels))
			if err != nil {
				return fmt.Errorf("update labels of release object %q: %w", key, err)
			}

			metadata.recordRevision(obj, nil)

			return nil
		}

		if err := s.backend.updateLabels(ctx, namespace, key, withoutSystemLabels(update.labels)); err != nil {
			return fmt.Errorf("update labels of release object %q: %w", key, err)
		}

		return nil
	}

	if head == nil {
		head, err = s.backend.get(ctx, namespace, key)
		if err != nil {
			return err
		}
	}

	if kubernetes && update.full != nil && entry != nil && entry.ordinaryObserved && !entry.ordinaryPayloadChanged && !entry.revision.Multipart {
		if update.full.Name() != revision.Name || update.full.Namespace() != revision.Namespace || update.full.Version() != revision.Version {
			return errors.New("full release identity differs from selected revision")
		}

		rls, err = ReleaserToV1Release(update.full.Releaser())
	} else {
		if head.Body == nil {
			head, err = s.backend.get(ctx, namespace, key)
			if err != nil {
				return err
			}

			if head.deleting || head.Labels[multipartStateUIDLabel] != "" {
				return fmt.Errorf("release head %q changed while reading its body; retry the command", key)
			}
		}

		rls, err = decodeStoredObject(head)
	}

	if err != nil {
		return err
	}

	if rls.Info == nil {
		return errors.New("full release info is required for state update")
	}

	copied, info := *rls, *rls.Info
	copied.Info = &info
	rls = &copied

	rls.Labels = maps.Clone(head.Labels)
	if head.Annotations[storageAnnotationReleaseVersion] == storageAnnotationReleaseVersionV1 {
		rls.Info.Annotations = maps.Clone(head.Annotations)
	}

	if rls.Manifest == multipartManifest {
		origin, err := multipartStubOrigin(rls)
		if err != nil {
			return err
		}

		if origin.Name != revision.Name || origin.Namespace != namespace || origin.Revision != revision.Version {
			return fmt.Errorf("%w: revision %d of release %q is a copied Helm multipart stub", ErrRevisionUnpublished, revision.Version, revision.Name)
		}

		return fmt.Errorf("%w: multipart state for release %q revision %d is unavailable", ErrReleaseUndecodable, revision.Name, revision.Version)
	}

	state := update.state
	rls.Info.Status, rls.Info.FirstDeployed, rls.Info.LastDeployed, rls.Info.Deleted, rls.Info.Description = state.Status, state.FirstDeployed, state.LastDeployed, state.Deleted, state.Description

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

	var predecessor *storedObject
	if len(head.Body) > 0 {
		predecessor = head
	}

	if kubernetes && len(next.Body) <= multipartObjectLimit {
		next.ResourceVersion = ""
	}

	return s.updateOrdinaryRelease(ctx, rls, &next, predecessor, "", metadata)
}

func (b *kubeStorageBackend) validateMultipartProjection(state *multipartState, obj *storedObject) error {
	stub, err := newMultipartStub(state, obj)
	if err != nil {
		return err
	}

	return b.validateMultipartObject(stub)
}
