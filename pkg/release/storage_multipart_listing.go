package release

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/werf/nelm/v2/pkg/log"
)

var multipartObjectKeyPattern = regexp.MustCompile(`^nelm\.release\.v1\..+\.v[1-9][0-9]*\.(state|(resources|config|defaults|archive)\.[a-z0-9-]+\.part-(0|[1-9][0-9]*))$`)

func (s *releaseStorage) kubeRevisionSummaries(ctx context.Context, b *kubeStorageBackend, name string, opts ListRevisionSummariesOptions) ([]RevisionSummary, error) {
	namespace, err := s.requireNamespace()
	if err != nil {
		return nil, err
	}

	if name == "" {
		return nil, errors.New("release name is required")
	}

	objects, _, err := b.logicalRevisionObjects(ctx, namespace, name, "")
	if err != nil {
		return nil, err
	}

	byVersion := make(map[int]*storedObject, len(objects))
	for _, obj := range objects {
		revision, ok, err := logicalObjectRevision(obj)
		if err != nil {
			log.Default.Error(ctx, "Skipped storage object: %s", err)
			continue
		}

		if ok {
			byVersion[revision.Version] = obj
		}
	}

	selected := slices.Sorted(maps.Keys(byVersion))
	if opts.Limit > 0 && len(selected) > opts.Limit {
		selected = selected[len(selected)-opts.Limit:]
	}

	var (
		result           []RevisionSummary
		ordinaryVersions []int
	)

	ordinary := map[string]*storedObject{}
	for _, v := range selected {
		obj := byVersion[v]
		if obj.Labels[storageLabelOwner] == storageOwner && !obj.deleting {
			ordinary[obj.Key] = obj

			ordinaryVersions = append(ordinaryVersions, v)

			continue
		}

		summary, err := b.summarizeLogicalObject(ctx, obj, nil)
		if err != nil {
			return nil, err
		}

		result = append(result, summary)
	}

	if len(ordinaryVersions) > 0 {
		if opts.Limit <= 0 && len(ordinaryVersions) == len(byVersion) {
			ordinaryVersions = nil
		}

		if err := b.listWithBodies(ctx, namespace, name, ordinaryVersions, func(body *storedObject) error {
			obj := ordinary[body.Key]
			if obj == nil {
				return nil
			}

			summary, err := b.summarizeLogicalObject(ctx, obj, body)
			if err != nil {
				return err
			}

			result = append(result, summary)

			return nil
		}); err != nil {
			return nil, err
		}
	}

	sort.Slice(result, func(i, j int) bool { return result[i].Revision.Version < result[j].Revision.Version })

	return result, nil
}

func (s *releaseStorage) kubeRevisions(ctx context.Context, b *kubeStorageBackend, namespace, name string, withAnnotations, strict bool) ([]Revision, error) {
	objects, _, err := b.logicalRevisionObjects(ctx, namespace, name, "")
	if err != nil {
		return nil, err
	}

	return objectRevisions(ctx, objects, withAnnotations, strict)
}

func (s *releaseStorage) latestKubeObjects(ctx context.Context, b *kubeStorageBackend, selectorText string) (map[string]*storedObject, error) {
	selector, err := labels.Parse(selectorText)
	if err != nil {
		return nil, fmt.Errorf("parse release label selector: %w", err)
	}

	objects, _, err := b.logicalRevisionObjects(ctx, s.namespace, "", selector.String())
	if err != nil {
		return nil, err
	}

	latest := map[string]*storedObject{}
	for _, obj := range objects {
		revision, ok, err := logicalObjectRevision(obj)
		if err != nil {
			if obj.Labels[storageLabelOwner] == multipartOwner {
				return nil, err
			}

			log.Default.Error(ctx, "Skipped storage object: %s", err)

			continue
		}

		if !ok || !selector.Matches(labels.Set(obj.Labels)) {
			continue
		}

		key := revision.Namespace + "/" + revision.Name

		current, found := latest[key]
		if found {
			currentRevision, _, err := logicalObjectRevision(current)
			if err != nil {
				return nil, err
			}

			if currentRevision.Version >= revision.Version {
				continue
			}
		}

		latest[key] = obj
	}

	return latest, nil
}

