package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"

	v2release "github.com/werf/nelm/v2/pkg/helm/intern/release/v2"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

var (
	_ RevisionLoader = (*History)(nil)
	_ RevisionLoader = (*ReleaseStorage)(nil)
)

type loadRevisionFunc func(ctx context.Context, revision Revision, opts LoadRevisionOptions) (*RevisionData, error)

type RevisionLoader interface {
	LoadRevision(ctx context.Context, revision Revision, opts LoadRevisionOptions) (*RevisionData, error)
}

// LazyRelease is a release revision whose stored groups are read on first use. Values made by
// WithStatus share the body and the groups read so far, but each keeps its own status. Not safe
// for concurrent use.
type LazyRelease struct {
	body   *lazyReleaseBody
	status helmreleasecommon.Status
}

// NewLazyRelease wraps a whole release held in memory.
func NewLazyRelease(rel helmrel.Accessor) *LazyRelease {
	return &LazyRelease{
		body: &lazyReleaseBody{
			full:     rel,
			revision: NewRevisionFromAccessor(rel),
		},
		status: helmreleasecommon.Status(rel.Status()),
	}
}

// NewLazyReleaseFromRevision returns a stored revision without reading its body.
func NewLazyReleaseFromRevision(revision Revision, loader RevisionLoader) *LazyRelease {
	return &LazyRelease{
		body: &lazyReleaseBody{
			loader:   loader,
			revision: revision,
		},
		status: helmreleasecommon.Status(revision.Status),
	}
}

// Data reads the requested groups that were not read yet. The returned projection has the stored
// status, and the groups it points to are shared by all values of the release and must not be
// modified.
func (r *LazyRelease) Data(ctx context.Context, opts LoadRevisionOptions) (*RevisionData, error) {
	data, err := r.data(ctx, opts, r.loadRevision)
	if err != nil {
		return nil, fmt.Errorf("get revision data: %w", err)
	}

	projection := *data

	return &projection, nil
}

// Load reads the requested groups that were not read yet. A release held in memory is already
// whole.
func (r *LazyRelease) Load(ctx context.Context, opts LoadRevisionOptions) error {
	if r.body.loader == nil {
		return nil
	}

	if _, err := r.data(ctx, opts, r.loadRevision); err != nil {
		return fmt.Errorf("load revision groups: %w", err)
	}

	return nil
}

func (r *LazyRelease) MarshalJSON() ([]byte, error) {
	if r == nil {
		return []byte("null"), nil
	}

	if r.body == nil {
		return nil, errors.New("release is empty")
	}

	full, err := r.loadedRelease()
	if err != nil {
		return nil, fmt.Errorf("get release %q revision %d: %w", r.Name(), r.Version(), err)
	}

	rel, err := full.Copy()
	if err != nil {
		return nil, fmt.Errorf("copy release: %w", err)
	}

	if status := r.Status(); status != "" {
		rel.SetStatus(status)
	}

	releaser := rel.Releaser()

	payload, err := json.Marshal(releaser)
	if err != nil {
		return nil, fmt.Errorf("marshal release payload: %w", err)
	}

	data, err := json.Marshal(versionedReleaseEnvelope{
		Release: payload,
		Version: ReleaserVersion(releaser),
	})
	if err != nil {
		return nil, fmt.Errorf("marshal versioned release envelope: %w", err)
	}

	return data, nil
}

func (r *LazyRelease) Name() string {
	return r.body.revision.Name
}

func (r *LazyRelease) Namespace() string {
	return r.body.revision.Namespace
}

// Release returns a copy of the whole release with the status of this value, reading the groups
// that were not read yet.
func (r *LazyRelease) Release(ctx context.Context) (helmrel.Accessor, error) {
	return r.release(ctx, r.loadRevision)
}

func (r *LazyRelease) Revision() Revision {
	revision := r.body.revision
	if r.body.loader != nil && r.body.data != nil {
		revision = r.body.data.Revision
		if revision.Annotations[storageAnnotationReleaseVersion] != storageAnnotationReleaseVersionV1 {
			revision.Annotations = nil
		} else {
			revision.Annotations = maps.Clone(revision.Annotations)
		}
	}

	revision.Status = r.Status().String()

	return revision
}

// Status is the status of this value or, until one is known, the stored one.
func (r *LazyRelease) Status() helmreleasecommon.Status {
	if r.status == "" && r.body.data != nil {
		return helmreleasecommon.Status(r.body.data.Revision.Status)
	}

	return r.status
}

func (r *LazyRelease) UnmarshalJSON(data []byte) error {
	var env versionedReleaseEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		return fmt.Errorf("unmarshal versioned release envelope: %w", err)
	}

	var releaser helmrel.Releaser
	switch env.Version {
	case ReleaseVersionV1:
		rel := &helmrelease.Release{}
		if err := json.Unmarshal(env.Release, rel); err != nil {
			return fmt.Errorf("unmarshal v1 release: %w", err)
		}

		if rel.Info == nil || rel.Info.Status == "" {
			return errors.New("v1 release info with a status is required")
		}

		releaser = rel
	case ReleaseVersionV2:
		rel := &v2release.Release{}
		if err := json.Unmarshal(env.Release, rel); err != nil {
			return fmt.Errorf("unmarshal v2 release: %w", err)
		}

		if rel.Info == nil || rel.Info.Status == "" {
			return errors.New("v2 release info with a status is required")
		}

		releaser = rel
	default:
		return fmt.Errorf("unknown release version %q", env.Version)
	}

	acc, err := helmrel.NewAccessor(releaser)
	if err != nil {
		return fmt.Errorf("wrap release: %w", err)
	}

	*r = *NewLazyRelease(acc)

	return nil
}

