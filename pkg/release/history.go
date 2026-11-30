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
	storage     ReleaseStorager
	updateLock  sync.Mutex
}

// CheckMutation returns the exact multipart payload when an explicit rescue rollback is needed.
func (h *History) CheckMutation(ctx context.Context, opts CheckMutationOptions) (helmrel.Accessor, error) {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	opts.snapshot = &h.snapshot

	result, err := h.storage.CheckMutation(ctx, h.releaseName, opts)
	if err != nil {
		return nil, fmt.Errorf("check storage history for release %q: %w", h.releaseName, err)
	}

	if entry := h.snapshot.entry(result.IgnoredRevision); entry != nil {
		entry.ignored = true
	}

	h.snapshot.pinRescue(result.rescueState)

	return result.RecoverySource, nil
}

func (h *History) CreateRelease(ctx context.Context, rel helmrel.Accessor) error {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	if h.releaseName != rel.Name() {
		return errors.New("release name differs from history")
	}

	if h.mutationErr != nil {
		return fmt.Errorf("cannot create another revision after a storage error; retry the command: %w", h.mutationErr)
	}

	now := time.Now()
	rel.SetFirstDeployed(now)
	rel.SetLastDeployed(now)

	// A failed plan cancels ctx but must still record the revision.
	writeCtx := context.WithoutCancel(ctx)
	previous := h.snapshot.revisions()
	createErr := h.storage.Create(writeCtx, rel, ReleaseStorageHistoryOptions{snapshot: &h.snapshot})

	refreshErr := h.readSnapshot(writeCtx)
	if createErr != nil {
		if errors.Is(createErr, errUnconfirmedHistoryMutation) || refreshErr != nil || !slices.EqualFunc(previous, h.snapshot.revisions(), sameRevisionMetadata) {
			h.mutationErr = createErr
		}

		if refreshErr != nil && !errors.Is(createErr, refreshErr) {
			createErr = errors.Join(createErr, refreshErr)
		}

		return fmt.Errorf("create release %q (namespace: %q, revision: %d): %w", rel.Name(), rel.Namespace(), rel.Version(), createErr)
	}

	if refreshErr != nil {
		h.mutationErr = refreshErr
		return fmt.Errorf("refresh release history: %w", refreshErr)
	}

	if h.snapshot.entry(rel.Version()) == nil {
		entry := h.snapshot.ensureEntry(rel.Version())
		entry.revision, entry.visible = NewRevisionFromAccessor(rel), true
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

	if err := h.storage.Delete(ctx, name, revision, ReleaseStorageHistoryOptions{snapshot: &h.snapshot}); err != nil {
		return fmt.Errorf("uninstall release %q (revision: %d): %w", name, revision, err)
	}

	h.snapshot.deleteRevision("", revision)

	return nil
}

// LastRelease loads the full payload selected by LoadLastRevision, rather than
// substituting data for an explicitly requested revision in Release.
func (h *History) LastRelease(ctx context.Context) (helmrel.Accessor, bool, error) {
	data, found, err := h.LoadLastRevision(ctx, LoadRevisionOptions{Resources: true, Config: true, Defaults: true, Archive: true})
	if err != nil || !found {
		return nil, false, err
	}

	rel, err := FullRevisionAccessor(ctx, data)
	if err != nil {
		return nil, false, err
	}

	return rel, true, nil
}

// LoadLastRevision skips unpublished attempts, retaining their occupied numbers in
// Revisions. A false result means no revision has published data; corruption is an error.
func (h *History) LoadLastRevision(ctx context.Context, opts LoadRevisionOptions) (*RevisionData, bool, error) {
	revisions := h.Revisions()
	for i := len(revisions) - 1; i >= 0; i-- {
		revision := revisions[i]
		if revision.Deleting {
			return nil, false, deletingRevisionError(revision)
		}

		// Phase labels cannot prove that an unpublished state is intact or not deleting.
		if !revision.PayloadAbsent || revision.Multipart {
			data, err := h.LoadRevision(ctx, revision, opts)
			if err == nil && data.Published {
				return data, true, nil
			}

			if err != nil && !errors.Is(err, ErrRevisionUnpublished) {
				return nil, false, err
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

	opts.snapshot = &h.snapshot
	opts.forStatusUpdate = !h.snapshot.readOnly

	data, err := h.storage.LoadRevision(ctx, revision, opts)
	if err != nil {
		return nil, fmt.Errorf("load revision data: %w", err)
	}

	return data, nil
}

func (h *History) Release(ctx context.Context, version int) (helmrel.Accessor, error) {
	if h.snapshot.loaded {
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
			return nil, err
		}

		return FullRevisionAccessor(ctx, data)
	}

	rel, err := h.storage.GetRelease(ctx, h.releaseName, version)
	if err != nil {
		return nil, fmt.Errorf("get release %q (revision: %d): %w", h.releaseName, version, err)
	}

	return rel, nil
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

	last, found := lo.Last(revisions)
	if found {
		for i := len(deployed) - 1; i >= 0; i-- {
			if deployed[i].Version != last.Version {
				return deployed[i], nil
			}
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

	if h.snapshot.loaded {
		entry := h.snapshot.entry(revision.Version)
		if entry == nil || !entry.visible || entry.ignored {
			return ErrReleaseNotFound
		}

		if entry.state != nil && entry.state.unresolvedHead {
			return fmt.Errorf("update release state: %w", errUnconfirmedHistoryMutation)
		}
	}

	var stored Revision

	update := UpdateRevisionStateOptions{Release: opts.Release, FullRelease: opts.FullRelease, updatedRevision: &stored, snapshot: &h.snapshot}
	if !opts.KeepDeployedTimestamps {
		update.DeployedAt = time.Now()
	}

	if err := h.storage.UpdateRevisionState(context.WithoutCancel(ctx), revision, state, update); err != nil {
		if h.mutationErr == nil && errors.Is(err, errUnconfirmedHistoryMutation) {
			h.mutationErr = err
		}

		return fmt.Errorf("update release state: %w", err)
	}

	if entry := h.snapshot.entry(revision.Version); entry != nil {
		if stored.Version != 0 {
			entry.revision, entry.visible = stored, true
		} else if opts.Release != nil {
			entry.revision.Status = opts.Release.Status()
		} else {
			entry.revision.Status = state.Status.String()
		}

		return nil
	}

	if stored.Version != 0 {
		entry := h.snapshot.ensureEntry(stored.Version)
		entry.revision, entry.visible = stored, true

		return nil
	}

	return fmt.Errorf("revision %d not found in release history", revision.Version)
}

func (h *History) readSnapshot(ctx context.Context) error {
	if h.snapshot.loaded {
		for _, entry := range h.snapshot.entries {
			if entry.revisionErr != nil {
				return entry.revisionErr
			}
		}

		return h.snapshot.readErr
	}

	revisions, err := h.storage.Revisions(ctx, h.releaseName, ReleaseStorageHistoryOptions{snapshot: &h.snapshot})
	if err != nil {
		return fmt.Errorf("list revisions: %w", err)
	}

	if !h.snapshot.loaded {
		h.snapshot.replaceRevisions(revisions)
	}

	return nil
}

type CheckMutationResult struct {
	IgnoredRevision int
	RecoverySource  helmrel.Accessor

	rescueState *storedObject
}

type CheckMutationOptions struct {
	ReadOnly         bool
	ReleaseLocked    bool
	RollbackRevision int

	snapshot *historyMetadata
}

func BuildHistory(ctx context.Context, releaseName string, historyStorage ReleaseStorager) (*History, error) {
	h := &History{releaseName: releaseName, storage: historyStorage, snapshot: historyMetadata{name: releaseName}}

	err := h.readSnapshot(ctx)
	if err != nil {
		return nil, fmt.Errorf("list revisions for release %q: %w", releaseName, err)
	}

	return h, nil
}

func sameRevisionMetadata(a, b Revision) bool {
	return a.Version == b.Version && a.Name == b.Name && a.Namespace == b.Namespace && a.Status == b.Status && a.Multipart == b.Multipart && a.Deleting == b.Deleting && maps.Equal(a.Annotations, b.Annotations)
}
