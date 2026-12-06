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

	ErrRevisionUnpublished = errors.New("release: payload was not published")
	ErrRevisionDeleting    = errors.New("release: revision is being deleted")
	ErrReleaseExists       = errors.New("release: already exists")
	ErrReleaseNotFound     = errors.New("release: not found")
	ErrReleaseUndecodable  = errors.New("release: stored body cannot be decoded")

	errUnconfirmedHistoryMutation = errors.New("release mutation was not fully confirmed")
)

// ReleaseStorager requires callers to serialize mutations of a release.
// Disabling the action lock requires equivalent external serialization.
type ReleaseStorager interface {
	LoadRevision(ctx context.Context, revision Revision, opts LoadRevisionOptions) (*RevisionData, error)
	UpdateLabels(ctx context.Context, name string, version int, labels map[string]string) error
	FinalizeUninstall(ctx context.Context, name string) error
	// LoadRevisionSummary fails with ErrReleaseUndecodable on an undecodable body.
	LoadRevisionSummary(ctx context.Context, revision Revision) (*ReleaseSummary, error)
	// Revisions reads no bodies; sorted by version.
	Revisions(ctx context.Context, name string) ([]Revision, error)
	// LatestRevisions reads no bodies; sorted by namespace and name.
	LatestRevisions(ctx context.Context, opts LatestRevisionsOptions) ([]Revision, error)
	// ListLatestSummaries streams bodies and keeps only summaries; sorted by namespace and name.
	ListLatestSummaries(ctx context.Context, opts ListLatestSummariesOptions) ([]RevisionSummary, error)
	// ListRevisionSummaries returns summaries sorted by version. A nil slice means no revisions were found.
	// With a limit, revisions pruned after selection are omitted, so a successful selection can return an empty, non-nil slice.
	ListRevisionSummaries(ctx context.Context, name string, opts ListRevisionSummariesOptions) ([]RevisionSummary, error)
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

func (s *ReleaseStorage) LatestRevisions(ctx context.Context, opts LatestRevisionsOptions) ([]Revision, error) {
	if backend, ok := s.backend.(*kubeStorageBackend); ok {
		return s.latestKubeRevisions(ctx, backend, opts)
	}

	selector, err := labels.Parse(opts.LabelSelector)
	if err != nil {
		return nil, fmt.Errorf("parse release label selector: %w", err)
	}

	latest := map[string]Revision{}
	if err := s.backend.scanLatestCandidates(ctx, s.namespace, selector, false, !opts.SkipAnnotations, func(obj *storedObject) error {
		revision, ok, err := revisionFromStoredObject(obj)
		if err != nil {
			log.Default.Error(ctx, "Skipped storage object: %s", err)

			return nil
		}

		if !ok {
			return nil
		}

		id := revision.Namespace + "/" + revision.Name
		if current, found := latest[id]; found && current.Version >= revision.Version {
			return nil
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

func (s *ReleaseStorage) ListLatestSummaries(ctx context.Context, opts ListLatestSummariesOptions) ([]RevisionSummary, error) {
	if backend, ok := s.backend.(*kubeStorageBackend); ok {
		return backend.listLatestSummaries(ctx, s.namespace, opts)
	}

	selector, err := labels.Parse(opts.LabelSelector)
	if err != nil {
		return nil, fmt.Errorf("parse release label selector: %w", err)
	}

	latest := map[string]RevisionSummary{}

	var (
		candidate         *storedObject
		candidateRevision Revision
	)

	// Only one raw body, the current candidate, is retained at a time.
	summarize := func() {
		if candidate == nil {
			return
		}

		summary, decodeErr := decodeStoredSummary(candidate)
		latest[candidateRevision.Namespace+"/"+candidateRevision.Name] = RevisionSummary{
			DecodeErr: decodeErr,
			Revision:  candidateRevision,
			Summary:   summary,
		}
		candidate = nil
	}

	if err := s.backend.scanLatestCandidates(ctx, s.namespace, selector, true, true, func(obj *storedObject) error {
		revision, ok, err := revisionFromStoredObject(obj)
		if err != nil {
			log.Default.Error(ctx, "Skipped storage object: %s", err)

			return nil
		}

		if !ok {
			return nil
		}

		id := revision.Namespace + "/" + revision.Name
		if candidate != nil && id != candidateRevision.Namespace+"/"+candidateRevision.Name {
			summarize()
		}

		// Revisions of a release may be non-adjacent; an older one never replaces a newer one.
		if current, found := latest[id]; found && revision.Version <= current.Revision.Version {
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
		if result[i].Revision.Namespace != result[j].Revision.Namespace {
			return result[i].Revision.Namespace < result[j].Revision.Namespace
		}

		return result[i].Revision.Name < result[j].Revision.Name
	})

	return result, nil
}

func (s *ReleaseStorage) ListRevisionSummaries(ctx context.Context, name string, opts ListRevisionSummariesOptions) ([]RevisionSummary, error) {
	namespace, err := s.requireNamespace()
	if err != nil {
		return nil, err
	}

	if name == "" {
		return nil, errors.New("release name is required")
	}

	if backend, ok := s.backend.(*kubeStorageBackend); ok {
		return backend.listRevisionSummaries(ctx, namespace, name, opts)
	}

	var (
		result   []RevisionSummary
		versions []int
	)

	if opts.Limit > 0 {
		revisions, err := s.readableRevisions(ctx, namespace, name)
		if err != nil {
			return nil, err
		}

		if len(revisions) == 0 {
			return nil, nil
		}

		if len(revisions) > opts.Limit {
			revisions = revisions[len(revisions)-opts.Limit:]
		}

		versions = lo.Map(revisions, func(revision Revision, _ int) int { return revision.Version })
		result = make([]RevisionSummary, 0, len(versions))
	}

	if err := s.backend.listWithBodies(ctx, namespace, name, versions, func(obj *storedObject) error {
		revision, ok, err := revisionFromStoredObject(obj)
		if err != nil {
			log.Default.Error(ctx, "Skipped storage object of release %q: %s", name, err)

			return nil
		}

		if !ok {
			return nil
		}

		summary, decodeErr := decodeStoredSummary(obj)
		result = append(result, RevisionSummary{
			DecodeErr: decodeErr,
			Revision:  revision,
			Summary:   summary,
		})

		return nil
	}); err != nil {
		return nil, fmt.Errorf("list release objects of release %q (namespace: %q): %w", name, namespace, err)
	}

	sort.Slice(result, func(i, j int) bool {
		return result[i].Revision.Version < result[j].Revision.Version
	})

	return result, nil
}

func (s *ReleaseStorage) LoadRevisionSummary(ctx context.Context, revision Revision) (*ReleaseSummary, error) {
	if revision.Namespace == "" {
		return nil, fmt.Errorf("load revision %d of release %q: namespace is required", revision.Version, revision.Name)
	}

	if revision.Deleting {
		return nil, deletingRevisionError(revision)
	}

	key := storageKey(revision.Name, revision.Version)

	if backend, ok := s.backend.(*kubeStorageBackend); ok {
		readHead := backend.get
		if revision.Multipart {
			readHead = backend.getObjectMetadata
		}

		obj, err := readHead(ctx, revision.Namespace, key)
		if err != nil {
			return nil, fmt.Errorf("read release %s/%s revision %d head %q: %w", revision.Namespace, revision.Name, revision.Version, key, err)
		}

		if multipartPlaceholderAttempt(obj) != "" {
			return nil, ErrReleaseNotFound
		}

		stateObj, state, err := backend.linkedMultipartState(ctx, obj, revision)
		if err != nil {
			return nil, fmt.Errorf("read multipart state for revision summary: %w", err)
		}

		if state != nil {
			return &ReleaseSummary{Annotations: maps.Clone(stateObj.Annotations), Chart: state.ChartSummary, DeployedAt: state.Info.LastDeployed}, nil
		}

		var body *storedObject
		if !revision.Multipart {
			body = obj
		}

		summary, err := backend.summarizeLogicalObject(ctx, obj, body)
		if err != nil {
			return nil, fmt.Errorf("summarize release object %q: %w", key, err)
		}

		return summary.Summary, summary.DecodeErr
	}

	obj, err := s.backend.get(ctx, revision.Namespace, key)
	if err != nil {
		return nil, fmt.Errorf("get release object %q (namespace: %q): %w", key, revision.Namespace, err)
	}

	return decodeStoredSummary(obj)
}

func (s *ReleaseStorage) Revisions(ctx context.Context, name string) ([]Revision, error) {
	objects, _, err := s.revisionSnapshot(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("load revision metadata for release %q: %w", name, err)
	}

	return objectRevisions(ctx, objects, true, true)
}

func (s *ReleaseStorage) UpdateLabels(ctx context.Context, name string, version int, labels map[string]string) error {
	namespace, err := s.requireNamespace()
	if err != nil {
		return fmt.Errorf("get namespace for release label update: %w", err)
	}

	revision := Revision{Name: name, Namespace: namespace, Version: version}

	return s.updateRevisionMetadata(ctx, revision, revisionMetadataUpdate{labels: labels}, nil)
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

	obj, err := newStoredObject(namespace, rls, storageLabelCreatedAt)
	if err != nil {
		return fmt.Errorf("build release storage object: %w", err)
	}

	if err := s.backend.validate(obj); err != nil {
		return fmt.Errorf("validate release object %q: %w", obj.Key, err)
	}

	var write *multipartWrite

	if kubeBackend && len(obj.Body) > multipartObjectLimit {
		write, err = backend.prepareMultipart(rls, obj, nil)
		if err != nil {
			return fmt.Errorf("prepare multipart revision for creation: %w", err)
		}
	}

	if rls.Name == "" {
		return errors.New("release name is required")
	}

	if err := metadata.snapshotError(); err != nil {
		return fmt.Errorf("check history before storing revision: %w", err)
	}

	entry := metadata.entry(rls.Version)
	if entry != nil && entry.visible {
		return ErrReleaseExists
	}

	if kubeBackend && entry != nil {
		if attempt := multipartPlaceholderAttempt(entry.head); attempt != "" {
			if err := backend.discardMultipartPlaceholder(ctx, entry.head); err != nil {
				return fmt.Errorf("discard placeholder for revision %d: %w", rls.Version, err)
			}

			metadata.deleteRevision(entry.version)

			if entry.state != nil && entry.state.object.Labels[multipartGenerationLabel] != attempt {
				if err := metadata.recordState(entry.state.object, nil, false); err != nil {
					return fmt.Errorf("%w: record state after discarding placeholder: %w", errUnconfirmedHistoryMutation, err)
				}
			}
		}
	}

	revisions := metadata.revisions()
	if revision, found := lo.Find(revisions, func(revision Revision) bool { return revision.Deleting }); found {
		return deletingRevisionError(revision)
	}

	pinnedVersion, rescueUID := metadata.rescueRevision()

	pruning := s.historyLimit > 0 && len(revisions) >= s.historyLimit

	hasOrphans := len(metadata.orphans()) > 0
	if kubeBackend && (hasOrphans || pruning && pinnedVersion == 0) {
		if _, err := backend.getObjectMetadata(ctx, namespace, obj.Key); err == nil {
			return ErrReleaseExists
		} else if !errors.Is(err, ErrReleaseNotFound) {
			return fmt.Errorf("check that the new revision is absent: %w", err)
		}
	}

	var inventory multipartCleanupInventory
	if kubeBackend && (hasOrphans || pruning) {
		inventory, err = backend.snapshotCleanup(ctx, namespace, rls.Name)
		if err != nil && !errors.Is(err, errMultipartCleanupLimit) {
			return fmt.Errorf("list multipart objects for cleanup: %w", err)
		}
	}

	if hasOrphans {
		if err := backend.removeOrphanStates(ctx, metadata, rescueUID, inventory); err != nil {
			return fmt.Errorf("remove orphan multipart states: %w", err)
		}
	}

	prune := func(inventory multipartCleanupInventory) error {
		if s.historyLimit > 0 {
			if err := s.removeOldestRevisions(ctx, s.historyLimit-1, metadata, revisions, pinnedVersion, inventory); err != nil {
				return fmt.Errorf("remove oldest revisions of release %q: %w", rls.Name, err)
			}
		}

		return nil
	}
	if pinnedVersion == 0 {
		if err := prune(inventory); err != nil {
			return fmt.Errorf("prune history before storing revision: %w", err)
		}
	}

	submitted := obj.Body
	if write != nil {
		if _, err := backend.discardStagedRevision(ctx, namespace, rls.Name, rls.Version, nil, metadata, inventory); err != nil {
			return fmt.Errorf("discard staged revision before publication: %w", err)
		}

		head, err := backend.publishMultipart(ctx, write, nil, metadata)
		if err != nil {
			return fmt.Errorf("publish multipart revision: %w", err)
		}

		if err := metadata.recordRevision(head, write.object); err != nil {
			return fmt.Errorf("%w: record published multipart revision: %w", errUnconfirmedHistoryMutation, err)
		}
	} else {
		if err := s.backend.create(ctx, obj); err != nil {
			if kubeBackend && !errors.Is(err, ErrReleaseExists) {
				err = unresolvedHistoryWrite(err)
			}

			return fmt.Errorf("create release object %q (namespace: %q): %w", obj.Key, namespace, err)
		}

		if kubeBackend && !storedOrdinaryHeadMatches(obj, rls, namespace) {
			return fmt.Errorf("stored object %q does not match created revision %d", obj.Key, rls.Version)
		}

		if err := metadata.recordRevision(obj, nil); err != nil {
			return fmt.Errorf("%w: record stored revision: %w", errUnconfirmedHistoryMutation, err)
		}

		if entry := metadata.entry(rls.Version); entry != nil {
			entry.ordinaryObserved = true
			entry.ordinaryPayloadChanged = !bytes.Equal(submitted, obj.Body)
		}
	}

	if pinnedVersion != 0 {
		return prune(nil)
	}

	return nil
}

func (s *ReleaseStorage) deleteRevision(ctx context.Context, name string, version int, metadata *historyMetadata, inventory multipartCleanupInventory) error {
	namespace, err := s.requireNamespace()
	if err != nil {
		return fmt.Errorf("get namespace for revision deletion: %w", err)
	}

	if backend, ok := s.backend.(*kubeStorageBackend); ok {
		if err := backend.deleteRevision(ctx, namespace, name, version, false, metadata, inventory); err != nil {
			return fmt.Errorf("delete release %s/%s revision %d (state %q): %w", namespace, name, version, multipartStateName(name, version), err)
		}
	} else if err := s.backend.delete(ctx, namespace, storageKey(name, version)); err != nil {
		return fmt.Errorf("delete release object %q (namespace: %q): %w", storageKey(name, version), namespace, err)
	}

	return nil
}

func (s *ReleaseStorage) readableRevisions(ctx context.Context, namespace, name string) ([]Revision, error) {
	objects, err := s.backend.listMetadata(ctx, namespace, name, false)
	if err != nil {
		return nil, fmt.Errorf("list storage metadata of release %q (namespace: %q): %w", name, namespace, err)
	}

	return objectRevisions(ctx, objects, false, false)
}

func (s *ReleaseStorage) removeOldestRevisions(ctx context.Context, maximum int, metadata *historyMetadata, revisions []Revision, pinnedVersion int, inventory multipartCleanupInventory) error {
	if len(revisions) <= maximum {
		return nil
	}

	lastDeployed, _, lastDeployedFound := lo.FindLastIndexOf(revisions, func(revision Revision) bool {
		return !revision.PayloadAbsent && !revision.Deleting && revision.Status == helmreleasecommon.StatusDeployed.String()
	})

	var toDelete []Revision
	for _, revision := range revisions {
		if len(revisions)-len(toDelete) == maximum {
			break
		}

		if revision.Version == pinnedVersion || lastDeployedFound && revision.Version == lastDeployed.Version {
			continue
		}

		toDelete = append(toDelete, revision)
	}

	for _, revision := range toDelete {
		if err := s.deleteRevision(ctx, metadata.name, revision.Version, metadata, inventory); err != nil && !errors.Is(err, ErrReleaseNotFound) {
			return fmt.Errorf("prune revision %d: %w", revision.Version, err)
		}

		metadata.deleteRevision(revision.Version)
	}

	return nil
}

func (s *ReleaseStorage) requireNamespace() (string, error) {
	if s.namespace == "" {
		return "", errors.New("release storage namespace is required")
	}

	return s.namespace, nil
}

func (s *ReleaseStorage) revisionSnapshot(ctx context.Context, name string) ([]*storedObject, []*storedObject, error) {
	namespace, err := s.requireNamespace()
	if err != nil {
		return nil, nil, fmt.Errorf("get namespace for revision history: %w", err)
	}

	if name == "" {
		return nil, nil, errors.New("release name is required")
	}

	var objects, orphans []*storedObject
	if b, ok := s.backend.(*kubeStorageBackend); ok {
		objects, orphans, err = b.logicalRevisionObjects(ctx, namespace, name, "")
	} else {
		objects, err = s.backend.listMetadata(ctx, namespace, name, true)
	}

	if err != nil {
		return nil, nil, fmt.Errorf("list revision metadata for release %q: %w", name, err)
	}

	return objects, orphans, nil
}

func (s *ReleaseStorage) updateOrdinaryRelease(ctx context.Context, rls *helmrelease.Release, obj, predecessor *storedObject, metadata *historyMetadata) error {
	if err := s.backend.validate(obj); err != nil {
		return fmt.Errorf("validate release object %q: %w", obj.Key, err)
	}

	if backend, ok := s.backend.(*kubeStorageBackend); ok && len(obj.Body) > multipartObjectLimit {
		if predecessor != nil && len(predecessor.Body) > 0 {
			obj.Annotations = maps.Clone(rls.Info.Annotations)
		} else {
			current, err := backend.get(ctx, obj.Namespace, obj.Key)
			if err != nil {
				return fmt.Errorf("get release object %q (namespace: %q): %w", obj.Key, obj.Namespace, err)
			}

			if predecessor != nil && !sameHistoryObject(predecessor, current) {
				err := apierrors.NewConflict(backend.gvr().GroupResource(), obj.Key, errors.New("release changed since the revision was read"))

				return fmt.Errorf("replace ordinary revision with a multipart one: %w", err)
			}

			predecessor = current
		}

		write, err := backend.prepareMultipart(rls, obj, &multipartPredecessor{
			UID:             predecessor.UID,
			ResourceVersion: predecessor.ResourceVersion,
		})
		if err != nil {
			return fmt.Errorf("prepare multipart replacement: %w", err)
		}

		predecessor, err = backend.discardStagedRevision(ctx, obj.Namespace, rls.Name, rls.Version, predecessor, metadata, nil)
		if err != nil {
			return fmt.Errorf("discard staged revision before replacement: %w", err)
		}

		if write.state.Predecessor.ResourceVersion != predecessor.ResourceVersion {
			write.state.Predecessor.ResourceVersion = predecessor.ResourceVersion

			write.object, err = multipartStateObject(write.state, write.object)
			if err != nil {
				return fmt.Errorf("rebuild state with updated predecessor: %w", err)
			}
		}

		head, err := backend.publishMultipart(ctx, write, predecessor, metadata)
		if err != nil {
			return fmt.Errorf("replace ordinary revision with a multipart one: %w", err)
		}

		if metadata != nil {
			if err := metadata.recordRevision(head, write.object); err != nil {
				return fmt.Errorf("%w: record published multipart revision: %w", errUnconfirmedHistoryMutation, err)
			}
		}

		return nil
	}

	submitted := obj.Body
	if err := s.backend.update(ctx, obj); err != nil {
		if _, ok := s.backend.(*kubeStorageBackend); ok {
			err = unresolvedHistoryWrite(err)
		}

		return fmt.Errorf("update release object %q (namespace: %q): %w", obj.Key, obj.Namespace, err)
	}

	if _, ok := s.backend.(*kubeStorageBackend); ok && !storedOrdinaryHeadMatches(obj, rls, s.namespace) {
		return fmt.Errorf("stored object %q does not match updated revision %d", obj.Key, rls.Version)
	}

	if metadata != nil {
		if err := metadata.recordRevision(obj, nil); err != nil {
			return fmt.Errorf("%w: record stored revision: %w", errUnconfirmedHistoryMutation, err)
		}

		if entry := metadata.entry(rls.Version); entry != nil && !bytes.Equal(submitted, obj.Body) {
			entry.ordinaryPayloadChanged = true
		}
	}

	return nil
}

// storedOrdinaryHeadMatches tells whether an object returned by the API server, possibly changed by
// admission, is still listed and parsed as the given revision.
func storedOrdinaryHeadMatches(obj *storedObject, rls *helmrelease.Release, namespace string) bool {
	return obj.Labels[storageLabelOwner] == storageOwner && obj.Labels[storageLabelName] == rls.Name &&
		obj.Labels[storageLabelVersion] == strconv.Itoa(rls.Version) && obj.Namespace == namespace && obj.Key == storageKey(rls.Name, rls.Version)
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