func (r *LazyRelease) Version() int {
	return r.body.revision.Version
}

func (r *LazyRelease) WithStatus(status helmreleasecommon.Status) *LazyRelease {
	return &LazyRelease{
		body:   r.body,
		status: status,
	}
}

func (r *LazyRelease) data(ctx context.Context, opts LoadRevisionOptions, load loadRevisionFunc) (*RevisionData, error) {
	body := r.body

	if body.loader == nil {
		if body.data == nil {
			rls, err := ReleaserToV1Release(body.full.Releaser())
			if err != nil {
				return nil, fmt.Errorf("convert release: %w", err)
			}

			body.data = revisionDataFromRelease(rls)
		}

		return body.data, nil
	}

	if body.data == nil {
		data, err := load(ctx, body.revision, opts)
		if err != nil {
			return nil, fmt.Errorf("load revision %d of release %q: %w", body.revision.Version, body.revision.Name, err)
		}

		want, got := body.revision, data.Revision
		if got.Name != want.Name || got.Namespace != want.Namespace || want.Version != 0 && got.Version != want.Version {
			return nil, fmt.Errorf("%w: loaded revision %d of release %q (namespace: %q) instead of revision %d of release %q (namespace: %q)", ErrReleaseUndecodable, got.Version, got.Name, got.Namespace, want.Version, want.Name, want.Namespace)
		}

		// The latest revision is selected by version zero, and the remaining groups must be read
		// from the revision that was selected.
		body.revision.Version = got.Version
		body.data = data

		return data, nil
	}

	missing := LoadRevisionOptions{
		Archive:   opts.Archive && !body.data.Loaded.Archive,
		Resources: opts.Resources && !body.data.Loaded.Resources,
	}
	if !missing.Archive && !missing.Resources {
		return body.data, nil
	}

	extra, err := load(ctx, body.revision, missing)
	if err != nil {
		return nil, fmt.Errorf("load missing groups of revision %d of release %q: %w", body.revision.Version, body.revision.Name, err)
	}

	if missing.Resources {
		body.data.Resources, body.data.Config = extra.Resources, extra.Config
		body.data.Loaded.Resources = true
	}

	if missing.Archive {
		body.data.Archive = extra.Archive
		body.data.Loaded.Archive = true
	}

	return body.data, nil
}

func (r *LazyRelease) loadRevision(ctx context.Context, revision Revision, opts LoadRevisionOptions) (*RevisionData, error) {
	data, err := r.body.loader.LoadRevision(ctx, revision, opts)
	if err != nil {
		return nil, fmt.Errorf("read stored revision: %w", err)
	}

	return data, nil
}

func (r *LazyRelease) loadedRelease() (helmrel.Accessor, error) {
	body := r.body
	if body.full != nil {
		return body.full, nil
	}

	if body.data == nil || !body.data.Loaded.Resources || !body.data.Loaded.Archive {
		return nil, errors.New("release is not loaded as a whole")
	}

	full, err := helmrel.NewAccessor(revisionDataRelease(body.data))
	if err != nil {
		return nil, fmt.Errorf("wrap release: %w", err)
	}

	body.full = full

	return full, nil
}

func (r *LazyRelease) release(ctx context.Context, load loadRevisionFunc) (helmrel.Accessor, error) {
	if r.body.full == nil {
		if _, err := r.data(ctx, LoadRevisionOptions{Archive: true, Resources: true}, load); err != nil {
			return nil, fmt.Errorf("load whole release: %w", err)
		}
	}

	full, err := r.loadedRelease()
	if err != nil {
		return nil, fmt.Errorf("get release %q revision %d: %w", r.Name(), r.Version(), err)
	}

	rel, err := full.Copy()
	if err != nil {
		return nil, fmt.Errorf("copy release: %w", err)
	}

	if status := r.Status(); status != "" {
		rel.SetStatus(status)
	}

	return rel, nil
}

// resourcesRelease returns the release with at least its resources group, reading it if needed.
// A release held in memory is returned as is and must not be modified.
func (r *LazyRelease) resourcesRelease(ctx context.Context) (helmrel.Accessor, error) {
	if r.body.loader == nil {
		return r.body.full, nil
	}

	data, err := r.data(ctx, LoadRevisionOptions{Resources: true}, r.loadRevision)
	if err != nil {
		return nil, fmt.Errorf("load resources group: %w", err)
	}

	rel, err := helmrel.NewAccessor(revisionDataRelease(data))
	if err != nil {
		return nil, fmt.Errorf("wrap release resources: %w", err)
	}

	return rel, nil
}

type lazyReleaseBody struct {
	data *RevisionData
	full helmrel.Accessor
	// loader is nil for a release that is held in memory as a whole.
	loader   RevisionLoader
	revision Revision
}

type versionedReleaseEnvelope struct {
	Version string          `json:"version"`
	Release json.RawMessage `json:"release"`
}
