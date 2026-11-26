package release

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"sort"
	"strconv"
	"strings"

	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/werf/nelm/v2/pkg/log"
)

func (s *releaseStorage) kubeRevisionSummaries(ctx context.Context, b *kubeStorageBackend, name string, opts ListRevisionSummariesOptions) ([]RevisionSummary, error) {
	namespace, err := s.requireNamespace()
	if err != nil {
		return nil, err
	}

	if name == "" {
		return nil, errors.New("release name is required")
	}

	objects, _, err := b.logicalRevisionObjects(ctx, namespace, name)
	if err != nil {
		return nil, err
	}

	states := map[int]*storedObject{}

	var revisions []Revision
	for _, obj := range objects {
		revision, ok, err := logicalObjectRevision(obj)
		if err != nil {
			if errors.Is(err, ErrRevisionDeleting) {
				return nil, err
			}

			log.Default.Error(ctx, "Skipped storage object: %s", err)

			continue
		}

		if !ok {
			continue
		}

		revisions = append(revisions, revision)
		if revision.Multipart {
			states[revision.Version] = obj
		}
	}

	sort.Slice(revisions, func(i, j int) bool { return revisions[i].Version < revisions[j].Version })

	var versions []int
	if opts.Limit > 0 {
		if len(revisions) > opts.Limit {
			revisions = revisions[len(revisions)-opts.Limit:]
		}

		if len(revisions) == 0 {
			return nil, nil
		}

		for _, revision := range revisions {
			versions = append(versions, revision.Version)
		}
	}

	var result []RevisionSummary
	for _, revision := range revisions {
		if obj := states[revision.Version]; obj != nil {
			summary, err := b.summarizeLogicalObject(ctx, obj)
			if err != nil {
				return nil, err
			}

			result = append(result, summary)
		}
	}

	if err := b.listWithBodies(ctx, namespace, name, versions, func(obj *storedObject) error {
		revision, ok, err := revisionFromStoredObject(obj)
		if err != nil {
			log.Default.Error(ctx, "Skipped storage object: %s", err)

			return nil
		}

		if ok && states[revision.Version] == nil {
			summary, err := b.summarizeLogicalObject(ctx, obj)
			if err != nil {
				return err
			}

			result = append(result, summary)
		}

		return nil
	}); err != nil {
		return nil, err
	}

	sort.Slice(result, func(i, j int) bool { return result[i].Revision.Version < result[j].Revision.Version })

	return result, nil
}

