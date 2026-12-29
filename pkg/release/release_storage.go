package release

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strconv"

	"github.com/samber/lo"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/werf/nelm/v2/pkg/common"
	v2release "github.com/werf/nelm/v2/pkg/helm/intern/release/v2"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/kube"
	"github.com/werf/nelm/v2/pkg/log"
)

const (
	ReleaseVersionV1 = "v1"
	ReleaseVersionV2 = "v2"
)

var (
	_ ReleaseStorager = (*ReleaseStorage)(nil)

	ErrRevisionDeleting   = errors.New("release: revision is being deleted")
	ErrReleaseExists      = errors.New("release: already exists")
	ErrReleaseNotFound    = errors.New("release: not found")
	ErrReleaseUndecodable = errors.New("release: stored body cannot be decoded")
)

// ReleaseStorager requires callers to serialize mutations of a release.
// Disabling the action lock requires equivalent external serialization.
type ReleaseStorager interface {
	LoadRevision(ctx context.Context, revision Metadata, opts LoadRevisionOptions) (*RevisionData, error)
	// UpdateLabels requires the Kubernetes patch verb on the configured Secrets or ConfigMaps.
	UpdateLabels(ctx context.Context, name string, version int, labels map[string]string) error
	FinalizeUninstall(ctx context.Context, name string) error
	// LoadRevisionSummary fails with ErrReleaseUndecodable on an undecodable body.
	LoadRevisionSummary(ctx context.Context, revision Metadata) (*ReleaseSummary, error)
	// Revisions reads no bodies; sorted by version.
	Revisions(ctx context.Context, name string) ([]Metadata, error)
	// LatestRevisions reads no bodies; sorted by namespace and name.
	LatestRevisions(ctx context.Context, opts LatestRevisionsOptions) ([]Metadata, error)
	// ListLatestSummaries streams bodies and keeps only summaries; sorted by namespace and name.
	ListLatestSummaries(ctx context.Context, opts ListLatestSummariesOptions) ([]MetadataWithSummary, error)
	// ListRevisionSummaries returns summaries sorted by version. A nil slice means no revisions were found.
	// With a limit, revisions pruned after selection are omitted, so a successful selection can return an empty, non-nil slice.
	ListRevisionSummaries(ctx context.Context, name string, opts ListRevisionSummariesOptions) ([]MetadataWithSummary, error)
}

type storageBackend interface {
	validate(obj *storedObject) error
	get(ctx context.Context, namespace, key string) (*storedObject, error)
	create(ctx context.Context, obj *storedObject) error
	update(ctx context.Context, obj *storedObject) error
	updateLabels(ctx context.Context, namespace, key string, labels map[string]string) error
	delete(ctx context.Context, namespace, key string) error
	listMetadata(ctx context.Context, namespace, releaseName string, withAnnotations bool) ([]*storedObject, error)
	// scanLatestCandidates may also pass older revisions, in any order.
	scanLatestCandidates(ctx context.Context, namespace string, selector labels.Selector, withBodies, withAnnotations bool, fn func(obj *storedObject) error) error
	listWithBodies(ctx context.Context, namespace, releaseName string, versions []int, fn func(obj *storedObject) error) error
}

type ListLatestSummariesOptions struct {
	// LabelSelector is applied before choosing the latest revision.
	LabelSelector string
}

type LatestRevisionsOptions struct {
	// LabelSelector is applied before choosing the latest revision.
	LabelSelector string
	// SkipAnnotations omits annotations from returned revisions.
	SkipAnnotations bool
}

type ListRevisionSummariesOptions struct {
	// Limit reads only the newest revisions; 0 means all.
	Limit int
}

type ReleaseStorageOptions struct {
	HistoryLimit  int
	SQLConnection string
}

type ReleaseStorage struct {
	backend      storageBackend
	historyLimit int
	namespace    string
}

