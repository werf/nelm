package release

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	kdutil "github.com/werf/kubedog/pkg/dyntracker/util"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/log"
)

type helmHeadDiagnostic struct {
	Name      string `json:"name"`
	Namespace string `json:"namespace"`
	Version   int    `json:"version"`
	Manifest  string `json:"manifest"`
	Info      *struct {
		Annotations      map[string]string `json:"annotations"`
		LastDeployed     json.RawMessage   `json:"last_deployed"`
		Description      string            `json:"description"`
		RollbackRevision *int              `json:"rollback_revision"`
	} `json:"info"`
	Chart *struct {
		Metadata *struct {
			ReleaseSummaryChart

			Annotations map[string]string `json:"annotations"`
		} `json:"metadata"`
	} `json:"chart"`
}

func (s *releaseStorage) LoadRevision(ctx context.Context, revision Revision, opts LoadRevisionOptions) (*RevisionData, error) {
	if revision.Version == 0 && revision.Name != "" && revision.Namespace != "" {
		revisions, err := s.readableRevisions(ctx, revision.Namespace, revision.Name)
		if err != nil {
			return nil, err
		}

		if len(revisions) == 0 {
			return nil, ErrReleaseNotFound
		}

		revision = revisions[len(revisions)-1]
	}

	if revision.Deleting {
		return nil, deletingRevisionError(revision)
	}

	if revision.Name == "" || revision.Namespace == "" || revision.Version <= 0 {
		return nil, errors.New("release name, namespace and a positive revision are required")
	}

	backend, kubernetes := s.backend.(*kubeStorageBackend)
	expectedHead, expectedState, readOnly := s.cachedRevisionMetadata(revision)
	cache := s.revisionCache(revision.Namespace, revision.Name, revision.Version, false)
	metadataHead := revision.Multipart || expectedHead != nil && expectedState != nil && expectedState.head == expectedHead || hasOrdinaryRevision(cache)

	readHead := s.backend.get
	if kubernetes && metadataHead {
		readHead = backend.getObjectMetadata
	}

	head, err := readHead(ctx, revision.Namespace, storageKey(revision.Name, revision.Version))
	if err != nil {
		return nil, err
	}

	if kubernetes {
		var cache *kdutil.Concurrent[*revisionCache]

		if cachedObjectMatches(head, expectedHead) && expectedState != nil && expectedState.head == expectedHead {
			cache = s.revisionCache(revision.Namespace, revision.Name, revision.Version, true)
			if cache != nil {
				observed, err := backend.currentStateMetadata(ctx, expectedState, cache)
				if err != nil && !errors.Is(err, ErrReleaseNotFound) {
					return nil, err
				}

				if observed != nil && observed.deleting {
					revision.deletingObject = observed.Key
					return nil, deletingRevisionError(revision)
				}

				expectedState = observed
			}
		}

		obj, state, err := backend.loadLinkedMultipartState(ctx, head, revision, expectedState, cache)
		if err != nil {
			return nil, err
		}

		if state != nil {
			if readOnly {
				cache = nil
			}

			return backend.loadMultipartDataCached(ctx, obj, state, opts.selected(revision.Version, state.Info.Status.String()), cache)
		}
	}

	if readOnly {
		cache = nil
	} else if cache == nil && kubernetes {
		cache = s.revisionCache(revision.Namespace, revision.Name, revision.Version, true)
	}

	_, rls, _, err := s.loadOrdinaryRevision(ctx, head, cache)
	if err != nil {
		return nil, err
	}

	origin, err := multipartStubOrigin(rls)
	if err != nil {
		return nil, err
	}

	if rls.Manifest == multipartManifest {
		if origin.Name != revision.Name || origin.Namespace != revision.Namespace || origin.Revision != revision.Version {
			return nil, fmt.Errorf("%w: revision %d of release %q is a copied Helm multipart stub without its own payload", ErrRevisionUnpublished, revision.Version, revision.Name)
		}

		return nil, fmt.Errorf("%w: revision %d of release %q has a multipart stub but its state is unavailable; retry reading and check the storage objects", ErrReleaseUndecodable, revision.Version, revision.Name)
	}

	opts = opts.selected(revision.Version, rls.Info.Status.String())

	data := &RevisionData{
		Revision:  revisionFromRelease(rls),
		State:     revisionStateFromRelease(rls),
		Labels:    maps.Clone(rls.Labels),
		Loaded:    opts,
		Published: true,
	}
	if rls.Chart != nil && rls.Chart.Metadata != nil {
		data.Chart = &ReleaseSummaryChart{
			Name:       rls.Chart.Metadata.Name,
			Version:    rls.Chart.Metadata.Version,
			AppVersion: rls.Chart.Metadata.AppVersion,
		}
	}

	if opts.Resources {
		data.Resources = revisionResourcesFromRelease(rls)
	}

	if opts.Config {
		data.Config = rls.Config
	}

	if opts.Defaults && rls.Chart != nil {
		data.Defaults = rls.Chart.Values
	}

	if opts.Archive {
		if rls.Chart != nil {
			chart := *rls.Chart
			chart.Values = nil
			data.Archive = &chart
		}

		data.ArchiveResources = rls.Info.Resources
	}

	if cache != nil {
		return cloneRevisionData(data)
	}

	return data, nil
}

