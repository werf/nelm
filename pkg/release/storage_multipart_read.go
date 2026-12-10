package release

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"

	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
)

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

type helmHeadDiagnostic struct {
	Name              string                  `json:"name"`
	Namespace         string                  `json:"namespace"`
	Version           int                     `json:"version"`
	MultipartManifest multipartManifestMarker `json:"manifest"`
	Info              *struct {
		Status           string            `json:"status"`
		Annotations      map[string]string `json:"annotations"`
		FirstDeployed    json.RawMessage   `json:"first_deployed"`
		Deleted          json.RawMessage   `json:"deleted"`
		LastDeployed     json.RawMessage   `json:"last_deployed"`
		Description      string            `json:"description"`
		RollbackRevision *int              `json:"rollback_revision"`
	} `json:"info"`
	Chart *headChartSummary `json:"chart"`
}

type headChartSummary struct {
	Metadata *ReleaseSummaryChart `json:"metadata"`
}

func (s *ReleaseStorage) LoadRevision(ctx context.Context, revision Revision, opts LoadRevisionOptions) (*RevisionData, error) {
	return s.loadRevision(ctx, revision, nil, opts)
}

func (b *kubeStorageBackend) checkOrdinaryHead(ctx context.Context, head *storedObject, revision Revision) error {
	switch role := head.Labels[multipartRoleLabel]; role {
	case "":
		return nil
	case multipartHeadRole:
	default:
		return fmt.Errorf("%w: release head %q has unexpected storage role %q", ErrReleaseUndecodable, head.Key, role)
	}

	// Helm upgrades and rollbacks copy user-visible labels, so an ordinary revision may inherit the
	// multipart role. It is ordinary only when the revision has no multipart objects of its own.
	objects, err := b.multipartMetadata(ctx, head.Namespace, revision.Name, revision.Version)
	if err != nil {
		return fmt.Errorf("check multipart objects of revision %d: %w", revision.Version, err)
	}

	if len(objects) != 0 {
		return fmt.Errorf("%w: release head %q is marked as multipart and revision %d has multipart object %q, but the head is not a multipart guard", ErrReleaseUndecodable, head.Key, revision.Version, objects[0].Key)
	}

	return nil
}