func NewReleaseStorage(ctx context.Context, namespace, storageDriver string, clientFactory kube.ClientFactorier, opts ReleaseStorageOptions) (*ReleaseStorage, error) {
	var backend storageBackend

	switch storageDriver {
	case common.ReleaseStorageDriverSecret, common.ReleaseStorageDriverSecrets, common.ReleaseStorageDriverDefault,
		common.ReleaseStorageDriverConfigMap, common.ReleaseStorageDriverConfigMaps:
		if clientFactory == nil {
			return nil, fmt.Errorf("kube client factory is required for %q storage driver", storageDriver)
		}

		kind := kubeStorageKindSecret
		if storageDriver == common.ReleaseStorageDriverConfigMap || storageDriver == common.ReleaseStorageDriverConfigMaps {
			kind = kubeStorageKindConfigMap
		}

		metadataClient := clientFactory.Metadata()
		if metadataClient == nil {
			return nil, fmt.Errorf("kubernetes metadata client is required for %q storage driver", storageDriver)
		}

		backend = newKubeStorageBackend(kind, clientFactory.Static(), metadataClient)
	case common.ReleaseStorageDriverMemory:
		backend = newMemoryStorageBackend()
	case common.ReleaseStorageDriverSQL:
		sqlBackend, err := openSQLStorageBackend(ctx, opts.SQLConnection)
		if err != nil {
			return nil, fmt.Errorf("construct sql release storage: %w", err)
		}

		backend = sqlBackend
	default:
		panic(fmt.Sprintf("Unknown storage driver: %s", storageDriver))
	}

	storage := newReleaseStorage(namespace, backend, opts.HistoryLimit)

	return storage, nil
}

func newReleaseStorage(namespace string, backend storageBackend, historyLimit int) *ReleaseStorage {
	return &ReleaseStorage{
		backend:      backend,
		historyLimit: historyLimit,
		namespace:    namespace,
	}
}

func (s *ReleaseStorage) LatestRevisions(ctx context.Context, opts LatestRevisionsOptions) ([]Metadata, error) {
	selector, err := labels.Parse(opts.LabelSelector)
	if err != nil {
		return nil, fmt.Errorf("parse release label selector: %w", err)
	}

	latest := map[string]Metadata{}
	if err := s.backend.scanLatestCandidates(ctx, s.namespace, selector, false, !opts.SkipAnnotations, func(obj *storedObject) error {
		revision, ok, err := s.listedRevision(ctx, obj)
		if err != nil || !ok {
			return err
		}

		id := revision.Namespace + "/" + revision.Name
		if current, found := latest[id]; found && current.Version >= revision.Version {
			return nil
		}

		if opts.SkipAnnotations {
			revision.Annotations = nil
		}

		latest[id] = revision

		return nil
	}); err != nil {
		return nil, fmt.Errorf("list release objects metadata: %w", err)
	}

	result := lo.Values(latest)

	sort.Slice(result, func(i, j int) bool {
		if result[i].Namespace != result[j].Namespace {
			return result[i].Namespace < result[j].Namespace
		}

		return result[i].Name < result[j].Name
	})

	return result, nil
}

func (s *ReleaseStorage) ListLatestSummaries(ctx context.Context, opts ListLatestSummariesOptions) ([]MetadataWithSummary, error) {
	selector, err := labels.Parse(opts.LabelSelector)
	if err != nil {
		return nil, fmt.Errorf("parse release label selector: %w", err)
	}

	latest := map[string]MetadataWithSummary{}

	var (
		candidate         *storedObject
		candidateRevision Metadata
	)

	// Only one raw body, the current candidate, is retained at a time.
	summarize := func() {
		if candidate == nil {
			return
		}

		id := candidateRevision.Namespace + "/" + candidateRevision.Name
		latest[id] = s.revisionSummary(ctx, candidateRevision, candidate)

		candidate = nil
	}

	if err := s.backend.scanLatestCandidates(ctx, s.namespace, selector, true, true, func(obj *storedObject) error {
		revision, ok, err := s.listedRevision(ctx, obj)
		if err != nil || !ok {
			return err
		}

		id := revision.Namespace + "/" + revision.Name
		if candidate != nil && id != candidateRevision.Namespace+"/"+candidateRevision.Name {
			summarize()
		}

		// Revisions of a release may be non-adjacent; an older one never replaces a newer one.
		if current, found := latest[id]; found && revision.Version <= current.Version {
			return nil
		}

		if candidate == nil || revision.Version > candidateRevision.Version {
			candidate, candidateRevision = obj, revision
		}

		return nil
	}); err != nil {
		return nil, fmt.Errorf("list latest release objects: %w", err)
	}

	summarize()

	result := lo.Values(latest)

	sort.Slice(result, func(i, j int) bool {
		if result[i].Namespace != result[j].Namespace {
			return result[i].Namespace < result[j].Namespace
		}

		return result[i].Name < result[j].Name
	})

	return result, nil
}