func (s *releaseStorage) latestKubeRevisions(ctx context.Context, b *kubeStorageBackend, opts LatestRevisionsOptions) ([]Revision, error) {
	objects, err := s.latestKubeObjects(ctx, b, opts.LabelSelector)
	if err != nil {
		return nil, err
	}

	var revisions []Revision
	for _, obj := range objects {
		revision, _, err := logicalObjectRevision(obj)
		if err != nil {
			return nil, err
		}

		if opts.SkipAnnotations {
			revision.Annotations = nil
		}

		revisions = append(revisions, revision)
	}

	sort.Slice(revisions, func(i, j int) bool {
		if revisions[i].Namespace != revisions[j].Namespace {
			return revisions[i].Namespace < revisions[j].Namespace
		}

		return revisions[i].Name < revisions[j].Name
	})

	return revisions, nil
}

func (s *releaseStorage) latestKubeSummaries(ctx context.Context, b *kubeStorageBackend, opts ListLatestSummariesOptions) ([]RevisionSummary, error) {
	objects, err := s.latestKubeObjects(ctx, b, opts.LabelSelector)
	if err != nil {
		return nil, err
	}

	result := make([]RevisionSummary, 0, len(objects))
	for _, obj := range objects {
		summary, err := b.summarizeLogicalObject(ctx, obj, nil)
		if err != nil {
			return nil, err
		}

		result = append(result, summary)
	}

	sort.Slice(result, func(i, j int) bool {
		if result[i].Revision.Namespace != result[j].Revision.Namespace {
			return result[i].Revision.Namespace < result[j].Revision.Namespace
		}

		return result[i].Revision.Name < result[j].Revision.Name
	})

	return result, nil
}

func (b *kubeStorageBackend) logicalRevisionObjects(ctx context.Context, namespace, name, filter string) ([]*storedObject, []*storedObject, error) {
	if name != "" {
		if problems := validation.IsValidLabelValue(name); len(problems) > 0 {
			return nil, nil, fmt.Errorf("invalid release name %q: %v", name, problems)
		}
	}

	states := map[string]*storedObject{}
	heads := map[string]*storedObject{}

	for _, selector := range []string{"owner=helm", "owner=nelm," + multipartRoleLabel + "!=part"} {
		if name != "" {
			selector += ",name=" + name
		}

		if filter != "" {
			selector += "," + filter
		}

		if err := b.listMetadataPages(ctx, namespace, selector, func(obj *storedObject) error {
			if obj.Labels[storageLabelOwner] == storageOwner {
				heads[obj.Namespace+"/"+obj.Key] = obj

				return nil
			}

			revision, isState, err := multipartObjectRevision(obj)
			if err != nil {
				return err
			}

			if isState {
				states[obj.Namespace+"/"+storageKey(revision.Name, revision.Version)] = obj
			}

			return nil
		}); err != nil {
			return nil, nil, err
		}
	}

	if filter != "" {
		// A selector may match only one side of a linked pair. Resolve its peer before applying authoritative state labels.
		for key, state := range states {
			if heads[key] != nil {
				continue
			}

			head, err := b.getObjectMetadata(ctx, state.Namespace, storageKey(state.Labels[storageLabelName], lo.Must(strconv.Atoi(state.Labels[storageLabelVersion]))))
			if errors.Is(err, ErrReleaseNotFound) {
				continue
			}

			if err != nil {
				return nil, nil, err
			}

			if linkedMultipartHead(head, state) {
				heads[key] = head
			}
		}
	}

	for key, head := range heads {
		if head.Labels[multipartStateUIDLabel] == "" || states[key] != nil {
			continue
		}

		r, ok, err := revisionFromStoredObject(head)
		if err != nil || !ok {
			continue
		}

		state, err := b.getObjectMetadata(ctx, r.Namespace, multipartStateName(r.Name, r.Version))
		if errors.Is(err, ErrReleaseNotFound) {
			continue
		}

		if err != nil {
			return nil, nil, err
		}

		if linkedMultipartHead(head, state) {
			_, isState, err := multipartObjectRevision(state)
			if err != nil {
				return nil, nil, err
			}

			if !isState {
				return nil, nil, fmt.Errorf("invalid linked multipart state %q", state.Key)
			}

			states[key] = state
		}
	}

	result := make([]*storedObject, 0, len(heads)+len(states))
	for _, head := range heads {
		key := head.Namespace + "/" + head.Key
		if state := states[key]; state != nil && linkedMultipartHead(head, state) {
			state.head = head
			result = append(result, state)

			delete(states, key)
		} else {
			result = append(result, head)
		}
	}

	return result, lo.Values(states), nil
}

