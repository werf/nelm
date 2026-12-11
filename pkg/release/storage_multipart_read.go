package release

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"

	"github.com/dustin/go-humanize"
	"github.com/samber/lo"

	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/log"
	"github.com/werf/nelm/v2/pkg/resource/spec"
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
		Status        string            `json:"status"`
		Annotations   map[string]string `json:"annotations"`
		FirstDeployed json.RawMessage   `json:"first_deployed"`
		Deleted       json.RawMessage   `json:"deleted"`
		LastDeployed  json.RawMessage   `json:"last_deployed"`
		Description   string            `json:"description"`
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
			Name:        state.Name,
			Namespace:   state.Namespace,
			Version:     state.Revision,
			Status:      state.Info.Status.String(),
			Annotations: maps.Clone(obj.Annotations),
		},
		ApplyMethod:   state.ApplyMethod,
		FirstDeployed: state.Info.FirstDeployed,
		LastDeployed:  state.Info.LastDeployed,
		Deleted:       state.Info.Deleted,
		Description:   state.Info.Description,
		Chart:         copyMultipartChartSummary(state.ChartSummary),
		Labels:        maps.Clone(obj.Labels),
		Loaded:        opts,
	}
	for _, key := range []string{multipartRoleLabel, multipartGroupLabel, multipartPlaceholderLabel} {
		delete(data.Labels, key)
	}

	if opts.Resources {
		var resources multipartResources
		if err := b.loadMultipartGroup(ctx, obj, state, "resources", &resources); err != nil {
			return nil, fmt.Errorf("release %q revision %d group \"resources\": %w", state.Name, state.Revision, err)
		}

		if len(resources.Hooks) == 0 {
			resources.Hooks = nil
		}

		if len(resources.Config) != 0 {
			data.Config = resources.Config
		}

		data.Resources = &resources.RevisionResources
	}

	if opts.Archive {
		if err := b.loadMultipartGroup(ctx, obj, state, "archive", &data.Archive); err != nil {
			return nil, fmt.Errorf("release %q revision %d group \"archive\": %w", state.Name, state.Revision, err)
		}
	}

	return data, nil
}

func (b *kubeStorageBackend) loadMultipartGroup(ctx context.Context, obj *storedObject, state *multipartState, name string, target any) error {
	body, err := b.readMultipartGroup(ctx, obj, state, name)
	if err != nil {
		return fmt.Errorf("read multipart group data: %w", err)
	}

	if err := decodeMultipartGroup(body, target); err != nil {
		return fmt.Errorf("%w: decode group: %w", ErrReleaseUndecodable, err)
	}

	log.Default.Debug(ctx, "Read group %q of multipart revision %d of release %q: %s (parts: %d)", name, state.Revision, state.Name, humanize.IBytes(uint64(len(body))), state.Groups[name].PartCount)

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

		log.Default.Trace(ctx, "Read part %q: %s", key, humanize.IBytes(uint64(len(chunk))))
	}

	if body.Len() != descriptor.CompressedSize {
		return nil, fmt.Errorf("%w: compressed group %q contains %d bytes, expected %d", ErrReleaseUndecodable, name, body.Len(), descriptor.CompressedSize)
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
		return backend.loadMultipartData(ctx, entry.helmHead, entry.multipartState, opts)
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
		return backend.loadMultipartData(ctx, head, state, opts)
	}

	if kubernetes && rls.Labels[multipartRoleLabel] == multipartHeadRole {
		delete(rls.Labels, multipartRoleLabel)
	}

	return revisionDataFromRelease(rls), nil
}

// LazyReleaseToResourceSpecs reads the resources group of a release if it was not read yet and
// converts it to resource specs.
func LazyReleaseToResourceSpecs(ctx context.Context, rel *LazyRelease, releaseNamespace string) ([]*spec.ResourceSpec, error) {
	resourcesRelease, err := rel.resourcesRelease(ctx)
	if err != nil {
		return nil, fmt.Errorf("get resources of revision %d: %w", rel.Version(), err)
	}

	specs, err := ReleaseToResourceSpecs(ctx, resourcesRelease, releaseNamespace)
	if err != nil {
		return nil, fmt.Errorf("convert resources of revision %d: %w", rel.Version(), err)
	}

	return specs, nil
}

// RevisionDataToResourceSpecs converts the resources group of a revision to resource specs.
func RevisionDataToResourceSpecs(ctx context.Context, data *RevisionData, releaseNamespace string) ([]*spec.ResourceSpec, error) {
	if !data.Loaded.Resources || data.Resources == nil {
		return nil, errors.New("resources group is required")
	}

	acc, err := helmrel.NewAccessor(revisionDataRelease(data))
	if err != nil {
		return nil, fmt.Errorf("wrap release resources: %w", err)
	}

	specs, err := ReleaseToResourceSpecs(ctx, acc, releaseNamespace)
	if err != nil {
		return nil, fmt.Errorf("convert release resources: %w", err)
	}

	return specs, nil
}

func revisionDataFromRelease(rls *helmrelease.Release) *RevisionData {
	data := &RevisionData{
		Revision:      revisionFromRelease(rls),
		ApplyMethod:   rls.ApplyMethod,
		FirstDeployed: rls.Info.FirstDeployed,
		LastDeployed:  rls.Info.LastDeployed,
		Deleted:       rls.Info.Deleted,
		Description:   rls.Info.Description,
		Labels:        maps.Clone(rls.Labels),
		Loaded:        LoadRevisionOptions{Archive: true, Resources: true},
		Resources:     revisionResourcesFromRelease(rls),
		Config:        rls.Config,
		ordinary:      rls,
	}
	if rls.Chart != nil {
		data.Archive = rls.Chart

		if rls.Chart.Metadata != nil {
			data.Chart = &ReleaseSummaryChart{
				Name:       rls.Chart.Metadata.Name,
				Version:    rls.Chart.Metadata.Version,
				AppVersion: rls.Chart.Metadata.AppVersion,
			}
		}
	}

	return data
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
	}

	rls := &helmrelease.Release{
		ApplyMethod: data.ApplyMethod,
		Name:        data.Revision.Name,
		Namespace:   data.Revision.Namespace,
		Version:     data.Revision.Version,
		Info:        info,
		Labels:      maps.Clone(data.Labels),
		Config:      data.Config,
	}
	if data.Resources != nil {
		rls.Manifest = data.Resources.Manifest
		rls.Hooks = data.Resources.Hooks
		rls.UnstoredManifest = data.Resources.UnstoredManifest
		info.Notes = data.Resources.Notes
	}

	rls.Chart = data.Archive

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