func (s *ReleaseStorage) ListRevisionSummaries(ctx context.Context, name string, opts ListRevisionSummariesOptions) ([]MetadataWithSummary, error) {
	namespace, err := s.requireNamespace()
	if err != nil {
		return nil, err
	}

	if name == "" {
		return nil, errors.New("release name is required")
	}

	var (
		result        []MetadataWithSummary
		versions      []int
		expectedHeads map[string]revisionHead
	)
	if opts.Limit > 0 {
		heads, err := s.readableRevisions(ctx, namespace, name)
		if err != nil || len(heads) == 0 {
			return nil, err
		}

		heads = heads[max(0, len(heads)-opts.Limit):]
		result = make([]MetadataWithSummary, 0, len(heads))

		expectedHeads = make(map[string]revisionHead)

		for _, head := range heads {
			if head.metadata.Deleting {
				result = append(result, MetadataWithSummary{Metadata: head.metadata, DecodeErr: deletingRevisionError(head.metadata)})
				continue
			}

			if head.object.UID != "" || head.object.ResourceVersion != "" {
				expectedHeads[head.object.Key] = head
			}

			versions = append(versions, head.metadata.Version)
		}

		if len(versions) == 0 {
			return result, nil
		}
	}

	if err := s.backend.listWithBodies(ctx, namespace, name, versions, func(obj *storedObject) error {
		var revision Metadata
		if head, ok := expectedHeads[obj.Key]; ok {
			revision = head.metadata
			if err := checkHeadIdentity(head, obj); err != nil {
				result = append(result, MetadataWithSummary{Metadata: revision, DecodeErr: err})

				return nil
			}
		} else {
			var (
				ok  bool
				err error
			)

			revision, ok, err = s.listedRevision(ctx, obj)
			if err != nil {
				return fmt.Errorf("read revision from storage object %q: %w", obj.Key, err)
			}

			if !ok {
				return nil
			}
		}

		result = append(result, s.revisionSummary(ctx, revision, obj))

		return nil
	}); err != nil {
		return nil, fmt.Errorf("list revision summaries for release %q (namespace: %q): %w", name, namespace, err)
	}

	sort.Slice(result, func(i, j int) bool { return result[i].Version < result[j].Version })

	return result, nil
}

func (s *ReleaseStorage) LoadRevisionSummary(ctx context.Context, revision Metadata) (*ReleaseSummary, error) {
	if revision.Namespace == "" {
		return nil, fmt.Errorf("load revision %d of release %q: namespace is required", revision.Version, revision.Name)
	}

	if revision.Deleting {
		return nil, deletingRevisionError(revision)
	}

	key := storageKey(revision.Name, revision.Version)

	obj, err := s.backend.get(ctx, revision.Namespace, key)
	if err != nil {
		return nil, fmt.Errorf("read revision %d head %q for summary: %w", revision.Version, key, err)
	}

	if _, ok := s.backend.(*kubeStorageBackend); ok {
		revision, _, err = revisionFromHead(obj)
		if err != nil {
			return nil, err
		}
	}

	_, summary, err := s.storedSummary(ctx, revision, obj)

	return summary, err
}

func (s *ReleaseStorage) Revisions(ctx context.Context, name string) ([]Metadata, error) {
	objects, err := s.revisionSnapshot(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("load revision metadata for release %q: %w", name, err)
	}

	var revisions []Metadata
	for _, obj := range objects {
		revision, ok, err := revisionFromHead(obj)
		if err != nil {
			return nil, fmt.Errorf("read revision from storage object %q: %w", obj.Key, err)
		}

		if ok {
			revisions = append(revisions, revision)
		}
	}

	sort.Slice(revisions, func(i, j int) bool { return revisions[i].Version < revisions[j].Version })

	return revisions, nil
}

func (s *ReleaseStorage) UpdateLabels(ctx context.Context, name string, version int, labels map[string]string) error {
	namespace, err := s.requireNamespace()
	if err != nil {
		return fmt.Errorf("get namespace for release label update: %w", err)
	}

	if name == "" || version <= 0 {
		return errors.New("release name and a positive revision are required")
	}

	if _, ok := s.backend.(*kubeStorageBackend); ok {
		if err := validateMultipartUserLabels(labels); err != nil {
			return fmt.Errorf("validate revision labels: %w", err)
		}
	}

	key := storageKey(name, version)
	if err := s.backend.updateLabels(ctx, namespace, key, withoutSystemLabels(labels)); err != nil {
		return fmt.Errorf("update labels of release object %q: %w", key, err)
	}

	return nil
}

