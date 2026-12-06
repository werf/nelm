package release

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/log"
)

type helmHeadDiagnostic struct {
	Name              string                  `json:"name"`
	Namespace         string                  `json:"namespace"`
	Version           int                     `json:"version"`
	MultipartManifest multipartManifestMarker `json:"manifest"`
	Info              *struct {
		Status           string            `json:"status"`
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

type multipartManifestMarker bool

func (m *multipartManifestMarker) UnmarshalJSON(data []byte) error {
	// Each ASCII character of the marker can occupy up to six bytes as a JSON Unicode escape.
	if len(data) > 2+6*len(multipartManifest) && data[0] == '"' {
		*m = false

		return nil
	}

	if bytes.Equal(data, []byte("null")) {
		return nil
	}

	var manifest string
	if err := json.Unmarshal(data, &manifest); err != nil {
		return fmt.Errorf("decode release manifest: %w", err)
	}

	*m = multipartManifestMarker(manifest == multipartManifest)

	return nil
}

func (s *ReleaseStorage) LoadRevision(ctx context.Context, revision Revision, opts LoadRevisionOptions) (*RevisionData, error) {
	return s.loadRevision(ctx, revision, nil, opts)
}

// loadRevision reads through the history snapshot of the release when one is given.
func (s *ReleaseStorage) loadRevision(ctx context.Context, revision Revision, snapshot *historyMetadata, opts LoadRevisionOptions) (*RevisionData, error) {
	if revision.Version != 0 || revision.Name == "" || revision.Namespace == "" {
		return s.readRevision(ctx, revision, snapshot, opts)
	}

	// A concurrent install may prune the latest revision before it is read.
retry:
	for attempt := 0; ; attempt++ {
		revisions, err := s.readableRevisions(ctx, revision.Namespace, revision.Name)
		if err != nil {
			return nil, fmt.Errorf("select readable revisions of release %q: %w", revision.Name, err)
		}

		for _, candidate := range slices.Backward(revisions) {
			data, err := s.readRevision(ctx, candidate, snapshot, opts)
			if errors.Is(err, ErrRevisionUnpublished) {
				continue
			}

			if attempt == 0 && errors.Is(err, ErrReleaseNotFound) {
				continue retry
			}

			if err != nil {
				return data, fmt.Errorf("read candidate revision %d: %w", candidate.Version, err)
			}

			return data, nil
		}

		return nil, ErrReleaseNotFound
	}
}

func (s *ReleaseStorage) readRevision(ctx context.Context, revision Revision, snapshot *historyMetadata, opts LoadRevisionOptions) (*RevisionData, error) {
	if revision.Deleting {
		return nil, deletingRevisionError(revision)
	}

	if revision.Name == "" || revision.Namespace == "" || revision.Version <= 0 {
		return nil, errors.New("release name, namespace and a positive revision are required")
	}

	backend, kubernetes := s.backend.(*kubeStorageBackend)

	if snapshot != nil && (snapshot.name != revision.Name || s.namespace != revision.Namespace) {
		snapshot = nil
	}

	key := storageKey(revision.Name, revision.Version)

	var (
		head *storedObject
		err  error
	)
	if kubernetes && revision.Multipart {
		if snapshot != nil && snapshot.mutationChecked {
			entry := snapshot.entry(revision.Version)
			if entry != nil && entry.visible && !entry.ignored &&
				entry.head != nil && entry.state != nil && entry.state.object.head == entry.head {
				head = entry.head
			}
		}

		if head == nil {
			head, err = backend.getObjectMetadata(ctx, revision.Namespace, key)
		}
	} else {
		head, err = s.backend.get(ctx, revision.Namespace, key)
	}

	if err != nil {
		return nil, fmt.Errorf("get release object %q (namespace: %q): %w", key, revision.Namespace, err)
	}

	if multipartPlaceholderAttempt(head) != "" {
		return nil, ErrReleaseNotFound
	}

	if head.deleting {
		revision.deletingObject = head.Key

		return nil, deletingRevisionError(revision)
	}

	if kubernetes {
		obj, state, err := backend.loadHistoryState(ctx, head, revision, snapshot)
		if err != nil {
			return nil, fmt.Errorf("read stored state for revision %d: %w", revision.Version, err)
		}

		if state != nil {
			return backend.loadMultipartData(ctx, obj, state, opts.selected(revision.Version, state.Info.Status.String()))
		}
	}

	if head.Body == nil {
		expected := head

		head, err = s.backend.get(ctx, revision.Namespace, key)
		if err != nil {
			return nil, fmt.Errorf("get body of release object %q (namespace: %q): %w", key, revision.Namespace, err)
		}

		if head.deleting || !cachedObjectMatches(head, expected) {
			return nil, fmt.Errorf("release head %q changed while reading its body; retry the command", key)
		}
	}

	rls, err := decodeStoredObject(head)
	if err != nil {
		return nil, fmt.Errorf("decode ordinary release object %q: %w", head.Key, err)
	}

	origin, err := multipartStubOrigin(rls)
	if err != nil {
		return nil, fmt.Errorf("inspect multipart origin of release %q: %w", rls.Name, err)
	}

	if rls.Manifest == multipartManifest {
		if origin.Name != revision.Name || origin.Namespace != revision.Namespace || origin.Revision != revision.Version {
			return nil, fmt.Errorf("%w: revision %d of release %q is a copied Helm multipart stub without its own payload", ErrRevisionUnpublished, revision.Version, revision.Name)
		}

		if origin.Attempt != "" {
			return nil, ErrReleaseNotFound
		}

		if kubernetes {
			current, err := backend.getObjectMetadata(ctx, head.Namespace, head.Key)
			if err != nil {
				return nil, fmt.Errorf("recheck head for missing multipart state: %w", err)
			}

			if current.UID != head.UID {
				return nil, fmt.Errorf("%w: release head %q was replaced while reading its state", ErrReleaseNotFound, head.Key)
			}
		}

		return nil, fmt.Errorf("%w: revision %d of release %q has a multipart stub but its state is unavailable; retry reading and check the storage objects", ErrReleaseUndecodable, revision.Version, revision.Name)
	}

	data := &RevisionData{
		Revision:         revisionFromRelease(rls),
		State:            revisionStateFromInfo(rls.Info),
		Labels:           maps.Clone(rls.Labels),
		Loaded:           LoadRevisionOptions{Archive: true, Config: true, Defaults: true, Resources: true},
		Published:        true,
		Resources:        revisionResourcesFromRelease(rls),
		Config:           rls.Config,
		ArchiveResources: rls.Info.Resources,
		ordinary:         rls,
	}
	if rls.Chart != nil {
		chart := *rls.Chart
		chart.Values = nil
		data.Archive, data.Defaults = &chart, rls.Chart.Values

		if rls.Chart.Metadata != nil {
			data.Chart = &ReleaseSummaryChart{
				Name:       rls.Chart.Metadata.Name,
				Version:    rls.Chart.Metadata.Version,
				AppVersion: rls.Chart.Metadata.AppVersion,
			}
		}
	}

	if entry := snapshot.entry(revision.Version); entry != nil {
		if err := snapshot.recordRevision(head, nil, nil); err != nil {
			snapshot.stale = true

			return nil, fmt.Errorf("record ordinary revision: %w", err)
		}

		entry.ordinaryObserved = true
	}

	return data, nil
}

func (b *kubeStorageBackend) loadMultipartData(ctx context.Context, obj *storedObject, state *multipartState, opts LoadRevisionOptions) (*RevisionData, error) {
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
		Published: true,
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

		if err := b.loadMultipartGroup(ctx, obj, state, name, data); err != nil {
			return nil, fmt.Errorf("release %q revision %d group %q: %w", state.Name, state.Revision, name, err)
		}
	}

	return data, nil
}

func (b *kubeStorageBackend) loadMultipartGroup(ctx context.Context, obj *storedObject, state *multipartState, name string, data *RevisionData) error {
	body, err := b.readMultipartGroup(ctx, obj, state, name)
	if err != nil {
		return fmt.Errorf("read multipart group data: %w", err)
	}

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
				data.ArchiveResources, err = decodeArchivedResources(archive.Resources)
			}
		}
	}

	if err != nil {
		return fmt.Errorf("%w: decode group: %w", ErrReleaseUndecodable, err)
	}

	return nil
}

