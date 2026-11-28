package release

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"k8s.io/apimachinery/pkg/labels"

	kdutil "github.com/werf/kubedog/pkg/dyntracker/util"
	v2release "github.com/werf/nelm/v2/pkg/helm/intern/release/v2"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

type UpdateRevisionStateOptions struct {
	DeployedAt time.Time
	// Release supplies the desired lifecycle fields. The persisted snapshot supplies the payload.
	Release helmrel.Accessor

	updatedRevision *Revision
}

type revisionMetadataUpdate struct {
	labels map[string]string
	state  *RevisionState
}

func (s *releaseStorage) FinalizeUninstall(ctx context.Context, name string) error {
	return s.withHistoryMetadata(name, func(metadata *historyMetadata) error {
		if metadata != nil && !metadata.loaded {
			metadata = nil
		}

		return s.finalizeUninstall(ctx, name, metadata)
	})
}

func (s *releaseStorage) UpdateRevisionState(ctx context.Context, revision Revision, state RevisionState, opts UpdateRevisionStateOptions) error {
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

	return s.withHistoryMetadata(revision.Name, func(metadata *historyMetadata) error {
		if metadata == nil || !metadata.loaded {
			return s.updateRevisionMetadata(ctx, revision, revisionMetadataUpdate{state: &state}, nil)
		}

		err := s.updateRevisionMetadata(ctx, revision, revisionMetadataUpdate{state: &state}, metadata)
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
	})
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
		if err := b.deleteRevision(ctx, namespace, name, version, true, nil); err != nil {
			return err
		}

		if metadata != nil {
			metadata.deleteRevision(namespace, version)
			s.forgetRevisionCache(namespace, name, version)
		}
	}

	return nil
}

const multipartCleanupObjectLimit = 2 * kubeStoragePageSize

var errMultipartCleanupLimit = errors.New("multipart cleanup metadata limit exceeded")

type multipartCleanupRevision struct {
	state        *storedObject
	stateMatches bool
	parts        []multipartCleanupPart
}

type multipartCleanupPart struct {
	key, uid, resourceVersion, group, generation string
}

func (s *releaseStorage) cleanOldGenerations(ctx context.Context, b *kubeStorageBackend, metadata *historyMetadata, pinnedUID string) error {
	batch, err := b.snapshotGenerationCleanup(ctx, s.namespace, metadata, pinnedUID)
	if err != nil && !errors.Is(err, errMultipartCleanupLimit) {
		return err
	}

	for _, obj := range metadata.objects {
		if !canCleanMultipartGenerations(obj, pinnedUID) {
			continue
		}

		versionLabel := obj.Labels[storageLabelVersion]

		version, err := strconv.Atoi(versionLabel)
		if err != nil {
			return fmt.Errorf("read multipart revision: %w", err)
		}

		var parts []multipartCleanupPart
		if batch != nil {
			parts = batch[versionLabel].parts
			delete(batch, versionLabel)
		} else {
			objects, err := b.snapshotMultipartParts(ctx, obj.Namespace, obj.Labels[storageLabelName], version, obj)
			if err != nil {
				return err
			}

			parts = make([]multipartCleanupPart, 0, len(objects))
			for _, part := range objects {
				parts = append(parts, cleanupPartIdentity(part))
			}
		}

		if len(parts) == 0 {
			continue
		}

		if err := s.cleanRevisionGenerations(ctx, b, metadata, obj, version, parts); err != nil {
			return err
		}
	}

	return nil
}

func canCleanMultipartGenerations(obj *storedObject, pinnedUID string) bool {
	return obj.head != nil && obj.UID != pinnedUID && obj.Labels[multipartPhaseLabel] == multipartPhasePublished
}

func cleanupPartIdentity(obj *storedObject) multipartCleanupPart {
	return multipartCleanupPart{
		key: obj.Key, uid: obj.UID, resourceVersion: obj.ResourceVersion,
		group: obj.Labels[multipartGroupLabel], generation: obj.Labels[multipartGenerationLabel],
	}
}

