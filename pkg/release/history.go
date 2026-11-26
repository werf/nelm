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

type Historier interface {
	CreateRelease(ctx context.Context, rel helmrel.Accessor) error
	UpdateReleaseState(ctx context.Context, revision Revision, state RevisionState, opts UpdateReleaseStateOptions) error
	DeleteRelease(ctx context.Context, name string, revision int) error
}

type UpdateReleaseStateOptions struct {
	// KeepDeployedTimestamps leaves the first and last deployed times of the release as they are
	// instead of setting them to now.
	KeepDeployedTimestamps bool
}

type History struct {
	markedHeads     map[string]bool
	orphanStates    []Revision
	plannedRollback int
	releaseName     string
	revisions       []Revision
	storage         ReleaseStorager
	updateLock      sync.Mutex
}

// CheckMutation reports whether an explicit recovery rollback must publish even with unchanged resources.
// A read-only plan omits the same interrupted Helm rollback that a locked mutation removes.
func (h *History) CheckMutation(ctx context.Context, opts CheckMutationOptions) (bool, error) {
	h.updateLock.Lock()
	defer h.updateLock.Unlock()

	deployedMultipart := map[int]bool{}

	lastVersion := 0
	for _, r := range h.orphanStates {
		deployedMultipart[r.Version] = r.Status == helmreleasecommon.StatusDeployed.String()
		lastVersion = max(lastVersion, r.Version)
	}

	for _, r := range h.revisions {
		if r.Multipart && r.Status == helmreleasecommon.StatusDeployed.String() {
			deployedMultipart[r.Version] = true
		}

		lastVersion = max(lastVersion, r.Version)
		if r.Multipart && r.HeadStatus == helmreleasecommon.StatusUninstalling.String() && r.Status != r.HeadStatus {
			log.Default.Warn(ctx, "Release %q revision %d: ignored an unsuccessful Helm uninstall; using saved Nelm state", r.Name, r.Version)
		}
	}

	for i := len(h.revisions) - 1; i >= 1; i-- {
		result := h.revisions[i]

		native := result.Multipart || result.Annotations[storageAnnotationReleaseVersion] == storageAnnotationReleaseVersionV1
		if native && (result.Status == helmreleasecommon.StatusDeployed.String() || result.Status == helmreleasecommon.StatusSuperseded.String()) {
			break
		}

		if !h.isUnmarkedHelmRevision(result) || (result.Status != helmreleasecommon.StatusDeployed.String() && result.Status != helmreleasecommon.StatusFailed.String()) {
			continue
		}

		pending := h.revisions[i-1]
		if pending.Version+1 != result.Version || !h.helmPendingAfterMultipart(pending, deployedMultipart) {
			continue
		}

		rel, err := h.storage.GetRelease(ctx, pending.Name, pending.Version)
		if errors.Is(err, ErrRevisionUnpublished) {
			continue
		}

		if err != nil {
			return false, fmt.Errorf("inspect Helm rollback revision %d: %w", pending.Version, err)
		}

		body, err := ReleaserToV1Release(rel.Releaser())
		if err != nil {
			return false, err
		}

		if body.Chart != nil && body.Chart.Metadata != nil {
			if _, marked := body.Chart.Metadata.Annotations[multipartOriginAnnotation]; marked {
				continue
			}
		}

		if body.Manifest == multipartManifest {
			continue
		}

		source := pending.Version - 1
		if opts.RollbackRevision != source {
			return false, fmt.Errorf("release %q has an interrupted Helm rollback followed by revision %d; use Nelm to roll back explicitly to revision %d", pending.Name, result.Version, source)
		}

		return true, nil
	}

	if len(h.revisions) == 0 {
		return false, nil
	}

	last := h.revisions[len(h.revisions)-1]
	if last.Version != lastVersion || !h.helmPendingAfterMultipart(last, deployedMultipart) {
		return false, nil
	}

	if opts.ReadOnly {
		h.plannedRollback = last.Version
	} else {
		if !opts.ReleaseLocked {
			return false, fmt.Errorf("cleaning interrupted Helm rollback revision %d requires the release lock", last.Version)
		}

		if err := h.deleteHelmRollback(ctx, last); err != nil {
			return false, fmt.Errorf("remove interrupted Helm rollback revision %d: %w", last.Version, err)
		}

		h.revisions = h.revisions[:len(h.revisions)-1]
		h.plannedRollback = 0
	}

	log.Default.Warn(ctx, "Ignoring interrupted Helm rollback of release %q at revision %d", last.Name, last.Version)

	return false, nil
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

	if err := h.refresh(context.WithoutCancel(ctx)); err != nil {
		return fmt.Errorf("refresh release history: %w", err)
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

	if last, ok := lo.Last(h.revisions); ok && last.Version == h.plannedRollback {
		return slices.Clone(h.revisions[:len(h.revisions)-1])
	}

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

func (h *History) deleteHelmRollback(ctx context.Context, revision Revision) error {
	if storage, ok := h.storage.(*releaseStorage); ok {
		if b, ok := storage.backend.(*kubeStorageBackend); ok {
			head, err := b.getObjectMetadata(ctx, revision.Namespace, storageKey(revision.Name, revision.Version))
			if err != nil {
				return err
			}

			if _, marked := head.Annotations[storageAnnotationReleaseVersion]; marked || head.Labels[storageLabelStatus] != revision.Status || head.Labels[storageLabelOwner] != storageOwner || head.Labels[storageLabelName] != revision.Name || head.Labels[storageLabelVersion] != fmt.Sprint(revision.Version) {
				return fmt.Errorf("pending Helm rollback revision %d changed since the history was read", revision.Version)
			}

			return b.deleteMultipartObject(ctx, head)
		}
	}

	if err := h.storage.Delete(ctx, revision.Name, revision.Version); err != nil {
		return fmt.Errorf("delete pending revision: %w", err)
	}

	return nil
}

func (h *History) helmPendingAfterMultipart(r Revision, deployed map[int]bool) bool {
	return deployed[r.Version-1] && r.Status == helmreleasecommon.StatusPendingRollback.String() && h.isUnmarkedHelmRevision(r)
}

func (h *History) isUnmarkedHelmRevision(r Revision) bool {
	return !r.Multipart && !h.markedHeads[storageKey(r.Name, r.Version)] && r.Annotations[storageAnnotationReleaseVersion] == ""
}

func (h *History) refresh(ctx context.Context) error {
	storage, ok := h.storage.(*releaseStorage)
	if !ok {
		revisions, err := h.storage.Revisions(ctx, h.releaseName)
		if err != nil {
			return fmt.Errorf("list revisions: %w", err)
		}

		h.revisions = revisions

		return nil
	}

	objects, orphans, err := storage.revisionSnapshot(ctx, h.releaseName, true)
	if err != nil {
		return err
	}

	revisions, err := objectRevisions(ctx, objects, true, true)
	if err != nil {
		return err
	}

	states, err := objectRevisions(ctx, orphans, true, true)
	if err != nil {
		return err
	}

	marked := map[string]bool{}
	for _, obj := range objects {
		if value, found := obj.Annotations[storageAnnotationReleaseVersion]; found && value != storageAnnotationReleaseVersionV1 {
			marked[obj.Key] = true
		}
	}

	h.markedHeads, h.orphanStates, h.revisions = marked, states, revisions
	h.plannedRollback = 0

	return nil
}

type CheckMutationOptions struct {
	ReadOnly         bool
	ReleaseLocked    bool
	RollbackRevision int
}

func BuildHistory(ctx context.Context, releaseName string, historyStorage ReleaseStorager) (*History, error) {
	h := &History{releaseName: releaseName, storage: historyStorage}

	err := h.refresh(ctx)
	if err != nil {
		return nil, fmt.Errorf("list revisions for release %q: %w", releaseName, err)
	}

	return h, nil
}
