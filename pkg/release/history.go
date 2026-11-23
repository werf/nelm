package release

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/samber/lo"

	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
)

var _ Historier = (*History)(nil)

type UpdateReleaseStateOptions = UpdateReleaseOptions

type Historier interface {
	CreateRelease(ctx context.Context, rel helmrel.Accessor) error
	UpdateRelease(ctx context.Context, rel helmrel.Accessor, opts UpdateReleaseOptions) error
	UpdateReleaseState(ctx context.Context, rel helmrel.Accessor, opts UpdateReleaseStateOptions) error
	DeleteRelease(ctx context.Context, name string, revision int) error
}

type UpdateReleaseOptions struct {
	// KeepDeployedTimestamps leaves the first and last deployed times of the release as they are
	// instead of setting them to now.
	KeepDeployedTimestamps bool
}

type History struct {
	releaseName string
	revisions   []Revision
	storage     ReleaseStorager
	updateLock  sync.Mutex
}

func (h *History) CreateRelease(ctx context.Context, rel helmrel.Accessor) error {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	now := time.Now()
	rel.SetFirstDeployed(now)
	rel.SetLastDeployed(now)

	// A failed plan cancels ctx but must still record the revision.
	if err := h.storage.Create(context.WithoutCancel(ctx), rel); err != nil {
		return fmt.Errorf("create release %q (namespace: %q, revision: %d): %w", rel.Name(), rel.Namespace(), rel.Version(), err)
	}

	h.revisions = append(h.revisions, NewRevisionFromAccessor(rel))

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

	h.revisions = slices.Delete(h.revisions, i, i+1)

	return nil
}

func (h *History) LoadRevisionData(ctx context.Context, revision Revision, opts LoadRevisionDataOptions) (*RevisionData, error) {
	data, err := h.storage.LoadRevisionData(ctx, revision, opts)
	if err != nil {
		return nil, fmt.Errorf("load revision data: %w", err)
	}

	return data, nil
}

func (h *History) Release(ctx context.Context, version int) (helmrel.Accessor, error) {
	rel, err := h.storage.GetRelease(ctx, h.releaseName, version)
	if err != nil {
		return nil, fmt.Errorf("get release %q (revision: %d): %w", h.releaseName, version, err)
	}

	return rel, nil
}

func (h *History) Revisions() []Revision {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	return slices.Clone(h.revisions)
}

func (h *History) UpdateRelease(ctx context.Context, rel helmrel.Accessor, opts UpdateReleaseOptions) error {
	return h.updateRelease(ctx, rel, opts, false)
}

func (h *History) UpdateReleaseState(ctx context.Context, rel helmrel.Accessor, opts UpdateReleaseStateOptions) error {
	return h.updateRelease(ctx, rel, opts, true)
}

func (h *History) updateRelease(ctx context.Context, rel helmrel.Accessor, opts UpdateReleaseOptions, stateOnly bool) error {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	if !opts.KeepDeployedTimestamps {
		now := time.Now()
		rel.SetFirstDeployed(now)
		rel.SetLastDeployed(now)
	}

	var writeErr error
	if stateOnly {
		rls, err := ReleaserToV1Release(rel.Releaser())
		if err != nil {
			return fmt.Errorf("prepare release state: %w", err)
		}

		writeErr = h.storage.UpdateRevisionState(context.WithoutCancel(ctx), NewRevisionFromAccessor(rel), revisionStateFromRelease(rls))
	} else {
		writeErr = h.storage.Update(context.WithoutCancel(ctx), rel)
	}

	if writeErr != nil {
		return fmt.Errorf("update release %q (namespace: %q, revision: %d): %w", rel.Name(), rel.Namespace(), rel.Version(), writeErr)
	}

	_, i, found := lo.FindIndexOf(h.revisions, func(existing Revision) bool {
		return existing.Version == rel.Version()
	})
	if !found {
		return fmt.Errorf("release %q (namespace: %q, revision: %d) not found in history", rel.Name(), rel.Namespace(), rel.Version())
	}

	updated := NewRevisionFromAccessor(rel)
	updated.Multipart, updated.StoragePhase = h.revisions[i].Multipart, h.revisions[i].StoragePhase
	h.revisions[i] = updated

	return nil
}

func BuildHistory(ctx context.Context, releaseName string, historyStorage ReleaseStorager) (*History, error) {
	revisions, err := historyStorage.Revisions(ctx, releaseName)
	if err != nil {
		return nil, fmt.Errorf("list revisions for release %q: %w", releaseName, err)
	}

	return &History{
		releaseName: releaseName,
		revisions:   revisions,
		storage:     historyStorage,
	}, nil
}
