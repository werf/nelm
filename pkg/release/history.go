package release

import (
	"context"
	"errors"
	"fmt"
	"maps"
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
	mutationErr error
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

	h.snapshot.mutationChecked = false

	result, err := h.storage.handleFailedHelmOperations(ctx, h.releaseName, &h.snapshot, opts)
	if err != nil {
		if h.mutationErr == nil && errors.Is(err, errUnconfirmedHistoryMutation) {
			h.mutationErr = err
		}

		return nil, fmt.Errorf("check storage history for release %q: %w", h.releaseName, err)
	}

	h.snapshot.pinRescue(result.rescueState)
	h.snapshot.mutationChecked = !opts.ReadOnly

	return result.recoverySource, nil
}

func (h *History) CreateRelease(ctx context.Context, rel helmrel.Accessor) error {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	if h.releaseName != rel.Name() {
		return errors.New("release name differs from history")
	}

	if h.mutationErr != nil {
		return fmt.Errorf("create another revision after a storage error; retry the command: %w", h.mutationErr)
	}

	now := time.Now()
	rel.SetFirstDeployed(now)
	rel.SetLastDeployed(now)

	// A failed plan cancels ctx but must still record the revision.
	writeCtx := context.WithoutCancel(ctx)
	previous := h.snapshot.revisions()
	createErr := h.storage.createRevision(writeCtx, rel, &h.snapshot)

	snapshotErr := h.snapshot.snapshotError()
	if createErr != nil {
		if errors.Is(createErr, errUnconfirmedHistoryMutation) || snapshotErr != nil || !slices.EqualFunc(previous, h.snapshot.revisions(), sameRevisionMetadata) {
			h.mutationErr = createErr
		}

		if snapshotErr != nil && !errors.Is(createErr, snapshotErr) {
			createErr = fmt.Errorf("%w; release history: %w", createErr, snapshotErr)
		}

		return fmt.Errorf("create release %q (namespace: %q, revision: %d): %w", rel.Name(), rel.Namespace(), rel.Version(), createErr)
	}

	if snapshotErr != nil {
		h.mutationErr = snapshotErr
		return fmt.Errorf("check release history: %w", snapshotErr)
	}

	return nil
}

func (h *History) DeleteRelease(ctx context.Context, name string, revision int) error {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	if h.releaseName != name {
		return errors.New("release name differs from history")
	}

	if entry := h.snapshot.entry(revision); entry != nil && entry.state != nil && entry.state.unresolvedHead {
		return fmt.Errorf("delete release revision %d with unresolved Helm head: %w", revision, errUnconfirmedHistoryMutation)
	}

	if err := h.storage.removeRevision(ctx, name, revision, &h.snapshot); err != nil {
		if h.mutationErr == nil && errors.Is(err, errUnconfirmedHistoryMutation) {
			h.mutationErr = err
		}

		return fmt.Errorf("uninstall release %q (revision: %d): %w", name, revision, err)
	}

	return nil
}

// LoadLastRevision skips Helm revisions that copied a multipart stub without its payload.
// Their numbers remain occupied in Revisions.
func (h *History) LoadLastRevision(ctx context.Context, opts LoadRevisionOptions) (*RevisionData, bool, error) {
	for _, revision := range slices.Backward(h.Revisions()) {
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

	snapshot := &h.snapshot
	if h.mutationErr != nil {
		snapshot = nil
	}

	data, err := h.storage.loadRevision(ctx, revision, snapshot, opts)
	if err != nil {
		return nil, fmt.Errorf("load revision data: %w", err)
	}

	return data, nil
}

func (h *History) Release(ctx context.Context, version int) (helmrel.Accessor, error) {
	revisions := h.Revisions()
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

func (h *History) Revisions() []Revision {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	return h.snapshot.revisions()
}

// RollbackRevision selects metadata only; payload availability is checked when loaded.
// Version zero selects the latest successful revision other than the occupied tail.
func (h *History) RollbackRevision(ctx context.Context, version int) (Revision, error) {
	revisions := h.Revisions()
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

	entry := h.snapshot.entry(revision.Version)
	if entry == nil || !entry.visible || entry.ignored {
		return ErrReleaseNotFound
	}

	if entry.state != nil && entry.state.unresolvedHead {
		return fmt.Errorf("update release state: %w", errUnconfirmedHistoryMutation)
	}

	update := updateRevisionStateOptions{Release: opts.Release, FullRelease: opts.FullRelease, readLive: h.mutationErr != nil}
	if !opts.KeepDeployedTimestamps {
		update.DeployedAt = time.Now()
	}

	if err := h.storage.updateRevisionState(context.WithoutCancel(ctx), revision, state, &h.snapshot, update); err != nil {
		if h.mutationErr == nil && errors.Is(err, errUnconfirmedHistoryMutation) {
			h.mutationErr = err
		}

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

func BuildHistory(ctx context.Context, releaseName string, storage *ReleaseStorage) (*History, error) {
	objects, orphans, err := storage.revisionSnapshot(ctx, releaseName)
	if err != nil {
		return nil, fmt.Errorf("list revisions for release %q: %w", releaseName, err)
	}

	snapshot, err := newHistoryMetadata(releaseName, objects, orphans)
	if err != nil {
		return nil, fmt.Errorf("build history for release %q: %w", releaseName, err)
	}

	return &History{releaseName: releaseName, snapshot: *snapshot, storage: storage}, nil
}

func sameRevisionMetadata(a, b Revision) bool {
	return a.Version == b.Version && a.Name == b.Name && a.Namespace == b.Namespace && a.Status == b.Status && a.Multipart == b.Multipart && a.Deleting == b.Deleting && maps.Equal(a.Annotations, b.Annotations)
}