func (s *releaseStorage) loadFullRevision(ctx context.Context, revision Revision) (helmrel.Accessor, error) {
	data, err := s.LoadRevision(ctx, revision, LoadRevisionOptions{
		Resources: true,
		Config:    true,
		Defaults:  true,
		Archive:   true,
	})
	if err != nil {
		return nil, err
	}

	return FullRevisionAccessor(ctx, data)
}

func (b *kubeStorageBackend) loadMultipartData(ctx context.Context, obj *storedObject, state *multipartState, opts LoadRevisionOptions) (*RevisionData, error) {
	return b.loadMultipartDataCached(ctx, obj, state, opts, nil)
}

func (b *kubeStorageBackend) loadMultipartDataCached(ctx context.Context, obj *storedObject, state *multipartState, opts LoadRevisionOptions, cache *kdutil.Concurrent[*revisionCache]) (*RevisionData, error) {
	if state.Phase != multipartPhasePublished && (opts.Resources || opts.Config || opts.Defaults || opts.Archive) {
		return nil, fmt.Errorf("%w: release %q revision %d (%s)", ErrRevisionUnpublished, state.Name, state.Revision, state.Phase)
	}

	data := &RevisionData{
		Revision: Revision{
			Multipart:   true,
			Name:        state.Name,
			Namespace:   state.Namespace,
			Version:     state.Revision,
			Status:      state.Info.Status.String(),
			Annotations: maps.Clone(obj.Annotations),
		},
		State:     state.Info,
		Chart:     copyMultipartChartSummary(state.ChartSummary),
		Labels:    multipartUserLabels(obj.Labels),
		Loaded:    opts,
		Multipart: true,
		Published: state.Phase == multipartPhasePublished,
	}
	for _, name := range multipartGroups {
		wanted := map[string]bool{
			"resources": opts.Resources,
			"config":    opts.Config,
			"defaults":  opts.Defaults,
			"archive":   opts.Archive,
		}[name]
		if !wanted {
			continue
		}

		group, err := b.loadRevisionGroup(ctx, obj, state, name, cache)
		if err != nil {
			return nil, fmt.Errorf("release %q revision %d group %q: %w", state.Name, state.Revision, name, err)
		}

		switch name {
		case "resources":
			data.Resources = group.Resources
		case "config":
			data.Config = group.Config
		case "defaults":
			data.Defaults = group.Defaults
		case "archive":
			data.Archive, data.ArchiveResources = group.Archive, group.ArchiveResources
		}
	}

	return data, nil
}

