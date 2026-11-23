package release

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"reflect"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/log"
)

var errMultipartStateAbsent = errors.New("multipart state is absent")

func (s *releaseStorage) LoadRevisionData(ctx context.Context, revision Revision, opts LoadRevisionDataOptions) (*RevisionData, error) {
	if revision.Name == "" || revision.Namespace == "" || revision.Version <= 0 {
		return nil, errors.New("release name, namespace and a positive revision are required")
	}

	if backend, ok := s.backend.(*kubeStorageBackend); ok {
		data, err := backend.loadMultipartData(ctx, revision, opts)
		if !errors.Is(err, errMultipartStateAbsent) {
			return data, err
		}
	}

	obj, err := s.backend.get(ctx, revision.Namespace, storageKey(revision.Name, revision.Version))
	if err != nil {
		return nil, fmt.Errorf("load release revision: %w", err)
	}

	rls, err := decodeStoredObject(obj)
	if err != nil {
		return nil, err
	}

	origin, err := multipartStubOrigin(rls)
	if err != nil {
		return nil, err
	}

	if origin.Name != "" || rls.Manifest == multipartManifest {
		if backend, ok := s.backend.(*kubeStorageBackend); ok {
			data, stateErr := backend.loadMultipartData(ctx, revision, opts)
			if !errors.Is(stateErr, errMultipartStateAbsent) {
				return data, stateErr
			}
		}

		if origin.Reservation {
			return nil, fmt.Errorf("%w: release %q revision %d has an unfinalized Helm head reservation without its own payload", ErrRevisionUnpublished, revision.Name, revision.Version)
		}

		if origin.Name != "" && (origin.Name != revision.Name || origin.Namespace != revision.Namespace || origin.Revision != revision.Version) {
			return nil, fmt.Errorf("%w: revision %d of release %q is a copied Helm multipart stub without its own payload", ErrRevisionUnpublished, revision.Version, revision.Name)
		}

		return nil, fmt.Errorf("%w: revision %d of release %q has a multipart stub but no authoritative state", ErrReleaseUndecodable, revision.Version, revision.Name)
	}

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
		data.Archive, data.ArchiveResources = rls.Chart, rls.Info.Resources
	}

	return data, nil
}

func (b *kubeStorageBackend) classifyMultipartHeadSummary(ctx context.Context, obj *storedObject, revision Revision) (RevisionSummary, error) {
	var diagnostic struct {
		Name      string `json:"name"`
		Namespace string `json:"namespace"`
		Version   int    `json:"version"`
		Manifest  string `json:"manifest"`
		Chart     *struct {
			Metadata *struct {
				Annotations map[string]string `json:"annotations"`
			} `json:"metadata"`
		} `json:"chart"`
	}
	if err := decodeReleaseBody(obj.Body, &diagnostic); err != nil {
		return RevisionSummary{}, fmt.Errorf("%w: inspect release head %q: %w", ErrReleaseUndecodable, obj.Key, err)
	}

	if diagnostic.Manifest != multipartManifest {
		return RevisionSummary{}, nil
	}

	if diagnostic.Name != revision.Name || diagnostic.Namespace != revision.Namespace || diagnostic.Version != revision.Version {
		return RevisionSummary{}, fmt.Errorf("%w: multipart head %q has inconsistent release identity", ErrReleaseUndecodable, obj.Key)
	}

	if diagnostic.Chart == nil || diagnostic.Chart.Metadata == nil {
		return RevisionSummary{}, fmt.Errorf("%w: multipart guard at %q has no chart origin", ErrReleaseUndecodable, obj.Key)
	}

	origin, err := decodeMultipartOrigin(diagnostic.Chart.Metadata.Annotations)
	if err != nil {
		return RevisionSummary{}, err
	}

	stateObj, state, err := b.readMultipartState(ctx, revision)
	if err == nil {
		if state.Phase != multipartPhasePublished {
			return RevisionSummary{}, fmt.Errorf("%w: multipart guard at %q has no published state", ErrRevisionUnpublished, obj.Key)
		}

		return RevisionSummary{
			Revision: Revision{
				Name:         state.Name,
				Namespace:    state.Namespace,
				Version:      state.Revision,
				Status:       state.Info.Status.String(),
				Annotations:  maps.Clone(stateObj.Annotations),
				Multipart:    true,
				StoragePhase: state.Phase,
			},
			Summary: &ReleaseSummary{
				Annotations: maps.Clone(stateObj.Annotations),
				Chart:       state.ChartSummary,
				DeployedAt:  state.Info.LastDeployed,
			},
		}, nil
	}

	if !errors.Is(err, ErrReleaseNotFound) {
		return RevisionSummary{}, err
	}

	if !origin.Reservation && origin.Name == revision.Name && origin.Namespace == revision.Namespace && origin.Revision == revision.Version {
		return RevisionSummary{}, fmt.Errorf("%w: multipart release %q revision %d lost its authoritative state", ErrReleaseUndecodable, revision.Name, revision.Version)
	}

	if origin.Reservation {
		revision.StoragePhase = "head-reservation"
		log.Default.Warn(ctx, "Release %q revision %d has an unfinalized Helm head reservation without confirmed payload", revision.Name, revision.Version)
	} else {
		log.Default.Warn(ctx, "Release %q revision %d is a copied Helm multipart stub without its own payload", revision.Name, revision.Version)
	}

	revision.PayloadAbsent = true
	summary, err := decodeStoredSummary(obj)

	return RevisionSummary{Revision: revision, Summary: summary, DecodeErr: err}, nil
}

