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
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/log"
)

var _ Historier = (*History)(nil)

type UpdateReleaseStateOptions = UpdateReleaseOptions

type Historier interface {
	CreateRelease(ctx context.Context, rel helmrel.Accessor) error
	UpdateRelease(ctx context.Context, rel helmrel.Accessor, opts UpdateReleaseOptions) error
	UpdateReleaseState(ctx context.Context, revision Revision, state RevisionState, opts UpdateReleaseStateOptions) error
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

// CheckMutation returns whether a recovery rollback must publish a native revision, even
// when its resources already match the cluster. Other mutations reject that history.
func (h *History) CheckMutation(ctx context.Context, rollbackRevision int) (bool, error) {
	revisions := h.Revisions()
	for _, revision := range revisions {
		if revision.HeadStatus == helmreleasecommon.StatusUninstalling.String() && revision.Status != revision.HeadStatus {
			log.Default.Warn(ctx, "Release %q revision %d: ignored an unsuccessful Helm uninstall; using saved Nelm state", revision.Name, revision.Version)
		}
	}

	recoveryRevision, externalSuccess := nativeRecoveryRevision(revisions)
	if externalSuccess && recoveryRevision == 0 {
		return false, fmt.Errorf("release %q has successful external revisions after Nelm multipart storage, but no confirmed native recovery revision; inspect release history and cluster resources before manual recovery", h.releaseName)
	}

	if externalSuccess && (rollbackRevision == 0 || rollbackRevision != recoveryRevision) {
		return false, fmt.Errorf("release %q has successful external revisions after Nelm multipart storage; automatic reconciliation is unsupported; use Nelm to roll back explicitly to revision %d and inspect cluster resources", h.releaseName, recoveryRevision)
	}

	return externalSuccess, nil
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

	revisions, err := h.storage.Revisions(context.WithoutCancel(ctx), rel.Name())
	if err != nil {
		return fmt.Errorf("refresh release history: %w", err)
	}

	h.revisions = revisions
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

	rls, err := revisionDataRelease(data)
	if err != nil {
		return nil, false, fmt.Errorf("assemble last release: %w", err)
	}

	rel, err := helmrel.NewAccessor(rls)
	if err != nil {
		return nil, false, fmt.Errorf("wrap last release: %w", err)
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
			return nil, false, ErrRevisionDeleting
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
	data, err := h.storage.LoadRevision(ctx, revision, opts)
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
			return Revision{}, ErrRevisionDeleting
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

func (h *History) UpdateRelease(ctx context.Context, rel helmrel.Accessor, opts UpdateReleaseOptions) error {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	if !opts.KeepDeployedTimestamps {
		now := time.Now()
		rel.SetFirstDeployed(now)
		rel.SetLastDeployed(now)
	}

	if err := h.storage.Update(context.WithoutCancel(ctx), rel); err != nil {
		return fmt.Errorf("update release: %w", err)
	}

	revisions, err := h.storage.Revisions(context.WithoutCancel(ctx), h.releaseName)
	if err != nil {
		return fmt.Errorf("refresh release history: %w", err)
	}

	h.revisions = revisions

	return nil
}

func (h *History) UpdateReleaseState(ctx context.Context, revision Revision, state RevisionState, opts UpdateReleaseStateOptions) error {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	if !opts.KeepDeployedTimestamps {
		state.FirstDeployed = time.Now()
		state.LastDeployed = state.FirstDeployed
	}

	if err := h.storage.UpdateRevisionState(context.WithoutCancel(ctx), revision, state); err != nil {
		return fmt.Errorf("update release state: %w", err)
	}

	for i := range h.revisions {
		if h.revisions[i].Version == revision.Version {
			h.revisions[i].Status = state.Status.String()

			return nil
		}
	}

	return fmt.Errorf("revision %d not found in release history", revision.Version)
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
