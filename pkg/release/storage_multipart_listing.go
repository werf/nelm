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

// The Helm head is required. A multipart state is present only when linked to that head.
type revisionObjects struct {
	helmHead, multipartState *storedObject
}

func (o revisionObjects) primary() *storedObject {
	if o.multipartState != nil {
		return o.multipartState
	}

	return o.helmHead
}

func (s *ReleaseStorage) latestKubeObjects(ctx context.Context, b *kubeStorageBackend, selectorText string) (map[string]revisionObjects, error) {
	selector, err := labels.Parse(selectorText)
	if err != nil {
		return nil, fmt.Errorf("parse release label selector: %w", err)
	}

	objects, _, err := b.logicalRevisionObjects(ctx, s.namespace, "", selector.String())
	if err != nil {
		return nil, fmt.Errorf("list release objects matching label selector: %w", err)
	}

	latest := map[string]revisionObjects{}
	for _, objs := range objects {
		obj := objs.primary()

		revision, ok, err := logicalObjectRevision(objs)
		if err != nil {
			if obj.Labels[storageLabelOwner] == multipartOwner {
				return nil, fmt.Errorf("read multipart revision from %q: %w", obj.Key, err)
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
				return nil, fmt.Errorf("read current latest revision from %q: %w", current.primary().Key, err)
			}

			if currentRevision.Version >= revision.Version {
				continue
			}
		}

		latest[key] = objs
	}

	return latest, nil
}