func (s *releaseStorage) kubeRevisions(ctx context.Context, b *kubeStorageBackend, namespace, name string, withAnnotations, strict bool) ([]Revision, error) {
	objects, _, err := b.logicalRevisionObjects(ctx, namespace, name)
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

	objects, _, err := b.logicalRevisionObjects(ctx, s.namespace, "")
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
	selector, err := labels.Parse(opts.LabelSelector)
	if err != nil {
		return nil, fmt.Errorf("parse release label selector: %w", err)
	}

	objects, _, err := b.logicalRevisionObjects(ctx, s.namespace, "")
	if err != nil {
		return nil, err
	}

	states := map[string]*storedObject{}

	latest := map[string]RevisionSummary{}
	for _, obj := range objects {
		if obj.Labels[storageLabelOwner] != multipartOwner {
			continue
		}

		revision, _, err := logicalObjectRevision(obj)
		if err != nil {
			return nil, err
		}

		states[obj.Namespace+"/"+storageKey(revision.Name, revision.Version)] = obj
		if !selector.Matches(labels.Set(obj.Labels)) {
			continue
		}

		id := obj.Namespace + "/" + revision.Name
		if current, ok := latest[id]; !ok || current.Revision.Version < revision.Version {
			latest[id] = RevisionSummary{Revision: revision}
		}
	}

	if err := b.scanLatestCandidates(ctx, s.namespace, selector, true, true, func(obj *storedObject) error {
		if states[obj.Namespace+"/"+obj.Key] != nil {
			return nil
		}

		revision, ok, err := revisionFromStoredObject(obj)
		if err != nil {
			log.Default.Error(ctx, "Skipped storage object: %s", err)

			return nil
		}

		if !ok {
			return nil
		}

		id := revision.Namespace + "/" + revision.Name
		if current, found := latest[id]; found && current.Revision.Version >= revision.Version {
			return nil
		}

		latest[id], err = b.summarizeLogicalObject(ctx, obj)

		return err
	}); err != nil {
		return nil, err
	}

	result := make([]RevisionSummary, 0, len(latest))
	for _, summary := range latest {
		if summary.Revision.Multipart {
			obj := states[summary.Revision.Namespace+"/"+storageKey(summary.Revision.Name, summary.Revision.Version)]

			summary, err = b.summarizeLogicalObject(ctx, obj)
			if err != nil {
				return nil, err
			}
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

func (b *kubeStorageBackend) logicalRevisionObjects(ctx context.Context, namespace, name string) ([]*storedObject, []*storedObject, error) {
	selector := "owner in (helm,nelm)"
	if name != "" {
		if problems := validation.IsValidLabelValue(name); len(problems) != 0 {
			return nil, nil, fmt.Errorf("invalid release name %q: %v", name, problems)
		}

		selector += ",name=" + name
	}

	var candidates []*storedObject

	visit := func(obj *storedObject) error {
		candidates = append(candidates, obj)

		return nil
	}
	if b.metadataClient != nil {
		if err := b.listMetadataPages(ctx, namespace, selector, visit); err != nil {
			return nil, nil, err
		}
	} else {
		helmSelector := "owner=helm"

		stateSelector := "owner=nelm," + multipartRoleLabel + "=state"
		if name != "" {
			helmSelector += ",name=" + name
			stateSelector += ",name=" + name
		}

		if err := b.listBodies(ctx, namespace, helmSelector, visit); err != nil {
			return nil, nil, err
		}

		if err := b.listBodies(ctx, namespace, stateSelector, visit); err != nil {
			return nil, nil, err
		}
	}

	states := map[string]*storedObject{}

	var heads []*storedObject
	for _, obj := range candidates {
		if obj.Labels[storageLabelOwner] == storageOwner {
			heads = append(heads, obj)
			continue
		}

		revision, isState, err := multipartObjectRevision(obj)
		if err != nil {
			return nil, nil, err
		}

		if !isState {
			continue
		}

		states[obj.Namespace+"/"+storageKey(revision.Name, revision.Version)] = obj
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

func (b *kubeStorageBackend) summarizeLogicalObject(ctx context.Context, obj *storedObject) (RevisionSummary, error) {
	revision, _, err := logicalObjectRevision(obj)
	if err != nil {
		return RevisionSummary{Revision: revision, DecodeErr: err}, nil
	}

	if obj.Body == nil {
		obj, err = b.get(ctx, obj.Namespace, obj.Key)
		if err != nil {
			return RevisionSummary{}, err
		}
	}

	if revision.Multipart {
		state, err := decodeMultipartState(obj)
		if err != nil {
			return RevisionSummary{Revision: revision, DecodeErr: err}, nil
		}

		if state.Deleting {
			return RevisionSummary{}, ErrRevisionDeleting
		}

		revision.StoragePhase, revision.PayloadAbsent, revision.Deleting = state.Phase, state.Phase != multipartPhasePublished, state.Deleting

		return RevisionSummary{
			Revision: revision,
			Summary: &ReleaseSummary{
				Annotations: maps.Clone(obj.Annotations),
				Chart:       state.ChartSummary,
				DeployedAt:  state.Info.LastDeployed,
			},
		}, nil
	}

	classified, err := b.classifyMultipartHeadSummary(ctx, obj, revision)
	if err != nil {
		return RevisionSummary{Revision: revision, DecodeErr: err}, nil
	}

	if classified.Summary != nil {
		return classified, nil
	}

	summary, err := decodeStoredSummary(obj)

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
	if obj.head != nil && revision.Deleting {
		return revision, isState, fmt.Errorf("%w: release %q revision %d", ErrRevisionDeleting, revision.Name, revision.Version)
	}

	if obj.head != nil {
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

	if !strings.HasPrefix(obj.Key, "nelm.release.v1.") && obj.Labels[multipartRoleLabel] == "" {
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

		revision.Deleting = phase == multipartPhaseDeleting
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