func (b *kubeStorageBackend) headPayload(ctx context.Context, head *storedObject, revision Revision, rls *helmrelease.Release) (*multipartState, error) {
	if rls.Manifest == multipartManifest {
		return multipartStateFromRelease(head, rls)
	}

	return nil, b.checkOrdinaryHead(ctx, head, revision)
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
		FirstDeployed: state.Info.FirstDeployed,
		LastDeployed:  state.Info.LastDeployed,
		Deleted:       state.Info.Deleted,
		Description:   state.Info.Description,
		Chart:         copyMultipartChartSummary(state.ChartSummary),
		Labels:        multipartUserLabels(obj.Labels),
		Loaded:        opts,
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

// loadRevision reads through the history snapshot of the release when one is given.
func (s *ReleaseStorage) loadRevision(ctx context.Context, revision Revision, snapshot *historyMetadata, opts LoadRevisionOptions) (*RevisionData, error) {
	if revision.Version != 0 || revision.Name == "" || revision.Namespace == "" {
		return s.readRevision(ctx, revision, snapshot, opts)
	}

	// A concurrent install may prune the latest revision before it is read.
	for attempt := 0; ; attempt++ {
		revisions, err := s.readableRevisions(ctx, revision.Namespace, revision.Name)
		if err != nil {
			return nil, fmt.Errorf("select readable revisions of release %q: %w", revision.Name, err)
		}

		latest, found := lo.Last(revisions)
		if !found {
			return nil, ErrReleaseNotFound
		}

		data, err := s.readRevision(ctx, latest.revision, snapshot, opts)
		if attempt == 0 && errors.Is(err, ErrReleaseNotFound) {
			continue
		}

		if err != nil {
			return data, fmt.Errorf("read latest revision %d: %w", latest.revision.Version, err)
		}

		return data, nil
	}
}

func (b *kubeStorageBackend) readMultipartGroup(ctx context.Context, obj *storedObject, state *multipartState, name string) ([]byte, error) {
	namespace := obj.Namespace
	descriptor := state.Groups[name]

	var body bytes.Buffer
	for index := 0; index < descriptor.PartCount; index++ {
		key := multipartPartName(state, name, index)

		part, err := b.get(ctx, namespace, key)
		if errors.Is(err, ErrReleaseNotFound) {
			current, checkErr := b.get(ctx, namespace, obj.Key)
			if errors.Is(checkErr, ErrReleaseNotFound) || checkErr == nil && current.UID != obj.UID {
				return nil, fmt.Errorf("%w: release head %q changed while reading part %q", ErrReleaseNotFound, obj.Key, key)
			}

			if checkErr != nil {
				return nil, fmt.Errorf("check head for missing part %q: %w", key, checkErr)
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
			labels[multipartGroupLabel] != name {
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

	if entry := snapshot.entry(revision.Version); kubernetes && entry != nil && entry.visible && entry.multipartState != nil {
		return backend.loadMultipartData(ctx, entry.helmHead, entry.multipartState, opts.selected(revision.Version, entry.multipartState.Info.Status.String()))
	}

	key := storageKey(revision.Name, revision.Version)

	head, err := s.backend.get(ctx, revision.Namespace, key)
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

	rls, err := decodeStoredObject(head)
	if err != nil {
		return nil, fmt.Errorf("decode release object %q: %w", head.Key, err)
	}

	var state *multipartState
	if kubernetes {
		state, err = backend.headPayload(ctx, head, revision, rls)
		if err != nil {
			return nil, fmt.Errorf("identify payload of revision %d: %w", revision.Version, err)
		}
	} else if rls.Manifest == multipartManifest {
		return nil, fmt.Errorf("%w: multipart head %q requires Kubernetes storage", ErrReleaseUndecodable, head.Key)
	}

	if err := snapshot.observeHead(revision.Version, head, state); err != nil {
		return nil, err
	}

	if state != nil {
		return backend.loadMultipartData(ctx, head, state, opts.selected(revision.Version, state.Info.Status.String()))
	}

	if kubernetes && rls.Labels[multipartRoleLabel] == multipartHeadRole {
		delete(rls.Labels, multipartRoleLabel)
	}

	data := &RevisionData{
		Revision:         revisionFromRelease(rls),
		FirstDeployed:    rls.Info.FirstDeployed,
		LastDeployed:     rls.Info.LastDeployed,
		Deleted:          rls.Info.Deleted,
		Description:      rls.Info.Description,
		Labels:           maps.Clone(rls.Labels),
		Loaded:           LoadRevisionOptions{Archive: true, Config: true, Defaults: true, Resources: true},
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

	return data, nil
}

func (o LoadRevisionOptions) selected(version int, status string) LoadRevisionOptions {
	if slices.Contains(o.FullForVersions, version) {
		return LoadRevisionOptions{Archive: true, Config: true, Defaults: true, Resources: true}
	}

	compare := o.CompareDeployed && status == "deployed"

	return LoadRevisionOptions{Archive: o.Archive, Config: o.Config || compare, Defaults: o.Defaults, Resources: o.Resources || compare}
}

func FullRevisionAccessor(ctx context.Context, data *RevisionData) (helmrel.Accessor, error) {
	if data.Revision.Name == "" || data.Revision.Namespace == "" || data.Revision.Version <= 0 {
		return nil, errors.New("release name, namespace and a positive revision are required")
	}

	if !data.Loaded.Resources || !data.Loaded.Config || !data.Loaded.Defaults || !data.Loaded.Archive {
		return nil, errors.New("all revision groups must be loaded")
	}

	return RevisionAccessor(ctx, data)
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

// Helm can copy a guard without preserving its outer markers. Only in that case
// do we need a second projection to read the guard's file from the same head.
func inspectReleaseHead(obj *storedObject, kubernetes bool) (helmHeadDiagnostic, []*chartcommon.File, error) {
	var head helmHeadDiagnostic
	if !kubernetes || obj.Labels[multipartRoleLabel] != multipartHeadRole || obj.Annotations[storageAnnotationReleaseVersion] != storageAnnotationReleaseVersionV1 {
		if err := decodeReleaseBody(obj.Body, &head); err != nil {
			return head, nil, fmt.Errorf("decode release head: %w", err)
		}

		if !kubernetes || !bool(head.MultipartManifest) {
			return head, nil, nil
		}
	}

	guard := struct {
		*helmHeadDiagnostic

		Chart *struct {
			headChartSummary

			Files json.RawMessage `json:"files"`
		} `json:"chart"`
	}{helmHeadDiagnostic: &head}
	if err := decodeReleaseBody(obj.Body, &guard); err != nil {
		return head, nil, fmt.Errorf("decode multipart head: %w", err)
	}

	if guard.Chart == nil {
		return head, nil, nil
	}

	head.Chart = &guard.Chart.headChartSummary

	if !head.MultipartManifest || len(guard.Chart.Files) == 0 {
		return head, nil, nil
	}

	var files []*chartcommon.File
	if err := json.Unmarshal(guard.Chart.Files, &files); err != nil {
		return head, nil, fmt.Errorf("decode multipart chart files: %w", err)
	}

	return head, files, nil
}

func revisionDataRelease(data *RevisionData) *helmrelease.Release {
	if data.ordinary != nil {
		return data.ordinary
	}

	info := &helmrelease.Info{
		Status:        helmreleasecommon.Status(data.Revision.Status),
		FirstDeployed: data.FirstDeployed,
		LastDeployed:  data.LastDeployed,
		Deleted:       data.Deleted,
		Description:   data.Description,
		Annotations:   maps.Clone(data.Revision.Annotations),
		Resources:     data.ArchiveResources,
	}

	rls := &helmrelease.Release{
		Name:      data.Revision.Name,
		Namespace: data.Revision.Namespace,
		Version:   data.Revision.Version,
		Info:      info,
		Labels:    maps.Clone(data.Labels),
		Config:    data.Config,
	}
	if data.Resources != nil {
		rls.Manifest = data.Resources.Manifest
		rls.Hooks = data.Resources.Hooks
		rls.UnstoredManifest = data.Resources.UnstoredManifest
		rls.ApplyMethod = data.Resources.ApplyMethod
		info.Notes = data.Resources.Notes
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