func (s *ReleaseStorage) create(ctx context.Context, rel helmrel.Accessor, metadata *historyMetadata) error {
	namespace, err := s.requireNamespace()
	if err != nil {
		return err
	}

	rls, err := ReleaserToV1Release(rel.Releaser())
	if err != nil {
		return fmt.Errorf("prepare release for storage: %w", err)
	}

	if rls.Version <= 0 {
		return errors.New("positive revision is required")
	}

	backend, kubeBackend := s.backend.(*kubeStorageBackend)

	if rls.Manifest == multipartManifest {
		return fmt.Errorf("release %q revision %d is a diagnostic multipart stub, not a release to store", rls.Name, rls.Version)
	}

	if kubeBackend {
		if err := validateMultipartUserLabels(rls.Labels); err != nil {
			return fmt.Errorf("validate release labels: %w", err)
		}
	}

	obj, err := newStoredObject(namespace, rls, storageLabelCreatedAt)
	if err != nil {
		return fmt.Errorf("build release storage object: %w", err)
	}

	if err := s.backend.validate(obj); err != nil {
		return fmt.Errorf("validate release object %q: %w", obj.Key, err)
	}

	var write *multipartWrite

	if kubeBackend && len(obj.Body) > multipartObjectLimit {
		write, err = backend.prepareMultipart(rls, obj)
		if err != nil {
			return fmt.Errorf("prepare multipart revision for creation: %w", err)
		}
	}

	if rls.Name == "" {
		return errors.New("release name is required")
	}

	entry := metadata.entry(rls.Version)
	if entry != nil && entry.visible {
		return ErrReleaseExists
	}

	revisions := metadata.revisions()
	if revision, found := lo.Find(revisions, func(revision Metadata) bool { return revision.Deleting }); found {
		return deletingRevisionError(revision)
	}

	pruning := s.historyLimit > 0 && len(revisions) >= s.historyLimit

	var inventory multipartCleanupInventory
	if kubeBackend {
		if entry != nil && multipartPlaceholderAttempt(entry.helmHead) != "" {
			if err := s.removeRevision(ctx, rls.Name, entry.version, metadata); err != nil {
				return fmt.Errorf("discard unpublished revision %d: %w", entry.version, err)
			}
		}

		if pruning {
			if _, err := backend.getObjectMetadata(ctx, namespace, obj.Key); err == nil {
				return ErrReleaseExists
			} else if !errors.Is(err, ErrReleaseNotFound) {
				return fmt.Errorf("check that the new revision is absent: %w", err)
			}

			inventory, err = backend.snapshotCleanup(ctx, namespace, rls.Name)
			if err != nil && !errors.Is(err, errMultipartCleanupLimit) {
				return fmt.Errorf("list multipart objects before pruning: %w", err)
			}
		}

		leftovers := inventory
		if leftovers == nil {
			own, err := backend.multipartMetadata(ctx, namespace, rls.Name, rls.Version)
			if err != nil {
				return fmt.Errorf("check revision %d for existing multipart objects: %w", rls.Version, err)
			}

			leftovers = multipartCleanupInventory{strconv.Itoa(rls.Version): own}
		}

		// Parts are deleted after their head, so an interrupted deletion leaves parts without a head.
		for label, objects := range leftovers {
			if version, err := strconv.Atoi(label); err != nil || metadata.entry(version) != nil {
				continue
			}

			parts := leftoverParts(objects)
			for _, obj := range parts {
				if err := backend.deleteMultipartObject(ctx, obj); err != nil {
					return fmt.Errorf("delete leftover part %q of release %q: %w", obj.Key, rls.Name, err)
				}
			}

			if len(parts) > 0 {
				log.FromContext(ctx).Debug(ctx, "Removed %d leftover parts of revision %s of release %q", len(parts), label, rls.Name)
			}
		}
	}

	if pruning {
		if err := s.removeOldestRevisions(ctx, s.historyLimit-1, metadata, revisions, inventory); err != nil {
			return fmt.Errorf("prune history before storing revision: %w", err)
		}
	}

	if write != nil {
		head, err := backend.publishMultipart(ctx, write, nil)
		if err != nil {
			return fmt.Errorf("publish multipart revision: %w", err)
		}

		if err := metadata.recordRevision(head, write.state); err != nil {
			return fmt.Errorf("record published multipart revision: %w", err)
		}
	} else {
		if err := s.backend.create(ctx, obj); err != nil {
			return fmt.Errorf("create release object %q (namespace: %q): %w", obj.Key, namespace, err)
		}

		if kubeBackend && !storedOrdinaryHeadMatches(obj, rel, namespace) {
			return fmt.Errorf("stored object %q does not match created revision %d", obj.Key, rls.Version)
		}

		if err := metadata.recordRevision(obj, nil); err != nil {
			return fmt.Errorf("record stored revision: %w", err)
		}

		if entry := metadata.entry(rls.Version); entry != nil {
			entry.ordinaryObserved = true
		}
	}

	return nil
}