func (b *kubeStorageBackend) decodeRevisionGroup(ctx context.Context, obj *storedObject, state *multipartState, name string) (*RevisionData, error) {
	body, err := b.readMultipartGroup(ctx, obj, state, name)
	if err != nil {
		return nil, err
	}

	data := &RevisionData{}

	descriptor := state.Groups[name]
	switch name {
	case "resources":
		data.Resources = &RevisionResources{}

		err = decodeMultipartGroup(body, descriptor, data.Resources)
		if len(data.Resources.Hooks) == 0 {
			data.Resources.Hooks = nil
		}
	case "config":
		err = decodeMultipartGroup(body, descriptor, &data.Config)
		if len(data.Config) == 0 {
			data.Config = nil
		}
	case "defaults":
		err = decodeMultipartGroup(body, descriptor, &data.Defaults)
	case "archive":
		var archive multipartArchive
		if err = decodeMultipartGroup(body, descriptor, &archive); err == nil {
			data.Archive = archive.Chart
			if len(archive.Resources) != 0 {
				data.ArchiveResources = make(map[string][]runtime.Object, len(archive.Resources))
				for kind, objects := range archive.Resources {
					if objects == nil {
						data.ArchiveResources[kind] = nil
						continue
					}

					data.ArchiveResources[kind] = []runtime.Object{}
					for index, object := range objects {
						if bytes.Equal(object, []byte("null")) {
							data.ArchiveResources[kind] = append(data.ArchiveResources[kind], nil)
							continue
						}

						var value unstructured.Unstructured
						if value.UnmarshalJSON(object) != nil {
							err = fmt.Errorf("invalid archived resource at index %d", index)
							break
						}

						data.ArchiveResources[kind] = append(data.ArchiveResources[kind], &value)
					}

					if err != nil {
						break
					}
				}
			}
		}
	}

	if err != nil {
		return nil, fmt.Errorf("%w: decode group: %w", ErrReleaseUndecodable, err)
	}

	return data, nil
}

func (b *kubeStorageBackend) readMultipartGroup(ctx context.Context, obj *storedObject, state *multipartState, name string) ([]byte, error) {
	namespace := obj.Namespace
	descriptor := state.Groups[name]

	var body bytes.Buffer
	for index := 0; index < descriptor.PartCount; index++ {
		key := multipartPartName(state, name, descriptor.Generation, index)

		part, err := b.get(ctx, namespace, key)
		if errors.Is(err, ErrReleaseNotFound) {
			current, checkErr := b.get(ctx, namespace, obj.Key)
			if errors.Is(checkErr, ErrReleaseNotFound) || checkErr == nil && (current.UID != obj.UID) {
				return nil, fmt.Errorf("multipart state %q changed while reading part %q; retry the read", obj.Key, key)
			}

			if checkErr != nil {
				return nil, fmt.Errorf("check state for missing part %q: %w", key, checkErr)
			}

			if current.ResourceVersion != obj.ResourceVersion {
				active, err := decodeMultipartState(current)
				if err != nil {
					return nil, err
				}

				if active.Groups[name].Generation != descriptor.Generation {
					return nil, fmt.Errorf("multipart group %q changed while reading part %q; retry the read", name, key)
				}
			}

			return nil, fmt.Errorf("%w: part %q is missing", ErrReleaseUndecodable, key)
		}

		if err != nil {
			return nil, fmt.Errorf("read part %q: %w", key, err)
		}

		if part.Namespace != namespace || part.Key != key || part.DataKey != multipartChunkKey || part.Labels[storageLabelOwner] != multipartOwner || part.Labels[storageLabelName] != state.Name || part.Labels[storageLabelVersion] != fmt.Sprint(state.Revision) || part.Labels[multipartRoleLabel] != "part" || part.Labels[multipartGroupLabel] != name || part.Labels[multipartGenerationLabel] != descriptor.Generation {
			return nil, fmt.Errorf("%w: part %q has invalid ownership or identity", ErrReleaseUndecodable, key)
		}

		chunk := part.Body
		if b.multipartBase64 {
			chunk, err = base64.StdEncoding.DecodeString(string(chunk))
			if err != nil {
				return nil, fmt.Errorf("%w: decode part %q: %w", ErrReleaseUndecodable, key, err)
			}
		}

		if len(chunk) == 0 || body.Len()+len(chunk) > descriptor.CompressedSize {
			return nil, fmt.Errorf("%w: part %q exceeds declared group size or is empty", ErrReleaseUndecodable, key)
		}

		body.Write(chunk)
	}

	return body.Bytes(), nil
}

