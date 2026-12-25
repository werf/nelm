package release

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/samber/lo"
)

var _ Historier = (*History)(nil)

type Historier interface {
	CreateRelease(ctx context.Context, rel *Release) error
	UpdateReleaseState(ctx context.Context, rel *Release, opts UpdateReleaseStateOptions) error
	DeleteRelease(ctx context.Context, name string, revision int) error
}

type UpdateReleaseStateOptions struct {
	// KeepDeployedTimestamps skips setting the first and last deployment times to now.
	KeepDeployedTimestamps bool
}

type History struct {
	checkHelmOperations bool
	releaseName         string
	snapshot            historyMetadata
	storage             *ReleaseStorage
	updateLock          sync.Mutex
}

// CreateRelease records a revision held in memory as a whole. It does not read the storage for it.
func (h *History) CreateRelease(ctx context.Context, rel *Release) error {
	if h.releaseName != rel.Name() {
		return errors.New("release name differs from history")
	}

	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	// A failed plan cancels ctx but must still record the revision.
	writeCtx := context.WithoutCancel(ctx)
	if err := h.loadSnapshot(writeCtx); err != nil {
		return fmt.Errorf("load history before creating revision: %w", err)
	}

	full, err := rel.loadedRelease()
	if err != nil {
		return fmt.Errorf("get release to create: %w", err)
	}

	full, err = full.Copy()
	if err != nil {
		return fmt.Errorf("copy release to create: %w", err)
	}

	if status := rel.Status(); status != "" {
		full.SetStatus(status)
	}

	now := time.Now()
	full.SetFirstDeployed(now)
	full.SetLastDeployed(now)

	if err := h.storage.createRevision(writeCtx, full, &h.snapshot); err != nil {
		h.snapshot.stale = true

		return fmt.Errorf("create release %q (namespace: %q, revision: %d): %w", full.Name(), full.Namespace(), full.Version(), err)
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

func (h *History) LoadRevision(ctx context.Context, revision Metadata, opts LoadRevisionOptions) (*RevisionData, error) {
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

func (h *History) Revisions(ctx context.Context) ([]Metadata, error) {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	if err := h.loadSnapshot(ctx); err != nil {
		return nil, fmt.Errorf("load release revisions: %w", err)
	}

	return h.snapshot.revisions(), nil
}

// RollbackRevision selects metadata only; payload availability is checked when loaded.
// Version zero selects the latest successful revision other than the occupied tail.
func (h *History) RollbackRevision(ctx context.Context, version int) (Metadata, error) {
	revisions, err := h.Revisions(ctx)
	if err != nil {
		return Metadata{}, fmt.Errorf("get release revisions: %w", err)
	}

	if version != 0 {
		revision, found := lo.Find(revisions, func(revision Metadata) bool { return revision.Version == version })
		if !found {
			return Metadata{}, fmt.Errorf("%w: revision %d of release %q", ErrReleaseNotFound, version, h.releaseName)
		}

		if revision.Deleting {
			return Metadata{}, deletingRevisionError(revision)
		}

		return revision, nil
	}

	deployed := DeployedRevisions(revisions)

	if last, found := lo.Last(revisions); found {
		if previous, _, found := lo.FindLastIndexOf(deployed, func(revision Metadata) bool {
			return revision.Version != last.Version
		}); found {
			return previous, nil
		}
	}

	return Metadata{}, fmt.Errorf("%w: no previous successfully deployed revision for release %q", ErrReleaseNotFound, h.releaseName)
}

func (h *History) UpdateReleaseState(ctx context.Context, rel *Release, opts UpdateReleaseStateOptions) error {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	if rel.Status() == "" {
		return errors.New("target release status is required")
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

	if err := checkRevisionObject(rel.body.metadata, entry.helmHead); err != nil {
		return fmt.Errorf("update state of revision %d: %w", rel.Version(), err)
	}

	if rel.Namespace() != h.storage.namespace {
		return fmt.Errorf("release namespace %q differs from storage namespace %q", rel.Namespace(), h.storage.namespace)
	}

	var deployedAt time.Time
	if !opts.KeepDeployedTimestamps {
		deployedAt = time.Now()
	}

	if err := h.storage.updateRevisionHeadState(writeCtx, entry, rel, deployedAt, &h.snapshot); err != nil {
		h.snapshot.stale = true

		return fmt.Errorf("update state of revision %d: %w", rel.Version(), err)
	}

	if !entry.visible || entry.metadata.Deleting || entry.metadata.Status != rel.Status().String() {
		h.snapshot.stale = true

		return fmt.Errorf("updated revision %d of release %q was not stored as a readable %s revision", rel.Version(), rel.Name(), rel.Status())
	}

	return nil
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

type BuildHistoryOptions struct {
	SkipHandleFailedHelmOperations bool
}

func BuildHistory(ctx context.Context, releaseName string, storage *ReleaseStorage, opts BuildHistoryOptions) (*History, error) {
	h := &History{checkHelmOperations: !opts.SkipHandleFailedHelmOperations, releaseName: releaseName, storage: storage}
	if err := h.loadSnapshot(ctx); err != nil {
		return nil, fmt.Errorf("build history for release %q: %w", releaseName, err)
	}

	return h, nil
}