func (b *kubeStorageBackend) summarizeLogicalObject(ctx context.Context, selected, body *storedObject) (RevisionSummary, error) {
	revision, _, err := logicalObjectRevision(selected)
	if err != nil {
		return RevisionSummary{Revision: revision, DecodeErr: err}, nil
	}

	if revision.Deleting {
		return RevisionSummary{Revision: revision, DecodeErr: deletingRevisionError(revision)}, nil
	}

	if body == nil {
		body, err = b.get(ctx, selected.Namespace, selected.Key)
		if err != nil {
			return RevisionSummary{}, fmt.Errorf("read release %s/%s revision %d from storage object %q: %w", revision.Namespace, revision.Name, revision.Version, selected.Key, err)
		}
	}

	if (selected.UID != "" && body.UID != "" && selected.UID != body.UID) ||
		(selected.ResourceVersion != "" && body.ResourceVersion != "" && selected.ResourceVersion != body.ResourceVersion) {
		err := fmt.Errorf("storage object %q for release %s/%s revision %d changed since its metadata was read; retry reading", selected.Key, revision.Namespace, revision.Name, revision.Version)

		return RevisionSummary{Revision: revision, DecodeErr: err}, nil
	}

	if body.deleting {
		revision.Deleting, revision.deletingObject = true, body.Key

		return RevisionSummary{Revision: revision, DecodeErr: deletingRevisionError(revision)}, nil
	}

	if revision.Multipart {
		state, err := decodeMultipartState(body)
		if err != nil {
			return RevisionSummary{Revision: revision, DecodeErr: err}, nil
		}

		if state.Deleting {
			revision.Deleting = true

			return RevisionSummary{Revision: revision, DecodeErr: deletingRevisionError(revision)}, nil
		}

		revision.StoragePhase, revision.PayloadAbsent = state.Phase, state.Phase != multipartPhasePublished

		return RevisionSummary{
			Revision: revision,
			Summary: &ReleaseSummary{
				Annotations: maps.Clone(body.Annotations),
				Chart:       state.ChartSummary,
				DeployedAt:  state.Info.LastDeployed,
			},
		}, nil
	}

	var diagnostic helmHeadDiagnostic
	if err := decodeReleaseBody(body.Body, &diagnostic); err != nil {
		return RevisionSummary{Revision: revision, DecodeErr: fmt.Errorf("%w: inspect release head %q: %w", ErrReleaseUndecodable, body.Key, err)}, nil
	}

	revision, err = classifyMultipartHead(ctx, &diagnostic, body, revision)
	if err != nil {
		return RevisionSummary{Revision: revision, DecodeErr: err}, nil
	}

	summary, err := storedSummary(body, &diagnostic)

	return RevisionSummary{Revision: revision, Summary: summary, DecodeErr: err}, nil
}

