package release

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/samber/lo"

	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
)

var _ Historier = (*History)(nil)

type Historier interface {
	CreateRelease(ctx context.Context, rel helmrel.Accessor) error
	UpdateReleaseState(ctx context.Context, rel helmrel.Accessor, opts UpdateReleaseStateOptions) error
	DeleteRelease(ctx context.Context, name string, revision int) error
}

type UpdateReleaseStateOptions struct {
	// KeepDeployedTimestamps leaves the stored first and last deployment times unchanged.
	KeepDeployedTimestamps bool
	// UseStoredPayload reads the ordinary release body when the accessor came from a saved plan.
	UseStoredPayload bool
}

type History struct {
	checkHelmOperations bool
	releaseName         string
	snapshot            historyMetadata
	storage             *ReleaseStorage
	updateLock          sync.Mutex
}

func (h *History) CreateRelease(ctx context.Context, rel helmrel.Accessor) error {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	if h.releaseName != rel.Name() {
		return errors.New("release name differs from history")
	}

	// A failed plan cancels ctx but must still record the revision.
	writeCtx := context.WithoutCancel(ctx)
	if err := h.loadSnapshot(writeCtx); err != nil {
		return fmt.Errorf("load history before creating revision: %w", err)
	}

	now := time.Now()
	rel.SetFirstDeployed(now)
	rel.SetLastDeployed(now)

	if err := h.storage.createRevision(writeCtx, rel, &h.snapshot); err != nil {
		h.snapshot.stale = true

		return fmt.Errorf("create release %q (namespace: %q, revision: %d): %w", rel.Name(), rel.Namespace(), rel.Version(), err)
	}

	return nil
}

func (h *History) DeleteRelease(ctx context.Context, name string, revision int) error {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	if h.releaseName != name {
		return errors.New("release name differs from history")
	}

	if err := h.loadSnapshot(ctx); err != nil {
		return fmt.Errorf("load history before deleting revision: %w", err)
	}

	if err := h.storage.removeRevision(ctx, name, revision, &h.snapshot); err != nil {
		h.snapshot.stale = true

		return fmt.Errorf("uninstall release %q (revision: %d): %w", name, revision, err)
	}

	return nil
}

// HandleFailedHelmOperations checks the history for interrupted Helm operations on multipart
// revisions, and checks again whenever the history is reloaded.
func (h *History) HandleFailedHelmOperations(ctx context.Context) error {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	h.checkHelmOperations = true

	if h.snapshot.entries == nil || h.snapshot.stale {
		return h.loadSnapshot(ctx)
	}

	if err := h.storage.handleFailedHelmOperations(ctx, h.releaseName, &h.snapshot); err != nil {
		h.snapshot.stale = true

		return fmt.Errorf("check storage history for release %q: %w", h.releaseName, err)
	}

	return nil
}

// LoadLastRevision loads the latest revision. A latest revision that cannot be read is an error, so
// that an older revision is never used in its place.
func (h *History) LoadLastRevision(ctx context.Context, opts LoadRevisionOptions) (*RevisionData, bool, error) {
	revisions, err := h.Revisions(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("get release revisions: %w", err)
	}

	revision, found := lo.Last(revisions)
	if !found {
		return nil, false, nil
	}

	if revision.Deleting {
		return nil, false, deletingRevisionError(revision)
	}

	data, err := h.LoadRevision(ctx, revision, opts)
	if err != nil {
		return nil, false, fmt.Errorf("load latest revision of release %q: %w", h.releaseName, err)
	}

	return data, true, nil
}

func (h *History) LoadRevision(ctx context.Context, revision Revision, opts LoadRevisionOptions) (*RevisionData, error) {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	if err := h.loadSnapshot(ctx); err != nil {
		return nil, fmt.Errorf("load history before reading revision: %w", err)
	}

	data, err := h.storage.loadRevision(ctx, revision, &h.snapshot, opts)
	if err != nil {
		return nil, fmt.Errorf("load revision data: %w", err)
	}

	return data, nil
}

func (h *History) Release(ctx context.Context, version int) (helmrel.Accessor, error) {
	revisions, err := h.Revisions(ctx)
	if err != nil {
		return nil, fmt.Errorf("get release revisions: %w", err)
	}

	if version == 0 && len(revisions) > 0 {
		version = revisions[len(revisions)-1].Version
	}

	revision, found := lo.Find(revisions, func(r Revision) bool { return r.Version == version })
	if !found {
		return nil, ErrReleaseNotFound
	}

	data, err := h.LoadRevision(ctx, revision, LoadRevisionOptions{Resources: true, Config: true, Defaults: true, Archive: true})
	if err != nil {
		return nil, fmt.Errorf("load revision %d of release %q: %w", version, h.releaseName, err)
	}

	return FullRevisionAccessor(ctx, data)
}