func (s *ReleaseStorage) createRevision(ctx context.Context, rel helmrel.Accessor, metadata *historyMetadata) error {
	if err := metadata.require(rel.Name()); err != nil {
		return fmt.Errorf("check history before creating revision: %w", err)
	}

	if err := s.create(ctx, rel, metadata); err != nil {
		return fmt.Errorf("store revision %d: %w", rel.Version(), err)
	}

	return nil
}

func (s *ReleaseStorage) deleteRevision(ctx context.Context, name string, version int, metadata *historyMetadata, inventory multipartCleanupInventory) error {
	namespace, err := s.requireNamespace()
	if err != nil {
		return fmt.Errorf("get namespace for revision deletion: %w", err)
	}

	if backend, ok := s.backend.(*kubeStorageBackend); ok {
		if err := backend.deleteRevision(ctx, namespace, name, version, metadata, inventory); err != nil {
			return fmt.Errorf("delete release %s/%s revision %d: %w", namespace, name, version, err)
		}
	} else if err := s.backend.delete(ctx, namespace, storageKey(name, version)); err != nil {
		return fmt.Errorf("delete release object %q (namespace: %q): %w", storageKey(name, version), namespace, err)
	}

	return nil
}

func (s *ReleaseStorage) listedRevision(ctx context.Context, obj *storedObject) (Metadata, bool, error) {
	if _, ok := s.backend.(*kubeStorageBackend); ok {
		return listedHeadRevision(ctx, obj)
	}

	revision, ok, err := revisionFromStoredObject(obj)
	if err != nil {
		log.FromContext(ctx).Error(ctx, "Skipped storage object: %s", err)
	}

	return revision, ok, nil
}

func (s *ReleaseStorage) readableRevisions(ctx context.Context, namespace, name string) ([]revisionHead, error) {
	objects, err := s.backend.listMetadata(ctx, namespace, name, false)
	if err != nil {
		return nil, fmt.Errorf("list storage metadata of release %q (namespace: %q): %w", name, namespace, err)
	}

	byVersion := make(map[int]revisionHead, len(objects))
	for _, obj := range objects {
		revision, ok, err := s.listedRevision(ctx, obj)
		if err != nil {
			return nil, fmt.Errorf("select revisions of release %q: %w", name, err)
		}

		if ok {
			byVersion[revision.Version] = revisionHead{metadata: revision, object: obj}
		}
	}

	heads := lo.Values(byVersion)
	sort.Slice(heads, func(i, j int) bool { return heads[i].metadata.Version < heads[j].metadata.Version })

	return heads, nil
}

