package release

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/samber/lo"

	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	"github.com/werf/nelm/v2/pkg/log"
)

var _ Historier = (*History)(nil)

type Historier interface {
	CreateRelease(ctx context.Context, rel helmrel.Accessor) error
	UpdateReleaseState(ctx context.Context, revision Revision, state RevisionState, opts UpdateReleaseStateOptions) error
	DeleteRelease(ctx context.Context, name string, revision int) error
}

type UpdateReleaseStateOptions struct {
	// KeepDeployedTimestamps leaves the first and last deployed times of the release as they are
	// instead of setting them to now.
	KeepDeployedTimestamps bool
	Release                helmrel.Accessor
	FullRelease            helmrel.Accessor
}

type History struct {
	releaseName string
	snapshot    historyMetadata
	storage     *ReleaseStorage
	updateLock  sync.Mutex
}

// HandleFailedHelmOperations recovers multipart release history after failed Helm operations.
//   - Delete a trailing Helm pending-rollback revision following a deployed multipart revision.
//   - Delete trailing Helm pending-rollback revisions that copied multipart stubs, newest first.
//   - If Helm records a deployed or failed revision after an interrupted rollback from multipart
//     to ordinary, require an explicit rollback to the multipart source and return its saved payload.
//   - If Helm uninstall leaves the stub marked uninstalling, warn and use the saved Nelm status.
//
// ReadOnly hides those trailing revisions only in the snapshot. Healthy Nelm histories
// need only the metadata already loaded by BuildHistory.
func (h *History) HandleFailedHelmOperations(ctx context.Context, opts HandleFailedHelmOperationsOptions) (helmrel.Accessor, error) {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	if err := h.ensureSnapshot(ctx, false); err != nil {
		return nil, fmt.Errorf("load history before checking Helm operations: %w", err)
	}

	result, err := h.storage.handleFailedHelmOperations(ctx, h.releaseName, &h.snapshot, opts)
	if err != nil {
		h.snapshot.readOnly = false
		h.snapshot.stale = true

		return nil, fmt.Errorf("check storage history for release %q: %w", h.releaseName, err)
	}

	h.snapshot.pinRescue(result.rescueState)

	return result.recoverySource, nil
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

// LoadLastRevision skips Helm revisions that copied a multipart stub without its payload.
// Their numbers remain occupied in Revisions.
func (h *History) LoadLastRevision(ctx context.Context, opts LoadRevisionOptions) (*RevisionData, bool, error) {
	revisions, err := h.Revisions(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("get release revisions: %w", err)
	}

	for _, revision := range slices.Backward(revisions) {
		if revision.Deleting {
			return nil, false, deletingRevisionError(revision)
		}

		if !revision.PayloadAbsent || revision.Multipart {
			data, err := h.LoadRevision(ctx, revision, opts)
			if err == nil && data.Published {
				return data, true, nil
			}

			if err != nil && !errors.Is(err, ErrRevisionUnpublished) {
				return nil, false, fmt.Errorf("load latest published revision of release %q: %w", h.releaseName, err)
			}

			h.updateLock.Lock()
			if entry := h.snapshot.entry(revision.Version); entry != nil {
				entry.revision.PayloadAbsent = true
			}
			h.updateLock.Unlock()
		}

		log.Default.Warn(ctx, "Skipped revision %d of release %q without its own published payload", revision.Version, revision.Name)
	}

	return nil, false, nil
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

		if revision.PayloadAbsent {
			return Revision{}, ErrRevisionUnpublished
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

func (h *History) UpdateReleaseState(ctx context.Context, revision Revision, state RevisionState, opts UpdateReleaseStateOptions) error {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	if h.releaseName != revision.Name {
		return errors.New("release name differs from history")
	}

	writeCtx := context.WithoutCancel(ctx)
	if err := h.loadSnapshot(writeCtx); err != nil {
		return fmt.Errorf("load history before updating revision: %w", err)
	}

	entry := h.snapshot.entry(revision.Version)
	if entry == nil || !entry.visible || entry.hiddenByRecovery {
		return ErrReleaseNotFound
	}

	update := updateRevisionStateOptions{Release: opts.Release, FullRelease: opts.FullRelease}
	if !opts.KeepDeployedTimestamps {
		update.DeployedAt = time.Now()
	}

	if err := h.storage.updateRevisionState(writeCtx, revision, state, &h.snapshot, update); err != nil {
		h.snapshot.stale = true

		return fmt.Errorf("update release state: %w", err)
	}

	return nil
}

type handleFailedHelmOperationsResult struct {
	recoverySource helmrel.Accessor
	rescueState    *storedObject
}

type HandleFailedHelmOperationsOptions struct {
	ReadOnly         bool
	RollbackRevision int
}

type BuildHistoryOptions struct {
	HandleFailedHelmOperationsOptions

	// Skip recovery when the caller needs the unmodified snapshot or the rollback source
	// returned by HandleFailedHelmOperations.
	SkipHandleFailedHelmOperations bool
}

func BuildHistory(ctx context.Context, releaseName string, storage *ReleaseStorage, opts BuildHistoryOptions) (*History, error) {
	h := &History{releaseName: releaseName, storage: storage}
	if !opts.SkipHandleFailedHelmOperations {
		if _, err := h.HandleFailedHelmOperations(ctx, opts.HandleFailedHelmOperationsOptions); err != nil {
			return nil, fmt.Errorf("build history for release %q: %w", releaseName, err)
		}
	} else if err := h.loadSnapshot(ctx); err != nil {
		return nil, fmt.Errorf("build history for release %q: %w", releaseName, err)
	}

	return h, nil
}

func (h *History) loadSnapshot(ctx context.Context) error {
	return h.ensureSnapshot(ctx, h.snapshot.readOnly)
}

func (h *History) ensureSnapshot(ctx context.Context, restoreReadOnly bool) error {
	if h.snapshot.entries != nil && !h.snapshot.stale {
		return nil
	}

	objects, orphans, err := h.storage.revisionSnapshot(ctx, h.releaseName)
	if err != nil {
		return fmt.Errorf("list revisions for release %q: %w", h.releaseName, err)
	}

	snapshot, err := newHistoryMetadata(h.releaseName, objects, orphans)
	if err != nil {
		return fmt.Errorf("read revision metadata for release %q: %w", h.releaseName, err)
	}

	if h.snapshot.stale {
		version, uid := h.snapshot.rescueRevision()
		if entry := snapshot.entry(version); entry != nil && entry.multipartState != nil && entry.multipartState.object.UID == uid {
			entry.multipartState.pinnedForRescue = true
		}

		if err := h.restorePayloadAvailability(ctx, snapshot); err != nil {
			return fmt.Errorf("check previously unpublished revisions: %w", err)
		}

		if restoreReadOnly {
			opts := HandleFailedHelmOperationsOptions{ReadOnly: true, RollbackRevision: version}
			if _, err := h.storage.handleFailedHelmOperations(ctx, h.releaseName, snapshot, opts); err != nil {
				return fmt.Errorf("check read-only history for release %q: %w", h.releaseName, err)
			}
		}
	}

	h.snapshot = *snapshot

	return nil
}

func (h *History) restorePayloadAvailability(ctx context.Context, snapshot *historyMetadata) error {
	for _, previous := range h.snapshot.entries {
		if !previous.revision.PayloadAbsent {
			continue
		}

		entry := snapshot.entry(previous.version)
		if entry == nil || !entry.visible || entry.revision.Multipart || entry.revision.Deleting {
			continue
		}

		if cachedObjectMatches(entry.helmHead, previous.helmHead) {
			entry.revision.PayloadAbsent = true
			continue
		}

		diagnostic, err := readHelmHeadDiagnostic(ctx, h.storage.backend, entry.helmHead)
		if err != nil {
			return fmt.Errorf("inspect revision %d: %w", entry.version, err)
		}

		revision, err := classifyMultipartHead(diagnostic, entry.helmHead, entry.revision)
		if err != nil {
			return fmt.Errorf("identify payload of revision %d: %w", entry.version, err)
		}

		entry.revision = revision
	}

	return nil
}
