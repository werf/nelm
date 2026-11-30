package release

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"

	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/labels"

	kdutil "github.com/werf/kubedog/pkg/dyntracker/util"
	"github.com/werf/nelm/v2/pkg/common"
	v2release "github.com/werf/nelm/v2/pkg/helm/intern/release/v2"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/kube"
	"github.com/werf/nelm/v2/pkg/log"
	"github.com/werf/nelm/v2/pkg/util"
)

const (
	ReleaseVersionV1 = "v1"
	ReleaseVersionV2 = "v2"
)

var (
	_ ReleaseStorager = (*releaseStorage)(nil)

	ErrRevisionUnpublished        = errors.New("release: payload was not published")
	ErrRevisionDeleting           = errors.New("release: revision is being deleted")
	ErrReleaseExists              = errors.New("release: already exists")
	ErrReleaseNotFound            = errors.New("release: not found")
	ErrReleaseUndecodable         = errors.New("release: stored body cannot be decoded")
	errUnconfirmedHistoryMutation = errors.New("release mutation was not fully confirmed")
)

// ReleaseStorager requires callers to serialize mutations of a release.
// Disabling the action lock requires equivalent external serialization.
type ReleaseStorager interface {
	CheckMutation(ctx context.Context, name string, opts CheckMutationOptions) (CheckMutationResult, error)
	LoadRevision(ctx context.Context, revision Revision, opts LoadRevisionOptions) (*RevisionData, error)
	UpdateRevisionState(ctx context.Context, revision Revision, state RevisionState, opts UpdateRevisionStateOptions) error
	Create(ctx context.Context, rel helmrel.Accessor) error
	Update(ctx context.Context, rel helmrel.Accessor) error
	UpdateLabels(ctx context.Context, name string, version int, labels map[string]string) error
	Delete(ctx context.Context, name string, version int) error
	FinalizeUninstall(ctx context.Context, name string) error
	// GetRelease returns the decoded revision; version 0 means the latest one.
	GetRelease(ctx context.Context, name string, version int) (helmrel.Accessor, error)
	// LoadRevisionSummary fails with ErrReleaseUndecodable on an undecodable body.
	LoadRevisionSummary(ctx context.Context, revision Revision) (*ReleaseSummary, error)
	// Revisions reads no bodies; sorted by version.
	Revisions(ctx context.Context, name string) ([]Revision, error)
	// LatestRevisions reads no bodies; sorted by namespace and name.
	LatestRevisions(ctx context.Context, opts LatestRevisionsOptions) ([]Revision, error)
	// ListLatestSummaries streams bodies and keeps only summaries; sorted by namespace and name.
	ListLatestSummaries(ctx context.Context, opts ListLatestSummariesOptions) ([]RevisionSummary, error)
	// ListRevisionSummaries streams bodies and keeps only summaries; sorted by version.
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
	// SnapshotRelease enables a metadata snapshot for this release on Kubernetes,
	// starting with the first Revisions call. Use a new storage per command.
	SnapshotRelease string
}

type releaseStorage struct {
	backend         storageBackend
	historyLimit    int
	namespace       string
	snapshotRelease string
	metadata        *kdutil.Concurrent[*historyMetadata]
	revisionCaches  *kdutil.Concurrent[map[int]*kdutil.Concurrent[*revisionCache]]
}

func newReleaseStorage(namespace string, backend storageBackend, historyLimit int) *releaseStorage {
	return &releaseStorage{
		backend:      backend,
		historyLimit: historyLimit,
		namespace:    namespace,
	}
}

func (s *releaseStorage) Create(ctx context.Context, rel helmrel.Accessor) error {
	return s.withHistoryMetadata(rel.Name(), func(metadata *historyMetadata) error {
		if metadata == nil || !metadata.loaded {
			return s.create(ctx, rel, nil)
		}

		if metadata.mutationErr != nil {
			return fmt.Errorf("cannot create another revision after a storage error; retry the command: %w", metadata.mutationErr)
		}

		err := s.create(ctx, rel, metadata)
		if err != nil {
			metadata.mutationErr = err
		}

		return err
	})
}

func (s *releaseStorage) Delete(ctx context.Context, name string, version int) error {
	return s.withHistoryMetadata(name, func(metadata *historyMetadata) error {
		if metadata == nil || !metadata.loaded {
			return s.deleteRevision(ctx, name, version, nil, nil)
		}

		if err := s.deleteRevision(ctx, name, version, metadata, nil); err != nil {
			return err
		}

		metadata.deleteRevision(s.namespace, version)
		s.forgetRevisionCache(s.namespace, name, version)

		return nil
	})
}