func objectRevisions(ctx context.Context, objects []*storedObject, withAnnotations, strict bool) ([]Revision, error) {
	var revisions []Revision
	for _, obj := range objects {
		revision, ok, err := logicalObjectRevision(obj)
		if err != nil {
			if strict || obj.Labels[storageLabelOwner] == multipartOwner {
				return nil, err
			}

			log.Default.Error(ctx, "Skipped storage object: %s", err)

			continue
		}

		if !ok {
			continue
		}

		if strict && revision.StoragePhase == multipartPhaseDeleting {
			return nil, deletingRevisionError(revision)
		}

		if !withAnnotations {
			revision.Annotations = nil
		}

		revisions = append(revisions, revision)
	}

	sort.Slice(revisions, func(i, j int) bool { return revisions[i].Version < revisions[j].Version })

	return revisions, nil
}

func logicalObjectRevision(obj *storedObject) (Revision, bool, error) {
	if obj.Labels[storageLabelOwner] != multipartOwner {
		revision, ok, err := revisionFromStoredObject(obj)

		return revision, ok, err
	}

	revision, isState, err := multipartObjectRevision(obj)
	if obj.head != nil {
		if obj.head.deleting && !revision.Deleting {
			revision.Deleting, revision.deletingObject = true, obj.head.Key
		}

		revision.HeadStatus = obj.head.Labels[storageLabelStatus]
	}

	return revision, isState, err
}

func linkedMultipartHead(head, state *storedObject) bool {
	name, version := state.Labels[storageLabelName], state.Labels[storageLabelVersion]

	return state.UID != "" && head.Labels[multipartStateUIDLabel] == state.UID && head.Namespace == state.Namespace &&
		head.Labels[storageLabelOwner] == storageOwner && head.Labels[storageLabelName] == name && head.Labels[storageLabelVersion] == version &&
		head.Key == "sh.helm.release.v1."+name+".v"+version
}

func multipartObjectRevision(obj *storedObject) (Revision, bool, error) {
	if obj.Labels[storageLabelOwner] != multipartOwner {
		return Revision{}, false, nil
	}

	if !multipartObjectKeyPattern.MatchString(obj.Key) {
		return Revision{}, false, nil
	}

	name := obj.Labels[storageLabelName]

	version, err := strconv.Atoi(obj.Labels[storageLabelVersion])
	if err != nil || name == "" || version <= 0 || obj.Labels[storageLabelVersion] != strconv.Itoa(version) {
		return Revision{}, false, fmt.Errorf("invalid multipart object identity %q", obj.Key)
	}

	revision := Revision{
		Name:        name,
		Namespace:   obj.Namespace,
		Version:     version,
		Status:      obj.Labels[storageLabelStatus],
		Annotations: maps.Clone(obj.Annotations),
		Multipart:   true,
	}
	if obj.Labels[multipartRoleLabel] == "state" && obj.Key == multipartStateName(name, version) {
		phase := obj.Labels[multipartPhaseLabel]
		if phase != multipartPhasePreparing && phase != multipartPhasePublished && phase != multipartPhaseAborted && phase != multipartPhaseDeleting {
			return Revision{}, false, fmt.Errorf("invalid multipart state phase on %q", obj.Key)
		}

		revision.Deleting = obj.deleting || phase == multipartPhaseDeleting
		revision.StoragePhase, revision.PayloadAbsent = phase, phase != multipartPhasePublished

		return revision, true, nil
	}

	if obj.Labels[multipartRoleLabel] == "part" {
		group, generation := obj.Labels[multipartGroupLabel], obj.Labels[multipartGenerationLabel]

		indexStart := strings.LastIndex(obj.Key, ".part-")
		if indexStart >= 0 {
			index, err := strconv.Atoi(obj.Key[indexStart+6:])
			state := &multipartState{Name: name, Revision: version}

			validGroup := group == "resources" || group == "config" || group == "defaults" || group == "archive"
			if err == nil && index >= 0 && validGroup && len(validation.IsDNS1123Label(generation)) == 0 && obj.Key == multipartPartName(state, group, generation, index) {
				return revision, false, nil
			}
		}
	}

	return Revision{}, false, fmt.Errorf("unrecognized multipart object %q; preserving its data", obj.Key)
}