func decodeArchivedResources(archived map[string][]json.RawMessage) (map[string][]runtime.Object, error) {
	resources := make(map[string][]runtime.Object, len(archived))
	for kind, objects := range archived {
		if objects == nil {
			resources[kind] = nil
			continue
		}

		decoded := make([]runtime.Object, len(objects))
		for index, object := range objects {
			if bytes.Equal(object, []byte("null")) {
				continue
			}

			var value unstructured.Unstructured
			if err := value.UnmarshalJSON(object); err != nil {
				resources[kind] = decoded[:index]

				return resources, fmt.Errorf("invalid archived resource at index %d", index)
			}

			decoded[index] = &value
		}

		resources[kind] = decoded
	}

	return resources, nil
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
			if errors.Is(checkErr, ErrReleaseNotFound) || checkErr == nil && current.UID != obj.UID {
				return nil, fmt.Errorf("%w: multipart state %q changed while reading part %q", ErrReleaseNotFound, obj.Key, key)
			}

			if checkErr != nil {
				return nil, fmt.Errorf("check state for missing part %q: %w", key, checkErr)
			}

			_, linked, err := b.linkedMultipartHeadMetadata(ctx, obj)
			if err != nil {
				return nil, fmt.Errorf("check head for missing part %q: %w", key, err)
			}

			if !linked {
				return nil, fmt.Errorf("%w: multipart state %q lost its head while reading part %q", ErrReleaseNotFound, obj.Key, key)
			}

			return nil, fmt.Errorf("%w: part %q is missing", ErrReleaseUndecodable, key)
		}

		if err != nil {
			return nil, fmt.Errorf("read part %q: %w", key, err)
		}

		labels := part.Labels
		if part.Namespace != namespace ||
			part.Key != key ||
			part.DataKey != multipartChunkKey ||
			labels[storageLabelOwner] != multipartOwner ||
			labels[storageLabelName] != state.Name ||
			labels[storageLabelVersion] != fmt.Sprint(state.Revision) ||
			labels[multipartRoleLabel] != "part" ||
			labels[multipartGroupLabel] != name ||
			labels[multipartGenerationLabel] != descriptor.Generation {
			return nil, fmt.Errorf("%w: part %q has invalid ownership or identity", ErrReleaseUndecodable, key)
		}

		chunk := part.Body
		if len(chunk) == 0 || body.Len()+len(chunk) > descriptor.CompressedSize {
			return nil, fmt.Errorf("%w: part %q exceeds declared group size or is empty", ErrReleaseUndecodable, key)
		}

		body.Write(chunk)
	}

	return body.Bytes(), nil
}

