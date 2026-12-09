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
	"github.com/tidwall/sjson"
	"k8s.io/apimachinery/pkg/labels"

	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

const multipartCleanupObjectLimit = 2 * kubeStoragePageSize

var errMultipartCleanupLimit = errors.New("multipart cleanup metadata limit exceeded")

type multipartCleanupInventory map[string][]*storedObject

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

func (b *kubeStorageBackend) updateMultipartRevisionState(ctx context.Context, head *storedObject, stored *multipartState, rel helmrel.Accessor, keepDeployedTimestamps bool, metadata *historyMetadata) error {
	nextState := *stored

	nextState.Info.Status = helmreleasecommon.Status(rel.Status())
	if !keepDeployedTimestamps {
		nextState.Info.FirstDeployed, nextState.Info.LastDeployed = rel.DeployedAt(), rel.DeployedAt()
	}

	next, err := newMultipartStub(&nextState, head, "")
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

	return nil
}

func ordinaryReleaseFromAccessor(head *storedObject, rel helmrel.Accessor) (*helmrelease.Release, error) {
	full, err := ReleaserToV1Release(rel.Releaser())
	if err != nil {
		return nil, fmt.Errorf("convert ordinary release: %w", err)
	}

	if full.Manifest == multipartManifest {
		return nil, fmt.Errorf("%w: multipart stub supplied for ordinary head %q", ErrReleaseUndecodable, head.Key)
	}

	candidate, info := *full, *full.Info

	candidate.Info, candidate.Labels = &info, head.Labels
	if head.Annotations[storageAnnotationReleaseVersion] == storageAnnotationReleaseVersionV1 {
		info.Annotations = head.Annotations
	}

	return &candidate, nil
}

func encodeStoredOrdinaryHead(head *storedObject, rel helmrel.Accessor, keepDeployedTimestamps bool) ([]byte, error) {
	var raw json.RawMessage
	if err := decodeReleaseBody(head.Body, &raw); err != nil {
		return nil, fmt.Errorf("%w: decode ordinary release: %w", ErrReleaseUndecodable, err)
	}

	var identity helmHeadDiagnostic
	if err := json.Unmarshal(raw, &identity); err != nil {
		return nil, fmt.Errorf("%w: read ordinary release identity: %w", ErrReleaseUndecodable, err)
	}

	if identity.Info == nil || identity.MultipartManifest || identity.Name != rel.Name() || identity.Version != rel.Version() || (identity.Namespace != "" && identity.Namespace != rel.Namespace()) {
		return nil, fmt.Errorf("%w: invalid ordinary head %q", ErrReleaseUndecodable, head.Key)
	}

	raw, err := sjson.SetBytes(raw, "info.status", rel.Status())
	if err != nil {
		return nil, fmt.Errorf("set release status: %w", err)
	}

	if !keepDeployedTimestamps {
		for _, field := range []string{"info.first_deployed", "info.last_deployed"} {
			raw, err = sjson.SetBytes(raw, field, rel.DeployedAt())
			if err != nil {
				return nil, fmt.Errorf("set release field %q: %w", field, err)
			}
		}
	}

	return encodeRelease(raw)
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

func (s *ReleaseStorage) updateRevisionHeadState(ctx context.Context, entry *historyEntry, rel helmrel.Accessor, metadata *historyMetadata, opts UpdateReleaseStateOptions) error {
	backend, _ := s.backend.(*kubeStorageBackend)

	head, state, err := s.revisionHeadForUpdate(ctx, backend, entry, metadata, opts.UseStoredPayload)
	if err != nil {
		return fmt.Errorf("read revision before updating its state: %w", err)
	}

	next := *head
	next.Labels = labels.Merge(head.Labels, labels.Set{
		storageLabelStatus:     rel.Status(),
		storageLabelModifiedAt: strconv.FormatInt(time.Now().Unix(), 10),
	})

	if state != nil {
		return backend.updateMultipartRevisionState(ctx, &next, state, rel, opts.KeepDeployedTimestamps, metadata)
	}

	return s.updateOrdinaryRevisionState(ctx, &next, rel, opts.KeepDeployedTimestamps, metadata)
}

func (s *ReleaseStorage) revisionHeadForUpdate(ctx context.Context, backend *kubeStorageBackend, entry *historyEntry, metadata *historyMetadata, useStoredPayload bool) (*storedObject, *multipartState, error) {
	head := entry.helmHead
	if backend != nil {
		cachedOrdinary := entry.ordinaryObserved && !entry.revision.Multipart && !useStoredPayload
		cachedMultipart := !entry.ordinaryObserved && multipartMarked(head)

		if cachedOrdinary || cachedMultipart {
			return backend.loadHistoryState(ctx, head, entry.revision, metadata)
		}
	}

	head, err := s.backend.get(ctx, head.Namespace, head.Key)
	if err != nil {
		return nil, nil, fmt.Errorf("get release head: %w", err)
	}

	if head.Body == nil {
		return nil, nil, fmt.Errorf("%w: empty release head %q", ErrReleaseUndecodable, head.Key)
	}

	if backend == nil {
		return head, nil, nil
	}

	if multipartPlaceholderAttempt(head) != "" {
		return nil, nil, ErrReleaseNotFound
	}

	return backend.loadHistoryState(ctx, head, entry.revision, metadata)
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