func (s *ReleaseStorage) removeOldestRevisions(ctx context.Context, maximum int, metadata *historyMetadata, revisions []Metadata, inventory multipartCleanupInventory) error {
	if len(revisions) <= maximum {
		return nil
	}

	lastDeployed, _, lastDeployedFound := lo.FindLastIndexOf(revisions, func(revision Metadata) bool {
		return !revision.Deleting && revision.Status == helmreleasecommon.StatusDeployed.String()
	})

	var toDelete []Metadata
	for _, revision := range revisions {
		if len(revisions)-len(toDelete) == maximum {
			break
		}

		if lastDeployedFound && revision.Version == lastDeployed.Version {
			continue
		}

		toDelete = append(toDelete, revision)
	}

	if lastDeployedFound && lo.SomeBy(toDelete, func(r Metadata) bool { return r.Status == helmreleasecommon.StatusDeployed.String() }) {
		if backend, ok := s.backend.(*kubeStorageBackend); ok {
			head := metadata.head(lastDeployed.Namespace, lastDeployed.Version)
			if _, _, err := backend.loadHistoryState(ctx, head, lastDeployed, metadata); err != nil {
				return fmt.Errorf("verify deployed revision %d before pruning: %w", lastDeployed.Version, err)
			}
		}
	}

	for _, revision := range toDelete {
		if err := s.deleteRevision(ctx, metadata.name, revision.Version, metadata, inventory); err != nil && !errors.Is(err, ErrReleaseNotFound) {
			return fmt.Errorf("prune revision %d: %w", revision.Version, err)
		}

		metadata.deleteRevision(revision.Version)
	}

	return nil
}

func (s *ReleaseStorage) removeRevision(ctx context.Context, name string, version int, metadata *historyMetadata) error {
	if err := metadata.require(name); err != nil {
		return fmt.Errorf("check history before deleting revision: %w", err)
	}

	if err := s.deleteRevision(ctx, name, version, metadata, nil); err != nil {
		return fmt.Errorf("delete revision %d from history: %w", version, err)
	}

	metadata.deleteRevision(version)

	return nil
}

func (s *ReleaseStorage) requireNamespace() (string, error) {
	if s.namespace == "" {
		return "", errors.New("release storage namespace is required")
	}

	return s.namespace, nil
}

func (s *ReleaseStorage) revisionSnapshot(ctx context.Context, name string) ([]*storedObject, error) {
	namespace, err := s.requireNamespace()
	if err != nil {
		return nil, fmt.Errorf("get namespace for revision history: %w", err)
	}

	if name == "" {
		return nil, errors.New("release name is required")
	}

	return s.backend.listMetadata(ctx, namespace, name, true)
}

func (s *ReleaseStorage) revisionSummary(ctx context.Context, revision Metadata, obj *storedObject) MetadataWithSummary {
	revision, summary, err := s.storedSummary(ctx, revision, obj)
	if err != nil {
		return MetadataWithSummary{Metadata: revision, DecodeErr: err}
	}

	return metadataWithSummary(revision, summary)
}

// storedSummary decodes the body summary of a stored object, verifying an ordinary Kubernetes head
// against the revision. A revision found being deleted fails with ErrRevisionDeleting and is
// returned marked so.
func (s *ReleaseStorage) storedSummary(ctx context.Context, revision Metadata, obj *storedObject) (Metadata, *ReleaseSummary, error) {
	backend, kubernetes := s.backend.(*kubeStorageBackend)
	if kubernetes && obj.deleting && !revision.Deleting {
		revision.Deleting, revision.deletingObject = true, obj.Key
	}

	if kubernetes && revision.Deleting {
		return revision, nil, deletingRevisionError(revision)
	}

	summary, multipart, err := decodeStoredSummary(obj, kubernetes)
	if err != nil {
		return revision, nil, err
	}

	if kubernetes && !multipart {
		if err := backend.checkOrdinaryHead(ctx, obj, revision); err != nil {
			return revision, nil, err
		}
	}

	return revision, summary, nil
}