func (s *releaseStorage) GetRelease(ctx context.Context, name string, version int) (helmrel.Accessor, error) {
	namespace, err := s.requireNamespace()
	if err != nil {
		return nil, err
	}

	if name == "" {
		return nil, errors.New("release name is required")
	}

	if version != 0 {
		return s.loadFullRevision(ctx, Revision{Name: name, Namespace: namespace, Version: version})
	}

	// A concurrent install may prune the latest revision before it is read.
	for attempt := 0; ; attempt++ {
		revisions, err := s.readableRevisions(ctx, namespace, name)
		if err != nil {
			return nil, err
		}

		if len(revisions) == 0 {
			return nil, ErrReleaseNotFound
		}

		revision := revisions[len(revisions)-1]
		if revision.Deleting {
			return nil, deletingRevisionError(revision)
		}

		rel, err := s.loadFullRevision(ctx, revision)

		if err == nil || !errors.Is(err, ErrReleaseNotFound) || attempt > 0 {
			return rel, err
		}
	}
}

func (s *releaseStorage) LatestRevisions(ctx context.Context, opts LatestRevisionsOptions) ([]Revision, error) {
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

func (s *releaseStorage) ListLatestSummaries(ctx context.Context, opts ListLatestSummariesOptions) ([]RevisionSummary, error) {
	if backend, ok := s.backend.(*kubeStorageBackend); ok {
		return s.latestKubeSummaries(ctx, backend, opts)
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

func (s *releaseStorage) ListRevisionSummaries(ctx context.Context, name string, opts ListRevisionSummariesOptions) ([]RevisionSummary, error) {
	if backend, ok := s.backend.(*kubeStorageBackend); ok {
		return s.kubeRevisionSummaries(ctx, backend, name, opts)
	}

	namespace, err := s.requireNamespace()
	if err != nil {
		return nil, err
	}

	if name == "" {
		return nil, errors.New("release name is required")
	}

	var versions []int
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
	}

	var result []RevisionSummary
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

func (s *releaseStorage) LoadRevisionSummary(ctx context.Context, revision Revision) (*ReleaseSummary, error) {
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

		stateObj, state, err := backend.linkedMultipartState(ctx, obj, revision)
		if err != nil {
			return nil, err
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
			return nil, err
		}

		return summary.Summary, summary.DecodeErr
	}

	obj, err := s.backend.get(ctx, revision.Namespace, key)
	if err != nil {
		return nil, err
	}

	return decodeStoredSummary(obj)
}

func (s *releaseStorage) Revisions(ctx context.Context, name string) ([]Revision, error) {
	var revisions []Revision

	err := s.withHistoryMetadata(name, func(metadata *historyMetadata) error {
		if metadata != nil && metadata.loaded {
			if metadata.readErr != nil {
				return metadata.readErr
			}

			var err error

			revisions, err = objectRevisions(ctx, metadata.objects, true, true)

			return err
		}

		objects, orphans, err := s.revisionSnapshot(ctx, name, true)
		if err != nil {
			return err
		}

		revisions, err = objectRevisions(ctx, objects, true, true)
		if err == nil && metadata != nil {
			metadata.objects, metadata.orphans, metadata.loaded = objects, orphans, true
		}

		return err
	})

	return revisions, err
}

func (s *releaseStorage) Update(ctx context.Context, rel helmrel.Accessor) error {
	return s.withHistoryMetadata(rel.Name(), func(metadata *historyMetadata) error {
		if metadata == nil || !metadata.loaded {
			return s.update(ctx, rel, nil)
		}

		err := s.update(ctx, rel, metadata)
		metadata.recordUnconfirmedMutation(err)

		return err
	})
}

func (s *releaseStorage) UpdateLabels(ctx context.Context, name string, version int, labels map[string]string) error {
	namespace, err := s.requireNamespace()
	if err != nil {
		return err
	}

	revision := Revision{Name: name, Namespace: namespace, Version: version}

	return s.withHistoryMetadata(name, func(metadata *historyMetadata) error {
		if metadata == nil || !metadata.loaded {
			return s.updateRevisionMetadata(ctx, revision, revisionMetadataUpdate{labels: labels}, nil)
		}

		err := s.updateRevisionMetadata(ctx, revision, revisionMetadataUpdate{labels: labels}, metadata)
		metadata.recordUnconfirmedMutation(err)

		return err
	})
}

func (s *releaseStorage) enableRevisionSnapshot(name string) {
	if _, ok := s.backend.(*kubeStorageBackend); ok && name != "" {
		s.snapshotRelease = name
		s.metadata = kdutil.NewConcurrent(&historyMetadata{name: name})
		s.revisionCaches = kdutil.NewConcurrent(make(map[int]*kdutil.Concurrent[*revisionCache]))
	}
}

func (s *releaseStorage) update(ctx context.Context, rel helmrel.Accessor, metadata *historyMetadata) error {
	namespace, err := s.requireNamespace()
	if err != nil {
		return err
	}

	rls, err := ReleaserToV1Release(rel.Releaser())
	if err != nil {
		return fmt.Errorf("prepare release for storage: %w", err)
	}

	if rls.Manifest == multipartManifest {
		if _, err := multipartStubOrigin(rls); err != nil {
			return err
		}

		return fmt.Errorf("cannot update release %q revision %d from a diagnostic multipart stub", rls.Name, rls.Version)
	}

	obj, err := newStoredObject(namespace, rls, storageLabelModifiedAt)
	if err != nil {
		return err
	}

	if err := s.backend.validate(obj); err != nil {
		return fmt.Errorf("validate release object %q: %w", obj.Key, err)
	}

	if backend, ok := s.backend.(*kubeStorageBackend); ok {
		revision := revisionFromRelease(rls)
		revision.Namespace = namespace

		head, err := backend.getObjectMetadata(ctx, namespace, obj.Key)
		if err != nil {
			return err
		}

		base, state, err := backend.linkedMultipartState(ctx, head, revision)
		if err != nil {
			return err
		}

		if state != nil {
			if state.Phase != multipartPhasePublished {
				return ErrRevisionUnpublished
			}

			newHead, index, err := backend.updateMultipart(ctx, rls, obj, base, state)
			if err == nil && metadata != nil {
				metadata.recordRevision(newHead, index)
			}

			return err
		}
	}

	return s.updateOrdinaryRelease(ctx, rls, obj, nil, "", metadata)
}

func (s *releaseStorage) create(ctx context.Context, rel helmrel.Accessor, metadata *historyMetadata) error {
	namespace, err := s.requireNamespace()
	if err != nil {
		return err
	}

	rls, err := ReleaserToV1Release(rel.Releaser())
	if err != nil {
		return fmt.Errorf("prepare release for storage: %w", err)
	}

	backend, kubeBackend := s.backend.(*kubeStorageBackend)
	if kubeBackend && rls.Version <= 0 {
		return errors.New("positive revision is required")
	}

	if rls.Manifest == multipartManifest {
		return fmt.Errorf("cannot create release %q revision %d from a diagnostic multipart stub", rls.Name, rls.Version)
	}

	obj, err := newStoredObject(namespace, rls, storageLabelCreatedAt)
	if err != nil {
		return err
	}

	if err := s.backend.validate(obj); err != nil {
		return fmt.Errorf("validate release object %q: %w", obj.Key, err)
	}

	var write *multipartWrite

	if kubeBackend && len(obj.Body) > multipartObjectLimit {
		if _, err := backend.getObjectMetadata(ctx, namespace, obj.Key); err == nil {
			return ErrReleaseExists
		} else if !errors.Is(err, ErrReleaseNotFound) {
			return err
		}

		write, err = backend.prepareMultipart(rls, obj, nil)
		if err != nil {
			return err
		}
	}

	if rls.Name == "" {
		return errors.New("release name is required")
	}

	if metadata == nil {
		metadata = &historyMetadata{name: rls.Name}
		if kubeBackend || s.historyLimit > 0 {
			metadata.objects, metadata.orphans, err = s.revisionSnapshot(ctx, rls.Name, false)
			if err != nil {
				return err
			}
		}
	}

	revisions, err := objectRevisions(ctx, metadata.objects, false, true)
	if err != nil {
		return err
	}

	for _, revision := range revisions {
		if revision.Deleting {
			return deletingRevisionError(revision)
		}

		if revision.Version == rls.Version {
			return ErrReleaseExists
		}
	}

	if kubeBackend && write == nil && metadata.loaded &&
		(s.historyLimit > 0 && len(revisions) >= s.historyLimit || len(metadata.orphans) > 0 || slices.ContainsFunc(metadata.objects, func(obj *storedObject) bool { return obj.head != nil })) {
		if _, err := backend.getObjectMetadata(ctx, namespace, obj.Key); err == nil {
			return ErrReleaseExists
		} else if !errors.Is(err, ErrReleaseNotFound) {
			return err
		}
	}

	rescueUID := storageRescueUID(ctx, rls.Name, rls.Version)

	pinnedVersion := 0

	protected := map[int]bool{}
	if rescueUID != "" {
		for _, obj := range slices.Concat(metadata.objects, metadata.orphans) {
			if obj.UID == rescueUID && obj.Labels[storageLabelOwner] == multipartOwner {
				pinnedVersion = lo.Must(strconv.Atoi(obj.Labels[storageLabelVersion]))
				protected[pinnedVersion] = true
			}
		}
	}

	var inventory multipartCleanupInventory
	if kubeBackend && (len(metadata.orphans) > 0 || s.historyLimit > 0 && len(revisions) >= s.historyLimit || slices.ContainsFunc(metadata.objects, func(obj *storedObject) bool {
		return canCleanMultipartGenerations(obj, rescueUID)
	})) {
		inventory, err = backend.snapshotCleanup(ctx, namespace, rls.Name)
		if err != nil && !errors.Is(err, errMultipartCleanupLimit) {
			return fmt.Errorf("list multipart objects for cleanup: %w", err)
		}
	}

	if len(metadata.orphans) > 0 {
		if err := backend.removeOrphanStates(ctx, metadata, protected, rescueUID, inventory); err != nil {
			return fmt.Errorf("remove orphan multipart states: %w", err)
		}
	}

	prune := func() error {
		if s.historyLimit > 0 {
			if err := s.removeOldestRevisions(ctx, s.historyLimit-1, metadata, revisions, protected, inventory); err != nil {
				return fmt.Errorf("remove oldest revisions of release %q: %w", rls.Name, err)
			}
		}

		return nil
	}
	if pinnedVersion == 0 {
		if err := prune(); err != nil {
			return err
		}
	}

	if kubeBackend {
		if err := s.cleanOldGenerations(ctx, backend, metadata, rescueUID, inventory); err != nil {
			return fmt.Errorf("remove old multipart generations: %w", err)
		}
	}

	submitted := obj.Body
	if write != nil {
		head, err := backend.publishMultipart(ctx, write, nil)
		if err != nil {
			return err
		}

		metadata.recordRevision(head, write.object)

		if metadata.loaded {
			rememberMultipartWrite(s.revisionCache(namespace, rls.Name, rls.Version, true), head, write.object)
		}
	} else {
		if err := s.backend.create(ctx, obj); err != nil {
			if kubeBackend && !errors.Is(err, ErrReleaseExists) {
				err = unresolvedHistoryWrite(err)
			}

			return fmt.Errorf("create release object %q (namespace: %q): %w", obj.Key, namespace, err)
		}

		if kubeBackend && (obj.Labels[storageLabelOwner] != storageOwner || obj.Labels[storageLabelName] != rls.Name ||
			obj.Labels[storageLabelVersion] != strconv.Itoa(rls.Version) || obj.Namespace != namespace || obj.Key != storageKey(rls.Name, rls.Version)) {
			return fmt.Errorf("stored object %q does not match created revision %d", obj.Key, rls.Version)
		}

		metadata.recordRevision(obj, nil)

		if metadata.loaded && bytes.Equal(obj.Body, submitted) {
			if err := s.rememberOrdinaryCreate(obj, rls); err != nil {
				return err
			}
		}
	}

	if pinnedVersion != 0 {
		return prune()
	}

	return nil
}

func (s *releaseStorage) deleteRevision(ctx context.Context, name string, version int, metadata *historyMetadata, inventory multipartCleanupInventory) error {
	namespace, err := s.requireNamespace()
	if err != nil {
		return err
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

func (s *releaseStorage) readableRevisions(ctx context.Context, namespace, name string) ([]Revision, error) {
	if backend, ok := s.backend.(*kubeStorageBackend); ok {
		return s.kubeRevisions(ctx, backend, namespace, name, false, false)
	}

	objects, err := s.backend.listMetadata(ctx, namespace, name, false)
	if err != nil {
		return nil, fmt.Errorf("list storage metadata of release %q (namespace: %q): %w", name, namespace, err)
	}

	revisions := make([]Revision, 0, len(objects))
	for _, obj := range objects {
		revision, ok, err := revisionFromStoredObject(obj)
		if err != nil {
			log.Default.Error(ctx, "Skipped storage object of release %q: %s", name, err)

			continue
		}

		if !ok {
			continue
		}

		revisions = append(revisions, revision)
	}

	sort.Slice(revisions, func(i, j int) bool { return revisions[i].Version < revisions[j].Version })

	return revisions, nil
}

func (s *releaseStorage) removeOldestRevisions(ctx context.Context, maximum int, metadata *historyMetadata, revisions []Revision, protected map[int]bool, inventory multipartCleanupInventory) error {
	if maximum < 0 {
		return nil
	}

	if len(revisions) <= maximum {
		return nil
	}

	lastDeployed, lastDeployedFound := 0, false
	for _, revision := range revisions {
		if !revision.PayloadAbsent && !revision.Deleting && revision.Status == helmreleasecommon.StatusDeployed.String() {
			lastDeployed, lastDeployedFound = revision.Version, true
		}
	}

	var toDelete []Revision
	for _, revision := range revisions {
		if len(revisions)-len(toDelete) == maximum {
			break
		}

		if protected[revision.Version] || lastDeployedFound && revision.Version == lastDeployed {
			continue
		}

		toDelete = append(toDelete, revision)
	}

	errs := &util.MultiError{}
	for _, revision := range toDelete {
		if err := s.deleteRevision(ctx, metadata.name, revision.Version, metadata, inventory); err != nil && !errors.Is(err, ErrReleaseNotFound) {
			if metadata.loaded {
				return err
			}

			errs.Add(err)

			continue
		}

		metadata.deleteRevision(revision.Namespace, revision.Version)
		s.forgetRevisionCache(revision.Namespace, metadata.name, revision.Version)
	}

	return errs.OrNilIfNoErrs()
}

func (s *releaseStorage) requireNamespace() (string, error) {
	if s.namespace == "" {
		return "", errors.New("release storage namespace is required")
	}

	return s.namespace, nil
}

func (s *releaseStorage) revisionSnapshot(ctx context.Context, name string, withAnnotations bool) ([]*storedObject, []*storedObject, error) {
	namespace, err := s.requireNamespace()
	if err != nil {
		return nil, nil, err
	}

	if name == "" {
		return nil, nil, errors.New("release name is required")
	}

	var objects, orphans []*storedObject
	if b, ok := s.backend.(*kubeStorageBackend); ok {
		objects, orphans, err = b.logicalRevisionObjects(ctx, namespace, name, "")
	} else {
		objects, err = s.backend.listMetadata(ctx, namespace, name, withAnnotations)
	}

	if err != nil {
		return nil, nil, fmt.Errorf("list revision metadata for release %q: %w", name, err)
	}

	return objects, orphans, nil
}

func (s *releaseStorage) updateOrdinaryRelease(ctx context.Context, rls *helmrelease.Release, obj, predecessor *storedObject, predecessorDigest string, metadata *historyMetadata) error {
	if err := s.backend.validate(obj); err != nil {
		return fmt.Errorf("validate release object %q: %w", obj.Key, err)
	}

	if backend, ok := s.backend.(*kubeStorageBackend); ok && len(obj.Body) > multipartObjectLimit {
		if predecessor != nil {
			obj.Annotations = maps.Clone(rls.Info.Annotations)
		} else {
			var err error

			predecessor, err = backend.get(ctx, obj.Namespace, obj.Key)
			if err != nil {
				return err
			}
		}

		if predecessorDigest == "" {
			predecessorDigest = fmt.Sprintf("%x", sha256.Sum256(predecessor.Body))
		}

		state := newMultipartState(rls)
		state.Predecessor = &multipartPredecessor{
			UID:             predecessor.UID,
			ResourceVersion: predecessor.ResourceVersion,
			SHA256:          predecessorDigest,
		}

		head, index, err := backend.updateMultipart(ctx, rls, obj, nil, state)
		if err != nil {
			return err
		}

		if metadata != nil {
			metadata.recordRevision(head, index)
			rememberMultipartWrite(s.revisionCache(obj.Namespace, rls.Name, rls.Version, false), head, index)
		}

		return nil
	}

	if err := s.backend.update(ctx, obj); err != nil {
		if _, ok := s.backend.(*kubeStorageBackend); ok {
			err = unresolvedHistoryWrite(err)
		}

		return fmt.Errorf("update release object %q (namespace: %q): %w", obj.Key, obj.Namespace, err)
	}

	if metadata != nil {
		metadata.recordRevision(obj, nil)
	}

	return nil
}

func NewReleaseStorage(ctx context.Context, namespace, storageDriver string, clientFactory kube.ClientFactorier, opts ReleaseStorageOptions) (ReleaseStorager, error) {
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
	storage.enableRevisionSnapshot(opts.SnapshotRelease)

	return storage, nil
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