func (s *ReleaseStorage) latestKubeRevisions(ctx context.Context, b *kubeStorageBackend, opts LatestRevisionsOptions) ([]Revision, error) {
	objects, err := s.latestKubeObjects(ctx, b, opts.LabelSelector)
	if err != nil {
		return nil, fmt.Errorf("select latest release objects: %w", err)
	}

	var revisions []Revision
	for _, objs := range objects {
		revision, _, err := logicalObjectRevision(objs)
		if err != nil {
			return nil, fmt.Errorf("read latest revision from %q: %w", objs.primary().Key, err)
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

func (b *kubeStorageBackend) linkedMultipartHeadMetadata(ctx context.Context, state *storedObject) (*storedObject, bool, error) {
	key := storageKey(state.Labels[storageLabelName], lo.Must(strconv.Atoi(state.Labels[storageLabelVersion])))

	head, err := b.getObjectMetadata(ctx, state.Namespace, key)
	if errors.Is(err, ErrReleaseNotFound) {
		return nil, false, nil
	}

	if err != nil {
		return nil, false, fmt.Errorf("read head linked to multipart state %q: %w", state.Key, err)
	}

	return head, linkedMultipartHead(head, state), nil
}

func (b *kubeStorageBackend) linkedMultipartStateMetadata(ctx context.Context, head *storedObject) (*storedObject, bool, error) {
	revision, ok, err := revisionFromStoredObject(head)
	if err != nil || !ok {
		return nil, false, nil
	}

	state, err := b.getObjectMetadata(ctx, revision.Namespace, multipartStateName(revision.Name, revision.Version))
	if errors.Is(err, ErrReleaseNotFound) {
		return nil, false, nil
	}

	if err != nil {
		return nil, false, fmt.Errorf("read state linked to release head %q: %w", head.Key, err)
	}

	if !linkedMultipartHead(head, state) {
		return nil, false, nil
	}

	_, isState, err := multipartObjectRevision(state)
	if err != nil {
		return nil, false, fmt.Errorf("validate linked multipart state %q: %w", state.Key, err)
	}

	if !isState {
		return nil, false, fmt.Errorf("invalid linked multipart state %q", state.Key)
	}

	return state, true, nil
}

func (b *kubeStorageBackend) listLatestSummaries(ctx context.Context, namespace string, opts ListLatestSummariesOptions) ([]RevisionSummary, error) {
	selector, err := labels.Parse(opts.LabelSelector)
	if err != nil {
		return nil, fmt.Errorf("parse release label selector: %w", err)
	}

	latest := map[string]RevisionSummary{}

	var (
		candidate         *storedObject
		candidateRevision Revision
		candidateID       string
	)

	summarize := func() {
		if candidate != nil {
			latest[candidateID] = summarizeRevisionBody(candidateRevision, candidate)
			candidate = nil
		}
	}

	if err := b.listSummaryCandidates(ctx, namespace, "", selector.String(), func(revision Revision, obj *storedObject) {
		id := revision.Namespace + "/" + revision.Name
		if candidate != nil && id != candidateID {
			summarize()
		}

		if current, found := latest[id]; found && revision.Version <= current.Revision.Version {
			return
		}

		if candidate == nil || revision.Version > candidateRevision.Version {
			candidate, candidateRevision, candidateID = obj, revision, id
		}
	}); err != nil {
		return nil, fmt.Errorf("list candidates for latest release summaries: %w", err)
	}

	summarize()

	result := lo.Values(latest)
	sort.Slice(result, func(i, j int) bool {
		if result[i].Revision.Namespace != result[j].Revision.Namespace {
			return result[i].Revision.Namespace < result[j].Revision.Namespace
		}

		return result[i].Revision.Name < result[j].Revision.Name
	})

	for _, summary := range result {
		warnCopiedMultipartStub(ctx, summary.Revision)
	}

	return result, nil
}

func (b *kubeStorageBackend) listLimitedRevisionSummaries(ctx context.Context, namespace, name string, limit int) ([]RevisionSummary, error) {
	objects, _, err := b.logicalRevisionObjects(ctx, namespace, name, "")
	if err != nil {
		return nil, fmt.Errorf("list objects for release history: %w", err)
	}

	byVersion := make(map[int]revisionObjects, len(objects))
	for _, objs := range objects {
		revision, ok, err := logicalObjectRevision(objs)
		if err != nil {
			log.Default.Error(ctx, "Skipped storage object: %s", err)
			continue
		}

		if ok {
			byVersion[revision.Version] = objs
		}
	}

	versions := slices.Sorted(maps.Keys(byVersion))
	if len(versions) > limit {
		versions = versions[len(versions)-limit:]
	}

	if len(versions) == 0 {
		return nil, nil
	}

	result := make([]RevisionSummary, 0, len(versions))

	selected := make(map[string]revisionObjects, len(versions))
	versionsByOwner := map[string][]int{}

	for _, version := range versions {
		objs := byVersion[version]
		obj := objs.primary()

		if obj.deleting || (objs.helmHead != nil && objs.helmHead.deleting) {
			summary, err := b.summarizeLogicalObject(ctx, objs, nil)
			if err != nil {
				return nil, fmt.Errorf("summarize deleting revision %d: %w", version, err)
			}

			result = append(result, summary)

			continue
		}

		selected[obj.Key] = objs
		owner := obj.Labels[storageLabelOwner]
		versionsByOwner[owner] = append(versionsByOwner[owner], version)
	}

	for owner, versions := range versionsByOwner {
		selector, err := kubeStorageSelector(owner, name, versions)
		if err != nil {
			return nil, fmt.Errorf("build selector for %q revision summaries: %w", owner, err)
		}

		if err := b.listBodies(ctx, namespace, selector, func(body *storedObject) error {
			objs, found := selected[body.Key]
			if !found {
				return nil
			}

			summary, err := b.summarizeLogicalObject(ctx, objs, body)
			if err != nil {
				return fmt.Errorf("summarize selected release object %q: %w", body.Key, err)
			}

			result = append(result, summary)

			return nil
		}); err != nil {
			return nil, fmt.Errorf("list bodies for selected %q revisions: %w", owner, err)
		}
	}

	return result, nil
}

func (b *kubeStorageBackend) listRevisionSummaries(ctx context.Context, namespace, name string, opts ListRevisionSummariesOptions) ([]RevisionSummary, error) {
	var result []RevisionSummary
	if opts.Limit > 0 {
		summaries, err := b.listLimitedRevisionSummaries(ctx, namespace, name, opts.Limit)
		if err != nil {
			return nil, fmt.Errorf("read latest %d summaries for release %q: %w", opts.Limit, name, err)
		}

		result = summaries
	} else if err := b.listSummaryCandidates(ctx, namespace, name, "", func(revision Revision, obj *storedObject) {
		summary := summarizeRevisionBody(revision, obj)
		warnCopiedMultipartStub(ctx, summary.Revision)
		result = append(result, summary)
	}); err != nil {
		return nil, fmt.Errorf("list summary candidates for release %q: %w", name, err)
	}

	sort.Slice(result, func(i, j int) bool { return result[i].Revision.Version < result[j].Revision.Version })

	return result, nil
}

func (b *kubeStorageBackend) listSummaryCandidates(ctx context.Context, namespace, name, filter string, visit func(Revision, *storedObject)) error {
	helmSelector, nelmSelector, err := multipartListSelectors(name, filter)
	if err != nil {
		return fmt.Errorf("build selectors for revision summaries: %w", err)
	}

	emit := func(objs revisionObjects) error {
		obj := objs.primary()

		revision, ok, err := logicalObjectRevision(objs)
		if err != nil {
			if obj.Labels[storageLabelOwner] == multipartOwner {
				return fmt.Errorf("read multipart summary candidate %q: %w", obj.Key, err)
			}

			log.Default.Error(ctx, "Skipped storage object: %s", err)

			return nil
		}

		if ok {
			visit(revision, obj)
		}

		return nil
	}

	heads := map[string]*storedObject{}
	if err := b.listBodies(ctx, namespace, helmSelector, func(head *storedObject) error {
		if head.Labels[multipartStateUIDLabel] == "" {
			return emit(revisionObjects{helmHead: head})
		}

		heads[head.Namespace+"/"+head.Key] = head

		return nil
	}); err != nil {
		return fmt.Errorf("list Helm heads for revision summaries: %w", err)
	}

	if err := b.listBodies(ctx, namespace, nelmSelector, func(state *storedObject) error {
		revision, isState, err := multipartObjectRevision(state)
		if err != nil {
			return fmt.Errorf("identify multipart state %q: %w", state.Key, err)
		}

		if !isState {
			return nil
		}

		key := state.Namespace + "/" + storageKey(revision.Name, revision.Version)

		head := heads[key]
		if head != nil {
			delete(heads, key)

			if !linkedMultipartHead(head, state) {
				return emit(revisionObjects{helmHead: head})
			}
		} else {
			if filter == "" {
				return nil
			}

			var linked bool

			head, linked, err = b.linkedMultipartHeadMetadata(ctx, state)
			if err != nil {
				return fmt.Errorf("resolve head for matching multipart state %q: %w", state.Key, err)
			}

			if !linked {
				return nil
			}
		}

		return emit(revisionObjects{helmHead: head, multipartState: state})
	}); err != nil {
		return fmt.Errorf("list multipart states for revision summaries: %w", err)
	}

	for _, head := range heads {
		if filter != "" {
			// A matching head may point to a state excluded by the selector.
			_, linked, err := b.linkedMultipartStateMetadata(ctx, head)
			if err != nil {
				return fmt.Errorf("resolve state for matching head %q: %w", head.Key, err)
			}

			if linked {
				continue
			}
		}

		if err := emit(revisionObjects{helmHead: head}); err != nil {
			return fmt.Errorf("read summary candidate for unmatched head %q: %w", head.Key, err)
		}
	}

	return nil
}

func (b *kubeStorageBackend) logicalRevisionObjects(ctx context.Context, namespace, name, filter string) ([]revisionObjects, []*storedObject, error) {
	helmSelector, nelmSelector, err := multipartListSelectors(name, filter)
	if err != nil {
		return nil, nil, fmt.Errorf("build selectors for revision metadata: %w", err)
	}

	states := map[string]*storedObject{}
	heads := map[string]*storedObject{}

	for _, selector := range []string{helmSelector, nelmSelector} {
		if err := b.listMetadataPages(ctx, namespace, selector, func(obj *storedObject) error {
			if obj.Labels[storageLabelOwner] == storageOwner {
				heads[obj.Namespace+"/"+obj.Key] = obj

				return nil
			}

			revision, isState, err := multipartObjectRevision(obj)
			if err != nil {
				return fmt.Errorf("identify multipart revision object %q: %w", obj.Key, err)
			}

			if isState {
				states[obj.Namespace+"/"+storageKey(revision.Name, revision.Version)] = obj
			}

			return nil
		}); err != nil {
			return nil, nil, fmt.Errorf("list revision metadata matching selector %q: %w", selector, err)
		}
	}

	if filter != "" {
		// A selector may match only one side of a linked pair. Resolve its peer before applying authoritative state labels.
		for key, state := range states {
			if heads[key] != nil {
				continue
			}

			head, linked, err := b.linkedMultipartHeadMetadata(ctx, state)
			if err != nil {
				return nil, nil, fmt.Errorf("resolve head for matching multipart state %q: %w", state.Key, err)
			}

			if linked {
				heads[key] = head
			}
		}
	}

	for key, head := range heads {
		if head.Labels[multipartStateUIDLabel] == "" || states[key] != nil {
			continue
		}

		state, linked, err := b.linkedMultipartStateMetadata(ctx, head)
		if err != nil {
			return nil, nil, fmt.Errorf("resolve multipart state for head %q: %w", head.Key, err)
		}

		if linked {
			states[key] = state
		}
	}

	result := make([]revisionObjects, 0, len(heads))
	for key, head := range heads {
		if state := states[key]; state != nil && linkedMultipartHead(head, state) {
			result = append(result, revisionObjects{helmHead: head, multipartState: state})

			delete(states, key)
		} else {
			result = append(result, revisionObjects{helmHead: head})
		}
	}

	return result, lo.Values(states), nil
}

func (b *kubeStorageBackend) summarizeLogicalObject(ctx context.Context, objects revisionObjects, body *storedObject) (RevisionSummary, error) {
	selected := objects.primary()

	revision, _, err := logicalObjectRevision(objects)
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
	}

	summary := summarizeRevisionBody(revision, body)
	warnCopiedMultipartStub(ctx, summary.Revision)

	return summary, nil
}

func objectRevisions(ctx context.Context, objects []revisionObjects, withAnnotations, strict bool) ([]Revision, error) {
	var revisions []Revision
	for _, objs := range objects {
		obj := objs.primary()

		revision, ok, err := logicalObjectRevision(objs)
		if err != nil {
			if strict || obj.Labels[storageLabelOwner] == multipartOwner {
				return nil, fmt.Errorf("read revision from storage object %q: %w", obj.Key, err)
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

func logicalObjectRevision(objects revisionObjects) (Revision, bool, error) {
	obj := objects.primary()
	if multipartPlaceholderAttempt(obj) != "" {
		return Revision{}, false, nil
	}

	if obj.Labels[storageLabelOwner] != multipartOwner {
		revision, ok, err := revisionFromStoredObject(obj)
		if err != nil {
			return revision, ok, fmt.Errorf("read ordinary revision metadata: %w", err)
		}

		return revision, ok, nil
	}

	revision, isState, err := multipartObjectRevision(obj)
	if objects.multipartState != nil {
		head := objects.helmHead
		if head.deleting && !revision.Deleting {
			revision.Deleting, revision.deletingObject = true, head.Key
		}

		revision.HeadStatus = head.Labels[storageLabelStatus]
	}

	if err != nil {
		return revision, isState, fmt.Errorf("read multipart revision metadata: %w", err)
	}

	return revision, isState, nil
}

func summarizeRevisionBody(revision Revision, body *storedObject) RevisionSummary {
	if revision.Deleting {
		return RevisionSummary{Revision: revision, DecodeErr: deletingRevisionError(revision)}
	}

	if revision.Multipart {
		summary, err := decodeMultipartSummary(body)

		return RevisionSummary{Revision: revision, Summary: summary, DecodeErr: err}
	}

	var diagnostic helmHeadDiagnostic
	if err := decodeReleaseBody(body.Body, &diagnostic); err != nil {
		return RevisionSummary{Revision: revision, DecodeErr: fmt.Errorf("%w: inspect release head %q: %w", ErrReleaseUndecodable, body.Key, err)}
	}

	revision, err := classifyMultipartHead(&diagnostic, body, revision)
	if err != nil {
		return RevisionSummary{Revision: revision, DecodeErr: err}
	}

	summary, err := storedSummary(body, &diagnostic)

	return RevisionSummary{Revision: revision, Summary: summary, DecodeErr: err}
}

func decodeMultipartSummary(body *storedObject) (*ReleaseSummary, error) {
	state, err := decodeMultipartState(body)
	if err != nil {
		return nil, fmt.Errorf("read state for multipart summary: %w", err)
	}

	return &ReleaseSummary{
		Annotations: maps.Clone(body.Annotations),
		Chart:       state.ChartSummary,
		DeployedAt:  state.Info.LastDeployed,
	}, nil
}

func linkedMultipartHead(head, state *storedObject) bool {
	name, version := state.Labels[storageLabelName], state.Labels[storageLabelVersion]

	return state.UID != "" && head.Labels[multipartStateUIDLabel] == state.UID && head.Namespace == state.Namespace &&
		head.Labels[storageLabelOwner] == storageOwner && head.Labels[storageLabelName] == name && head.Labels[storageLabelVersion] == version &&
		head.Key == "sh.helm.release.v1."+name+".v"+version
}

func multipartListSelectors(name, filter string) (string, string, error) {
	helmSelector, nelmSelector := "owner=helm", "owner=nelm,"+multipartRoleLabel+"!=part"
	if name != "" {
		if problems := validation.IsValidLabelValue(name); len(problems) > 0 {
			return "", "", fmt.Errorf("invalid release name %q: %v", name, problems)
		}

		helmSelector += ",name=" + name
		nelmSelector += ",name=" + name
	}

	if filter != "" {
		helmSelector += "," + filter
		nelmSelector += "," + filter
	}

	return helmSelector, nelmSelector, nil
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
		revision.Deleting = obj.deleting

		return revision, true, nil
	}

	if obj.Labels[multipartRoleLabel] == "part" {
		group, generation := obj.Labels[multipartGroupLabel], obj.Labels[multipartGenerationLabel]

		indexStart := strings.LastIndex(obj.Key, ".part-")
		if indexStart >= 0 {
			index, err := strconv.Atoi(obj.Key[indexStart+6:])
			state := &multipartState{Name: name, Revision: version}

			validGroup := lo.Contains(multipartGroups, group)
			if err == nil && index >= 0 && validGroup && len(validation.IsDNS1123Label(generation)) == 0 && obj.Key == multipartPartName(state, group, generation, index) {
				return revision, false, nil
			}
		}
	}

	return Revision{}, false, fmt.Errorf("unrecognized multipart object %q; preserving its data", obj.Key)
}