func (s *releaseStorage) loadFullRevision(ctx context.Context, revision Revision) (helmrel.Accessor, error) {
	data, err := s.LoadRevisionData(ctx, revision, LoadRevisionDataOptions{
		Resources: true,
		Config:    true,
		Defaults:  true,
		Archive:   true,
	})
	if err != nil {
		return nil, err
	}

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

func (b *kubeStorageBackend) loadMultipartData(ctx context.Context, revision Revision, opts LoadRevisionDataOptions) (*RevisionData, error) {
	for attempt := 0; attempt < multipartAttempts; attempt++ {
		obj, state, err := b.readMultipartState(ctx, revision)
		if errors.Is(err, ErrReleaseNotFound) {
			return nil, errMultipartStateAbsent
		}

		if err != nil {
			return nil, err
		}

		if state.Deleting {
			return nil, fmt.Errorf("%w: release %q revision %d", ErrRevisionDeleting, state.Name, state.Revision)
		}

		if state.Phase != multipartPhasePublished && state.Predecessor == nil {
			head, headErr := b.get(ctx, revision.Namespace, storageKey(revision.Name, revision.Version))
			if headErr != nil && !errors.Is(headErr, ErrReleaseNotFound) {
				return nil, headErr
			}

			if headErr == nil {
				observed, decodeErr := decodeStoredObject(head)
				if decodeErr == nil && observed.Manifest == multipartManifest {
					freshObj, fresh, recheckErr := b.readMultipartState(ctx, revision)
					if recheckErr != nil {
						return nil, fmt.Errorf("recheck state after observing multipart head: %w", recheckErr)
					}

					if fresh.Phase == multipartPhasePublished || freshObj.UID != obj.UID {
						continue
					}

					obj, state = freshObj, fresh
				}
			}
		}

		if state.Phase != multipartPhasePublished {
			if state.Predecessor != nil {
				return nil, errMultipartStateAbsent
			}

			if opts.Resources || opts.Config || opts.Defaults || opts.Archive {
				return nil, fmt.Errorf("%w: release %q revision %d (%s)", ErrRevisionUnpublished, state.Name, state.Revision, state.Phase)
			}
		}

		data := &RevisionData{
			Revision: Revision{
				Name:        state.Name,
				Namespace:   state.Namespace,
				Version:     state.Revision,
				Status:      state.Info.Status.String(),
				Annotations: maps.Clone(obj.Annotations),
			},
			State:     state.Info,
			Chart:     state.ChartSummary,
			Labels:    multipartUserLabels(obj.Labels),
			Loaded:    opts,
			Multipart: true,
			Published: state.Phase == multipartPhasePublished,
		}

		var groupErr error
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

			body, err := b.readMultipartGroup(ctx, obj.Namespace, state, name)
			if err != nil {
				groupErr = err
				break
			}

			descriptor := state.Groups[name]
			switch name {
			case "resources":
				data.Resources = &RevisionResources{}
				err = decodeMultipartGroup(body, descriptor, data.Resources)
			case "config":
				err = decodeMultipartGroup(body, descriptor, &data.Config)
			case "defaults":
				err = decodeMultipartGroup(body, descriptor, &data.Defaults)
			case "archive":
				var archive multipartArchive
				if err = decodeMultipartGroup(body, descriptor, &archive); err == nil {
					data.Archive = archive.Chart
					if archive.Resources != nil {
						data.ArchiveResources = make(map[string][]runtime.Object, len(archive.Resources))
						for kind, objects := range archive.Resources {
							if objects == nil {
								data.ArchiveResources[kind] = nil
								continue
							}

							data.ArchiveResources[kind] = []runtime.Object{}
							for _, object := range objects {
								if bytes.Equal(object, []byte("null")) {
									data.ArchiveResources[kind] = append(data.ArchiveResources[kind], nil)
									continue
								}

								var value unstructured.Unstructured
								if err = value.UnmarshalJSON(object); err != nil {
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
				groupErr = fmt.Errorf("decode group %q: %w", name, err)
				break
			}
		}

		if groupErr == nil {
			b.warnMultipartHead(ctx, state, obj)

			return data, nil
		}

		_, current, err := b.readMultipartState(ctx, revision)
		if err != nil {
			return nil, fmt.Errorf("recheck multipart state after group read: %w", err)
		}

		if current.Deleting {
			return nil, fmt.Errorf("%w: release %q revision %d", ErrRevisionDeleting, state.Name, state.Revision)
		}

		if !reflect.DeepEqual(state.Groups, current.Groups) {
			continue
		}

		return nil, fmt.Errorf("%w: release %q revision %d: %w", ErrReleaseUndecodable, state.Name, state.Revision, groupErr)
	}

	return nil, fmt.Errorf("release %q revision %d changed repeatedly during data loading", revision.Name, revision.Version)
}

func (s *releaseStorage) loadOrdinaryRevision(ctx context.Context, revision Revision) (helmrel.Accessor, error) {
	obj, err := s.backend.get(ctx, revision.Namespace, storageKey(revision.Name, revision.Version))
	if err != nil {
		return nil, err
	}

	rls, err := decodeStoredObject(obj)
	if err != nil {
		return nil, err
	}

	if rls.Manifest == multipartManifest {
		return s.loadFullRevision(ctx, revision)
	}

	acc, err := helmrel.NewAccessor(rls)
	if err != nil {
		return nil, fmt.Errorf("wrap release: %w", err)
	}

	return acc, nil
}

func (b *kubeStorageBackend) readMultipartGroup(ctx context.Context, namespace string, state *multipartState, name string) ([]byte, error) {
	descriptor := state.Groups[name]

	var body bytes.Buffer
	for index := 0; index < descriptor.PartCount; index++ {
		key := multipartPartName(state, name, descriptor.Generation, index)

		part, err := b.get(ctx, namespace, key)
		if err != nil {
			return nil, fmt.Errorf("read part %q: %w", key, err)
		}

		if part.Namespace != namespace || part.Key != key || part.DataKey != multipartChunkKey || part.Labels[storageLabelOwner] != multipartOwner || part.Labels[storageLabelName] != state.Name || part.Labels[storageLabelVersion] != fmt.Sprint(state.Revision) || part.Labels[multipartRoleLabel] != "part" || part.Labels[multipartGroupLabel] != name || part.Labels[multipartGenerationLabel] != descriptor.Generation {
			return nil, fmt.Errorf("part %q has invalid ownership or identity", key)
		}

		chunk := part.Body
		if b.multipartBase64 {
			chunk, err = base64.StdEncoding.DecodeString(string(chunk))
			if err != nil {
				return nil, fmt.Errorf("decode part %q: %w", key, err)
			}
		}

		if len(chunk) == 0 || body.Len()+len(chunk) > descriptor.CompressedSize {
			return nil, fmt.Errorf("part %q exceeds declared group size or is empty", key)
		}

		body.Write(chunk)
	}

	return body.Bytes(), nil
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
