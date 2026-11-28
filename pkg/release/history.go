package release

import (
	"cmp"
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
}

type History struct {
	mutationErr error
	ordinary    map[int]ordinarySnapshot
	readOnly    bool
	releaseName string
	rescueUID   string
	revisions   []Revision
	storage     ReleaseStorager
	updateLock  sync.Mutex
}

// CheckMutation returns the exact multipart payload when an explicit rescue rollback is needed.
func (h *History) CheckMutation(ctx context.Context, opts CheckMutationOptions) (helmrel.Accessor, error) {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	result, err := h.storage.CheckMutation(ctx, h.releaseName, opts)
	if err != nil {
		return nil, fmt.Errorf("check storage history for release %q: %w", h.releaseName, err)
	}

	if result.IgnoredRevision != 0 {
		h.revisions = slices.DeleteFunc(h.revisions, func(r Revision) bool { return r.Version == result.IgnoredRevision })
	}

	h.readOnly = opts.ReadOnly
	h.rescueUID = result.rescueUID

	return result.RecoverySource, nil
}

func (h *History) CreateRelease(ctx context.Context, rel helmrel.Accessor) error {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	if h.mutationErr != nil {
		return fmt.Errorf("cannot create another revision after a storage error; retry the command: %w", h.mutationErr)
	}

	now := time.Now()
	rel.SetFirstDeployed(now)
	rel.SetLastDeployed(now)

	// A failed plan cancels ctx but must still record the revision.
	snapshot := &ordinarySnapshot{}

	writeCtx := context.WithValue(context.WithoutCancel(ctx), historyCallKey{name: rel.Name(), version: rel.Version()}, historyCall{ordinary: snapshot, rescueUID: h.rescueUID})
	previous := h.revisions
	createErr := h.storage.Create(writeCtx, rel)

	refreshErr := h.refresh(writeCtx)
	if createErr != nil {
		if errors.Is(createErr, errUnconfirmedHistoryMutation) || refreshErr != nil || !slices.EqualFunc(previous, h.revisions, sameRevisionMetadata) {
			h.mutationErr = createErr
		}

		if refreshErr != nil {
			createErr = errors.Join(createErr, refreshErr)
		}

		return fmt.Errorf("create release %q (namespace: %q, revision: %d): %w", rel.Name(), rel.Namespace(), rel.Version(), createErr)
	}

	if refreshErr != nil {
		h.mutationErr = refreshErr
		return fmt.Errorf("refresh release history: %w", refreshErr)
	}

	if snapshot.object != nil {
		h.ordinary[rel.Version()] = *snapshot
	}

	if _, found := lo.Find(h.revisions, func(r Revision) bool { return r.Version == rel.Version() }); !found {
		h.revisions = append(h.revisions, NewRevisionFromAccessor(rel))
	}

	return nil
}

func (h *History) DeleteRelease(ctx context.Context, name string, revision int) error {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	if err := h.storage.Delete(ctx, name, revision); err != nil {
		return fmt.Errorf("uninstall release %q (revision: %d): %w", name, revision, err)
	}

	_, i, found := lo.FindIndexOf(h.revisions, func(existing Revision) bool {
		return existing.Version == revision
	})
	if !found {
		return nil
	}

	delete(h.ordinary, revision)
	h.revisions = slices.Delete(h.revisions, i, i+1)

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
			for j := range h.revisions {
				if h.revisions[j].Version == revision.Version {
					h.revisions[j].PayloadAbsent = true
					break
				}
			}
			h.updateLock.Unlock()
		}

		log.Default.Warn(ctx, "Skipped revision %d of release %q without its own published payload", revision.Version, revision.Name)
	}

	return nil, false, nil
}

func (h *History) LoadRevision(ctx context.Context, revision Revision, opts LoadRevisionOptions) (*RevisionData, error) {
	opts.ordinary = h.readSnapshot(revision.Version)

	data, err := h.storage.LoadRevision(ctx, revision, opts)
	if err != nil {
		return nil, fmt.Errorf("load revision data: %w", err)
	}

	h.rememberReadSnapshot(data.Revision.Version, opts.ordinary)

	return data, nil
}

func (h *History) Release(ctx context.Context, version int) (helmrel.Accessor, error) {
	snapshot := h.readSnapshot(version)
	if snapshot != nil {
		ctx = context.WithValue(ctx, historyCallKey{name: h.releaseName, version: version}, historyCall{ordinary: snapshot})
	}

	rel, err := h.storage.GetRelease(ctx, h.releaseName, version)
	if err != nil {
		return nil, fmt.Errorf("get release %q (revision: %d): %w", h.releaseName, version, err)
	}

	h.rememberReadSnapshot(rel.Version(), snapshot)

	return rel, nil
}