func (h *History) Revisions(ctx context.Context) ([]Revision, error) {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	if err := h.loadSnapshot(ctx); err != nil {
		return nil, fmt.Errorf("load release revisions: %w", err)
	}

	return h.snapshot.revisions(), nil
}

// RollbackRevision selects metadata only; payload availability is checked when loaded.
// Version zero selects the latest successful revision other than the occupied tail.
func (h *History) RollbackRevision(ctx context.Context, version int) (Revision, error) {
	revisions, err := h.Revisions(ctx)
	if err != nil {
		return Revision{}, fmt.Errorf("get release revisions: %w", err)
	}

	if version != 0 {
		revision, found := lo.Find(revisions, func(revision Revision) bool { return revision.Version == version })
		if !found {
			return Revision{}, fmt.Errorf("%w: revision %d of release %q", ErrReleaseNotFound, version, h.releaseName)
		}

		if revision.Deleting {
			return Revision{}, deletingRevisionError(revision)
		}

		return revision, nil
	}

	deployed := DeployedRevisions(revisions)

	if last, found := lo.Last(revisions); found {
		if previous, _, found := lo.FindLastIndexOf(deployed, func(revision Revision) bool {
			return revision.Version != last.Version
		}); found {
			return previous, nil
		}
	}

	return Revision{}, fmt.Errorf("%w: no previous successfully deployed revision for release %q", ErrReleaseNotFound, h.releaseName)
}

func (h *History) UpdateReleaseState(ctx context.Context, rel helmrel.Accessor, opts UpdateReleaseStateOptions) error {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	if _, err := ReleaseStatus(ctx, rel); err != nil {
		return fmt.Errorf("get target release status: %w", err)
	}

	if h.releaseName != rel.Name() {
		return errors.New("release name differs from history")
	}

	writeCtx := context.WithoutCancel(ctx)
	if err := h.loadSnapshot(writeCtx); err != nil {
		return fmt.Errorf("load history before updating revision: %w", err)
	}

	entry := h.snapshot.entry(rel.Version())
	if entry == nil || !entry.visible {
		return ErrReleaseNotFound
	}

	if rel.Namespace() != h.storage.namespace {
		return fmt.Errorf("release namespace %q differs from storage namespace %q", rel.Namespace(), h.storage.namespace)
	}

	if !opts.KeepDeployedTimestamps {
		now := time.Now()
		rel.SetFirstDeployed(now)
		rel.SetLastDeployed(now)
	}

	if err := h.storage.updateRevisionHeadState(writeCtx, entry, rel, &h.snapshot, opts); err != nil {
		h.snapshot.stale = true

		return fmt.Errorf("update state of revision %d: %w", rel.Version(), err)
	}

	if !entry.visible || entry.revision.Deleting || entry.revision.Status != rel.Status() {
		h.snapshot.stale = true

		return fmt.Errorf("updated revision %d of release %q was not stored as a readable %s revision", rel.Version(), rel.Name(), rel.Status())
	}

	return nil
}

type BuildHistoryOptions struct {
	SkipHandleFailedHelmOperations bool
}

func BuildHistory(ctx context.Context, releaseName string, storage *ReleaseStorage, opts BuildHistoryOptions) (*History, error) {
	h := &History{releaseName: releaseName, storage: storage, checkHelmOperations: !opts.SkipHandleFailedHelmOperations}
	if err := h.loadSnapshot(ctx); err != nil {
		return nil, fmt.Errorf("build history for release %q: %w", releaseName, err)
	}

	return h, nil
}

// loadSnapshot fails on a revision that cannot be identified instead of skipping it.
func (h *History) loadSnapshot(ctx context.Context) error {
	if h.snapshot.entries != nil && !h.snapshot.stale {
		return nil
	}

	heads, err := h.storage.revisionSnapshot(ctx, h.releaseName)
	if err != nil {
		return fmt.Errorf("list revisions for release %q: %w", h.releaseName, err)
	}

	snapshot, err := newHistoryMetadata(h.releaseName, heads)
	if err != nil {
		return fmt.Errorf("read revision metadata for release %q: %w", h.releaseName, err)
	}

	if h.checkHelmOperations {
		if err := h.storage.handleFailedHelmOperations(ctx, h.releaseName, snapshot); err != nil {
			return fmt.Errorf("check storage history for release %q: %w", h.releaseName, err)
		}
	}

	h.snapshot = *snapshot

	return nil
}