func (o LoadRevisionOptions) selected(version int, status string) LoadRevisionOptions {
	if slices.Contains(o.FullForVersions, version) {
		return LoadRevisionOptions{Archive: true, Config: true, Defaults: true, Resources: true}
	}

	compare := o.CompareDeployed && status == "deployed"

	return LoadRevisionOptions{Archive: o.Archive, Config: o.Config || compare, Defaults: o.Defaults, Resources: o.Resources || compare}
}

// RevisionAccessor assembles a Helm release from the loaded groups of a revision. Groups that
// were not loaded stay empty.
func RevisionAccessor(ctx context.Context, data *RevisionData) (helmrel.Accessor, error) {
	acc, err := helmrel.NewAccessor(revisionDataRelease(data))
	if err != nil {
		return nil, fmt.Errorf("wrap release: %w", err)
	}

	return acc, nil
}

func FullRevisionAccessor(ctx context.Context, data *RevisionData) (helmrel.Accessor, error) {
	if !data.Published || !data.Loaded.Resources || !data.Loaded.Config || !data.Loaded.Defaults || !data.Loaded.Archive {
		return nil, errors.New("a full published revision is required")
	}

	return RevisionAccessor(ctx, data)
}

func classifyMultipartHead(diagnostic *helmHeadDiagnostic, obj *storedObject, revision Revision) (Revision, error) {
	if !diagnostic.MultipartManifest {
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
		return revision, fmt.Errorf("read origin of Helm head %q: %w", obj.Key, err)
	}

	if origin.Name == revision.Name && origin.Namespace == revision.Namespace && origin.Revision == revision.Version {
		if origin.Attempt != "" {
			return revision, ErrReleaseNotFound
		}

		return revision, fmt.Errorf("%w: multipart release %q revision %d has unavailable state; retry reading and check storage objects", ErrReleaseUndecodable, revision.Name, revision.Version)
	}

	revision.PayloadAbsent = true

	return revision, nil
}

func revisionDataRelease(data *RevisionData) *helmrelease.Release {
	if data.ordinary != nil {
		return data.ordinary
	}

	info := releaseFromRevisionState(data.State)
	info.Annotations, info.Resources = maps.Clone(data.Revision.Annotations), data.ArchiveResources

	rls := &helmrelease.Release{
		Name:      data.Revision.Name,
		Namespace: data.Revision.Namespace,
		Version:   data.Revision.Version,
		Info:      info,
		Labels:    maps.Clone(data.Labels),
		Config:    data.Config,
	}
	if data.Resources != nil {
		rls.Manifest, rls.Hooks, rls.UnstoredManifest, rls.ApplyMethod, info.Notes = data.Resources.Manifest, data.Resources.Hooks, data.Resources.UnstoredManifest, data.Resources.ApplyMethod, data.Resources.Notes
	}

	if data.Archive != nil {
		chart := *data.Archive
		chart.Values = data.Defaults
		rls.Chart = &chart
	}

	return rls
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

func warnCopiedMultipartStub(ctx context.Context, revision Revision) {
	if !revision.Multipart && revision.PayloadAbsent {
		log.Default.Warn(ctx, "Release %q revision %d is a copied Helm multipart stub without its own payload", revision.Name, revision.Version)
	}
}