func (h *History) Revisions() []Revision {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	return slices.Clone(h.revisions)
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

	snapshot := h.ordinary[revision.Version]

	var stored Revision

	update := UpdateRevisionStateOptions{Release: opts.Release, ordinary: &snapshot, updatedRevision: &stored}
	if !opts.KeepDeployedTimestamps {
		update.DeployedAt = time.Now()
	}

	if err := h.storage.UpdateRevisionState(context.WithoutCancel(ctx), revision, state, update); err != nil {
		if h.mutationErr == nil && errors.Is(err, errUnconfirmedHistoryMutation) {
			h.mutationErr = err
		}

		return fmt.Errorf("update release state: %w", err)
	}

	if stored.Multipart {
		delete(h.ordinary, revision.Version)
	} else if snapshot.object != nil {
		h.ordinary[revision.Version] = snapshot
	}

	for i := range h.revisions {
		if h.revisions[i].Version == revision.Version {
			if stored.Version != 0 {
				h.revisions[i] = stored
			} else if opts.Release != nil {
				h.revisions[i].Status = opts.Release.Status()
			} else {
				h.revisions[i].Status = state.Status.String()
			}

			return nil
		}
	}

	if stored.Version != 0 {
		h.revisions = append(h.revisions, stored)
		slices.SortFunc(h.revisions, func(a, b Revision) int { return cmp.Compare(a.Version, b.Version) })

		return nil
	}

	return fmt.Errorf("revision %d not found in release history", revision.Version)
}

func (h *History) readSnapshot(version int) *ordinarySnapshot {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	if h.readOnly {
		return nil
	}

	if version == 0 && len(h.revisions) > 0 {
		version = h.revisions[len(h.revisions)-1].Version
	}

	snapshot := h.ordinary[version]

	return &snapshot
}

func (h *History) refresh(ctx context.Context) error {
	revisions, err := h.storage.Revisions(ctx, h.releaseName)
	if err != nil {
		return fmt.Errorf("list revisions: %w", err)
	}

	for _, previous := range h.revisions {
		if previous.Multipart || !previous.PayloadAbsent {
			continue
		}

		i, found := slices.BinarySearchFunc(revisions, previous.Version, func(r Revision, version int) int { return cmp.Compare(r.Version, version) })
		if found && sameRevisionMetadata(previous, revisions[i]) {
			revisions[i].PayloadAbsent = true
		}
	}

	h.revisions = revisions
	if len(h.ordinary) > 0 {
		active := lo.SliceToMap(revisions, func(r Revision) (int, bool) { return r.Version, true })
		for version := range h.ordinary {
			if !active[version] {
				delete(h.ordinary, version)
			}
		}
	}

	return nil
}

func (h *History) rememberReadSnapshot(version int, snapshot *ordinarySnapshot) {
	if snapshot == nil || snapshot.object == nil || snapshot.release.Version != version {
		return
	}

	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	h.ordinary[version] = *snapshot
}

// The key scopes a History call to one revision as it passes through storage decorators.
type historyCallKey struct {
	name    string
	version int
}

type historyCall struct {
	ordinary  *ordinarySnapshot
	rescueUID string
}

type CheckMutationResult struct {
	IgnoredRevision int
	RecoverySource  helmrel.Accessor

	rescueUID string
}

type CheckMutationOptions struct {
	ReadOnly         bool
	ReleaseLocked    bool
	RollbackRevision int
}

func BuildHistory(ctx context.Context, releaseName string, historyStorage ReleaseStorager) (*History, error) {
	h := &History{ordinary: map[int]ordinarySnapshot{}, releaseName: releaseName, storage: historyStorage}

	err := h.refresh(ctx)
	if err != nil {
		return nil, fmt.Errorf("list revisions for release %q: %w", releaseName, err)
	}

	return h, nil
}

func storageHistoryCall(ctx context.Context, name string, version int) historyCall {
	call, _ := ctx.Value(historyCallKey{name: name, version: version}).(historyCall)

	return call
}

func sameRevisionMetadata(a, b Revision) bool {
	return a.Version == b.Version && a.Name == b.Name && a.Namespace == b.Namespace && a.Status == b.Status && a.Multipart == b.Multipart && a.Deleting == b.Deleting && maps.Equal(a.Annotations, b.Annotations)
}