func (s *ReleaseStorage) updateOrdinaryRevisionState(ctx context.Context, head *storedObject, rel helmrel.Accessor, metadata *historyMetadata) error {
	rls, err := ReleaserToV1Release(rel.Releaser())
	if err != nil {
		return fmt.Errorf("convert ordinary release: %w", err)
	}

	if rls.Manifest == multipartManifest {
		return fmt.Errorf("%w: multipart stub supplied for ordinary head %q", ErrReleaseUndecodable, head.Key)
	}

	var obj *storedObject

	backend, kubernetes := s.backend.(*kubeStorageBackend)
	if kubernetes {
		obj = revisionHeadWithStatus(head, rel.Status())

		candidate, info := *rls, *rls.Info

		candidate.Info, candidate.Labels = &info, obj.Labels
		if obj.Annotations[storageAnnotationReleaseVersion] == storageAnnotationReleaseVersionV1 {
			info.Annotations = obj.Annotations
		}

		obj.Body, err = encodeRelease(&candidate)
	} else {
		obj, err = newStoredObject(s.namespace, rls, storageLabelModifiedAt)
	}

	if err != nil {
		return fmt.Errorf("prepare ordinary head %q: %w", head.Key, err)
	}

	if obj.Labels[multipartRoleLabel] == multipartHeadRole {
		delete(obj.Labels, multipartRoleLabel)
	}

	if err := s.backend.validate(obj); err != nil {
		return fmt.Errorf("validate release object %q: %w", obj.Key, err)
	}

	if kubernetes && len(obj.Body) > multipartObjectLimit {
		return backend.promoteOrdinaryRevision(ctx, obj, metadata)
	}

	if err := s.backend.update(ctx, obj); err != nil {
		return fmt.Errorf("update release object %q (namespace: %q): %w", obj.Key, obj.Namespace, err)
	}

	if kubernetes && !storedOrdinaryHeadMatches(obj, rel, s.namespace) {
		return fmt.Errorf("stored object %q does not match updated revision %d", obj.Key, rel.Version())
	}

	if err := metadata.recordRevision(obj, nil); err != nil {
		return fmt.Errorf("record stored revision: %w", err)
	}

	metadata.entry(rel.Version()).ordinaryObserved = true

	return nil
}

func (b *kubeStorageBackend) promoteOrdinaryRevision(ctx context.Context, obj *storedObject, metadata *historyMetadata) error {
	rls, err := ordinaryReleaseForPromotion(obj)
	if err != nil {
		return fmt.Errorf("decode ordinary revision for multipart replacement: %w", err)
	}

	obj.Annotations = maps.Clone(rls.Info.Annotations)

	current, err := b.getObjectMetadata(ctx, obj.Namespace, obj.Key)
	if err != nil {
		return fmt.Errorf("read metadata before promoting %q: %w", obj.Key, err)
	}

	if !sameHistoryObject(obj, current) {
		err := apierrors.NewConflict(b.gvr().GroupResource(), obj.Key, errors.New("release changed since the revision was read"))

		return fmt.Errorf("replace ordinary revision with a multipart one: %w", err)
	}

	write, err := b.prepareMultipart(rls, obj)
	if err != nil {
		return fmt.Errorf("prepare multipart replacement: %w", err)
	}

	head, err := b.publishMultipart(ctx, write, obj)
	if err != nil {
		return fmt.Errorf("replace ordinary revision with a multipart one: %w", err)
	}

	return metadata.recordRevision(head, write.state)
}

func ReleaserToV1Release(releaser helmrel.Releaser) (*helmrelease.Release, error) {
	switch r := releaser.(type) {
	case *helmrelease.Release:
		return r, nil
	case *v2release.Release:
		v1rel, err := v2ReleaseToV1Release(r)
		if err != nil {
			return nil, fmt.Errorf("convert v2 release to v1 release: %w", err)
		}

		return v1rel, nil
	default:
		return nil, fmt.Errorf("unexpected release type: %T", releaser)
	}
}

func ReleaserVersion(releaser helmrel.Releaser) string {
	switch releaser.(type) {
	case *helmrelease.Release:
		return ReleaseVersionV1
	case *v2release.Release:
		return ReleaseVersionV2
	default:
		panic(fmt.Sprintf("unexpected release type: %T", releaser))
	}
}

// storedOrdinaryHeadMatches tells whether an object returned by the API server, possibly changed by
// admission, is still listed and parsed as the given revision.
func storedOrdinaryHeadMatches(obj *storedObject, rel helmrel.Accessor, namespace string) bool {
	return obj.Labels[storageLabelOwner] == storageOwner && obj.Labels[storageLabelName] == rel.Name() &&
		obj.Labels[storageLabelVersion] == strconv.Itoa(rel.Version()) && obj.Namespace == namespace && obj.Key == storageKey(rel.Name(), rel.Version())
}

func v2ReleaseToV1Release(rel *v2release.Release) (*helmrelease.Release, error) {
	data, err := json.Marshal(rel)
	if err != nil {
		return nil, fmt.Errorf("marshal v2 release: %w", err)
	}

	v1rel := &helmrelease.Release{}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()

	if err := decoder.Decode(v1rel); err != nil {
		return nil, fmt.Errorf("unmarshal into v1 release: %w", err)
	}

	v1rel.Labels = rel.Labels

	return v1rel, nil
}