func (b *kubeStorageBackend) snapshotGenerationCleanup(ctx context.Context, namespace string, metadata *historyMetadata, pinnedUID string) (map[string]*multipartCleanupRevision, error) {
	batch := make(map[string]*multipartCleanupRevision)
	for _, obj := range metadata.objects {
		if !canCleanMultipartGenerations(obj, pinnedUID) {
			continue
		}

		if len(batch) == multipartCleanupObjectLimit {
			return nil, errMultipartCleanupLimit
		}

		batch[obj.Labels[storageLabelVersion]] = &multipartCleanupRevision{state: obj}
	}

	if len(batch) == 0 {
		return batch, nil
	}

	selector := labels.Set{storageLabelOwner: multipartOwner, storageLabelName: metadata.name}.AsSelector().String()

	seen := 0
	if err := b.listMetadataPages(ctx, namespace, selector, func(obj *storedObject) error {
		seen++
		// Even ineligible objects count: do not scan unbounded pages before falling back.
		if seen > multipartCleanupObjectLimit {
			return errMultipartCleanupLimit
		}

		version := obj.Labels[storageLabelVersion]

		entry, eligible := batch[version]
		if !eligible {
			return nil
		}

		obj.Annotations = nil

		revision, isState, err := multipartObjectRevision(obj)
		if err != nil {
			return err
		}

		if revision.Version == 0 {
			return nil
		}

		if isState {
			entry.stateMatches = sameHistoryObject(obj, entry.state)
		} else {
			entry.parts = append(entry.parts, cleanupPartIdentity(obj))
		}

		return nil
	}); err != nil {
		return nil, err
	}

	for _, entry := range batch {
		if !entry.stateMatches {
			return nil, fmt.Errorf("multipart state %q changed since the history was read; retry the command", entry.state.Key)
		}
	}

	return batch, nil
}

func (s *releaseStorage) cleanRevisionGenerations(ctx context.Context, b *kubeStorageBackend, metadata *historyMetadata, obj *storedObject, version int, parts []multipartCleanupPart) error {
	revision := Revision{Name: metadata.name, Namespace: obj.Namespace, Version: version}
	cache := s.revisionCache(obj.Namespace, metadata.name, version, false)

	current, state, err := b.loadLinkedMultipartState(ctx, obj.head, revision, obj, cache)
	if err != nil {
		return err
	}

	if state == nil || !cachedObjectMatches(current, obj) {
		return fmt.Errorf("multipart state %q changed during cleanup", obj.Key)
	}

	var stale []multipartCleanupPart
	for _, part := range parts {
		if state.Groups[part.group].Generation != part.generation {
			stale = append(stale, part)
		}
	}

	if len(stale) == 0 {
		return nil
	}

	// A timed-out publication may still commit against this version. Fence it before removing its parts.
	current, state = mutableMultipartState(current, state)

	next, err := b.changeMultipartState(ctx, current, state)
	if err != nil {
		metadata.recordUnconfirmedMutation(unresolvedHistoryWrite(err))
		return err
	}

	metadata.recordRevision(obj.head, next)
	rememberMultipartWrite(cache, obj.head, next)

	for _, part := range stale {
		partObject := &storedObject{
			Key: part.key, Namespace: obj.Namespace, UID: part.uid, ResourceVersion: part.resourceVersion,
			Labels: map[string]string{storageLabelName: revision.Name, storageLabelVersion: obj.Labels[storageLabelVersion]},
		}
		if err := b.deleteMultipartObject(ctx, partObject); err != nil {
			return err
		}
	}

	return nil
}

