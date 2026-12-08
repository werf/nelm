package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strconv"
	"strings"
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
}

type revisionMetadataUpdate struct {
	full   helmrel.Accessor
	labels map[string]string
	state  *RevisionState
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

	update := revisionMetadataUpdate{full: opts.FullRelease, state: &state}
	if err := s.updateRevisionMetadata(ctx, revision, update, metadata); err != nil {
		return fmt.Errorf("update metadata for revision %d: %w", revision.Version, err)
	}

	entry := metadata.entry(revision.Version)
	if entry == nil {
		return fmt.Errorf("updated revision %d is missing from release history", revision.Version)
	}

	stored := entry.revision
	if !entry.visible || stored.Deleting || stored.Status != state.Status.String() {
		return fmt.Errorf("updated revision %d of release %q was not stored as a readable %s revision", revision.Version, revision.Name, state.Status)
	}

	return nil
}

// FinalizeUninstall removes the multipart placeholders of interrupted publications of the release.
// Parts whose head is gone are left in place.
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

// deleteRevision removes the Helm head of a revision together with the parts that the head
// itself identifies. A nil inventory lists the parts of the revision.
func (b *kubeStorageBackend) deleteRevision(ctx context.Context, namespace, name string, version int, metadata *historyMetadata, inventory multipartCleanupInventory) error {
	if name == "" || version <= 0 {
		return errors.New("release name and positive revision are required")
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
// deletion: only a valid ordinary head without multipart objects, a published multipart head or
// a placeholder of its own revision is removed, the latter two together with exactly the parts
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

	return nil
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
		state, err := decodeMultipartState(head)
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

// splitMultipartParts separates the parts named and labeled exactly as the group index of the
// revision describes from any other object.
func splitMultipartParts(objects []*storedObject, namespace, name string, version int, groups map[string]multipartGroup) (own, foreign []*storedObject) {
	identity := &multipartState{Name: name, Revision: version}
	for _, obj := range objects {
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

// multipartPlaceholderGroups returns the group index of a placeholder that reserves its own revision.
func multipartPlaceholderGroups(head *storedObject) (map[string]multipartGroup, error) {
	rls, err := decodeStoredObject(head)
	if err != nil {
		return nil, fmt.Errorf("decode multipart placeholder %q: %w", head.Key, err)
	}

	origin, err := multipartStubOrigin(rls)
	if err != nil {
		return nil, fmt.Errorf("read origin of placeholder %q: %w", head.Key, err)
	}

	if rls.Manifest != multipartManifest || origin.Attempt == "" || multipartPlaceholderAttempt(head) != origin.Attempt ||
		origin.Namespace != head.Namespace || origin.Name != rls.Name || origin.Revision != rls.Version ||
		head.Key != storageKey(origin.Name, origin.Revision) || head.Labels[storageLabelName] != origin.Name || head.Labels[multipartRoleLabel] != "" {
		return nil, fmt.Errorf("invalid multipart placeholder %q; preserving its data", head.Key)
	}

	var index multipartIndex
	if err := json.Unmarshal([]byte(rls.Chart.Metadata.Annotations[multipartGroupsAnnotation]), &index); err != nil || index.FormatVersion != "v1" {
		return nil, fmt.Errorf("invalid group index of multipart placeholder %q; preserving its data", head.Key)
	}

	return index.Groups, nil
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

	var (
		helmHead *storedObject
		full     helmrel.Accessor
	)

	backend, kubernetes := s.backend.(*kubeStorageBackend)
	if entry := metadata.entry(revision.Version); kubernetes && entry != nil && entry.helmHead != nil {
		switch {
		case update.full != nil && entry.ordinaryObserved && !entry.revision.Multipart:
			helmHead, full = entry.helmHead, update.full
		case entry.multipartState != nil || entry.revision.Multipart:
			helmHead = entry.helmHead
		}
	}

	key := storageKey(revision.Name, revision.Version)
	if helmHead == nil && (kubernetes || update.state != nil) {
		helmHead, err = s.backend.get(ctx, namespace, key)
		if err != nil {
			return fmt.Errorf("get release object %q (namespace: %q): %w", key, namespace, err)
		}
	}

	if kubernetes {
		if err := validateMultipartUserLabels(update.labels); err != nil {
			return fmt.Errorf("validate revision labels: %w", err)
		}

		if multipartPlaceholderAttempt(helmHead) != "" {
			return ErrReleaseNotFound
		}

		head, stored, err := backend.loadHistoryState(ctx, helmHead, revision, metadata)
		if err != nil {
			return fmt.Errorf("read revision before updating its metadata: %w", err)
		}

		if stored != nil {
			return backend.updateMultipartRevisionMetadata(ctx, head, stored, update, metadata)
		}

		if head.Body != nil {
			helmHead = head
		}
	}

	if update.state != nil {
		return s.updateOrdinaryRevisionState(ctx, revision, helmHead, *update.state, full, metadata)
	}

	if err := s.backend.updateLabels(ctx, namespace, key, withoutSystemLabels(update.labels)); err != nil {
		return fmt.Errorf("update labels of release object %q: %w", key, err)
	}

	return nil
}

// updateMultipartRevisionMetadata rewrites the multipart head in one conditional update. The
// payload parts are not touched.
func (b *kubeStorageBackend) updateMultipartRevisionMetadata(ctx context.Context, head *storedObject, stored *multipartState, update revisionMetadataUpdate, metadata *historyMetadata) error {
	// A cached head may come from a listing without annotations, which the rewrite must keep.
	if _, found := head.Annotations[storageAnnotationReleaseVersion]; !found {
		current, err := b.getObjectMetadata(ctx, head.Namespace, head.Key)
		if err != nil {
			return fmt.Errorf("read metadata of release head %q: %w", head.Key, err)
		}

		if !cachedObjectMatches(current, head) {
			return fmt.Errorf("release head %q changed since the history was read; retry the command", head.Key)
		}

		head = current
	}

	state := *stored
	if update.state != nil {
		state.Info = *update.state
	}

	base := *head
	base.Labels, base.Annotations = maps.Clone(head.Labels), maps.Clone(head.Annotations)
	maps.Copy(base.Labels, withoutSystemLabels(update.labels))
	base.Labels[storageLabelModifiedAt] = strconv.FormatInt(time.Now().Unix(), 10)

	next, err := newMultipartStub(&state, &base, "")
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

	if metadata != nil {
		if err := metadata.recordRevision(next, decoded); err != nil {
			return fmt.Errorf("record updated multipart revision: %w", err)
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

		if stored.deleting || !cachedObjectMatches(stored, head) {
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
			return fmt.Errorf("%w: revision %d of release %q is a copied Helm multipart stub", ErrReleaseUndecodable, revision.Version, revision.Name)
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

	if next.Labels[multipartRoleLabel] == multipartHeadRole {
		delete(next.Labels, multipartRoleLabel)
		rls.Labels = maps.Clone(next.Labels)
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