func (opts LoadRevisionOptions) selected(version int, status string) LoadRevisionOptions {
	if slices.Contains(opts.FullForVersions, version) {
		opts.Resources, opts.Config, opts.Defaults, opts.Archive = true, true, true, true
	} else if opts.CompareDeployed && status == "deployed" {
		opts.Resources, opts.Config = true, true
	}

	opts.CompareDeployed = false
	opts.FullForVersions = nil

	return opts
}

func FullRevisionAccessor(ctx context.Context, data *RevisionData) (helmrel.Accessor, error) {
	rls, err := revisionDataRelease(data)
	if err != nil {
		return nil, err
	}

	acc, err := helmrel.NewAccessor(rls)
	if err != nil {
		return nil, fmt.Errorf("wrap release: %w", err)
	}

	return acc, nil
}

func classifyMultipartHead(ctx context.Context, diagnostic *helmHeadDiagnostic, obj *storedObject, revision Revision) (Revision, error) {
	if diagnostic.Manifest != multipartManifest {
		return revision, nil
	}

	if diagnostic.Name != revision.Name || diagnostic.Namespace != revision.Namespace || diagnostic.Version != revision.Version {
		return revision, fmt.Errorf("%w: multipart head %q has inconsistent release identity", ErrReleaseUndecodable, obj.Key)
	}

	if diagnostic.Chart == nil || diagnostic.Chart.Metadata == nil {
		return revision, fmt.Errorf("%w: multipart guard at %q has no chart origin", ErrReleaseUndecodable, obj.Key)
	}

	origin, err := decodeMultipartOrigin(diagnostic.Chart.Metadata.Annotations)
	if err != nil {
		return revision, err
	}

	if origin.Name == revision.Name && origin.Namespace == revision.Namespace && origin.Revision == revision.Version {
		return revision, fmt.Errorf("%w: multipart release %q revision %d has unavailable state; retry reading and check storage objects", ErrReleaseUndecodable, revision.Name, revision.Version)
	}

	log.Default.Warn(ctx, "Release %q revision %d is a copied Helm multipart stub without its own payload", revision.Name, revision.Version)

	revision.PayloadAbsent = true

	return revision, nil
}

func revisionDataRelease(data *RevisionData) (*helmrelease.Release, error) {
	if !data.Published || !data.Loaded.Resources || !data.Loaded.Config || !data.Loaded.Defaults || !data.Loaded.Archive {
		return nil, errors.New("a full published revision is required")
	}

	info := releaseFromRevisionState(data.State)

	info.Annotations, info.Notes, info.Resources = maps.Clone(data.Revision.Annotations), data.Resources.Notes, data.ArchiveResources
	if data.Archive != nil {
		data.Archive.Values = data.Defaults
	}

	return &helmrelease.Release{
		Name:             data.Revision.Name,
		Namespace:        data.Revision.Namespace,
		Version:          data.Revision.Version,
		Info:             info,
		Labels:           maps.Clone(data.Labels),
		Manifest:         data.Resources.Manifest,
		Hooks:            data.Resources.Hooks,
		UnstoredManifest: data.Resources.UnstoredManifest,
		ApplyMethod:      data.Resources.ApplyMethod,
		Config:           data.Config,
		Chart:            data.Archive,
	}, nil
}

func revisionFromRelease(rls *helmrelease.Release) Revision {
	return Revision{
		Name:        rls.Name,
		Namespace:   rls.Namespace,
		Version:     rls.Version,
		Status:      rls.Info.Status.String(),
		Annotations: maps.Clone(rls.Info.Annotations),
	}
}