func (b *kubeStorageBackend) deleteRevision(ctx context.Context, namespace, name string, version int, headlessOnly bool, metadata *historyMetadata) error {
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

	objects, err := b.multipartMetadata(ctx, namespace, name, version)
	if err != nil {
		return err
	}

	var (
		parts []*storedObject
		state *storedObject
	)
	for _, obj := range objects {
		r, isState, err := multipartObjectRevision(obj)
		if err != nil {
			return err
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

		if metadata != nil && metadata.loaded {
			metadata.deleteRevision(namespace, version)

			if state != nil {
				metadata.orphans = append(metadata.orphans, state)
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

func (b *kubeStorageBackend) removeOrphanStates(ctx context.Context, metadata *historyMetadata, protected map[int]bool, pinnedUID string) error {
	for _, obj := range slices.Clone(metadata.orphans) {
		if obj.UID == pinnedUID {
			continue
		}

		revision, _, err := multipartObjectRevision(obj)
		if err != nil {
			return err
		}

		key := storageKey(revision.Name, revision.Version)

		head, _ := metadata.revisionObjects(obj.Namespace, revision.Version)
		if metadata.loaded {
			current, err := b.getObjectMetadata(ctx, obj.Namespace, key)
			if err != nil && !errors.Is(err, ErrReleaseNotFound) {
				return err
			}

			if !sameHistoryObject(current, head) {
				return fmt.Errorf("head %q changed since the history was read; retry the command", key)
			}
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

		parts, err := b.snapshotMultipartParts(ctx, obj.Namespace, revision.Name, revision.Version, obj)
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
	}

	return nil
}

func (b *kubeStorageBackend) snapshotMultipartParts(ctx context.Context, namespace, name string, version int, state *storedObject) ([]*storedObject, error) {
	objects, err := b.multipartMetadata(ctx, namespace, name, version)
	if err != nil {
		return nil, err
	}

	var (
		parts       []*storedObject
		listedState *storedObject
	)
	for _, obj := range objects {
		revision, isState, err := multipartObjectRevision(obj)
		if err != nil {
			return nil, err
		}

		if revision.Version != version {
			continue
		}

		if isState {
			listedState = obj
		} else {
			parts = append(parts, obj)
		}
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
	if kubernetes {
		head, err = backend.getObjectMetadata(ctx, namespace, storageKey(revision.Name, revision.Version))
		if err != nil {
			return err
		}

		var (
			expectedState *storedObject
			cache         *kdutil.Concurrent[*revisionCache]
		)
		if metadata != nil && metadata.readErr == nil {
			expectedHead, state := metadata.revisionObjects(namespace, revision.Version)
			if state != nil && state.head == expectedHead && cachedObjectMatches(head, expectedHead) {
				expectedState = state
				cache = s.revisionCache(namespace, revision.Name, revision.Version, true)
			}
		}

		obj, stored, err := backend.loadLinkedMultipartState(ctx, head, revision, expectedState, cache)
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

			newHead, err := backend.syncMultipartStubUsingHead(ctx, stored, next, head, cache)
			if err != nil {
				return fmt.Errorf("%w: release metadata was saved, but its Helm projection is incomplete: %w", errUnconfirmedHistoryMutation, err)
			}

			if metadata != nil {
				metadata.recordRevision(newHead, next)
				rememberMultipartWrite(cache, newHead, next)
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

	var predecessorDigest string

	cache := s.revisionCache(namespace, revision.Name, revision.Version, kubernetes)

	head, rls, predecessorDigest, err = s.loadOrdinaryRevision(ctx, head, cache)
	if err != nil {
		return err
	}

	if cache != nil {
		copied, info := *rls, *rls.Info
		copied.Info = &info
		rls = &copied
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

	submitted := next.Body
	if err := s.updateOrdinaryRelease(ctx, rls, &next, head, predecessorDigest, metadata); err != nil {
		return err
	}

	if cache != nil && len(next.Body) <= multipartObjectLimit && bytes.Equal(submitted, next.Body) {
		rememberOrdinaryWrite(cache, &next, rls)
	}

	return nil
}

func (b *kubeStorageBackend) validateMultipartProjection(state *multipartState, obj *storedObject) error {
	stub, err := newMultipartStub(state, obj)
	if err != nil {
		return err
	}

	return b.validateMultipartObject(stub)
}
