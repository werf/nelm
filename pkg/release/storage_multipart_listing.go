package release

import (
	"context"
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

var multipartPartKeyPattern = regexp.MustCompile(`^nelm\.release\.v1\..+\.v[1-9][0-9]*\.(resources|config|defaults|archive)\.part-(0|[1-9][0-9]*)$`)

func (s *ReleaseStorage) latestKubeRevisions(ctx context.Context, b *kubeStorageBackend, opts LatestRevisionsOptions) ([]Revision, error) {
	selector, err := labels.Parse(opts.LabelSelector)
	if err != nil {
		return nil, fmt.Errorf("parse release label selector: %w", err)
	}

	heads, err := b.listHelmHeads(ctx, s.namespace, "", selector.String())
	if err != nil {
		return nil, fmt.Errorf("list release objects matching label selector: %w", err)
	}

	latest := map[string]Revision{}
	for _, head := range heads {
		revision, ok, err := revisionFromHead(head)
		if err != nil {
			if multipartMarked(head) {
				return nil, fmt.Errorf("read multipart revision from %q: %w", head.Key, err)
			}

			log.Default.Error(ctx, "Skipped storage object: %s", err)

			continue
		}

		if !ok {
			continue
		}

		key := revision.Namespace + "/" + revision.Name
		if current, found := latest[key]; found && current.Version >= revision.Version {
			continue
		}

		if opts.SkipAnnotations {
			revision.Annotations = nil
		}

		latest[key] = revision
	}

	revisions := lo.Values(latest)
	sort.Slice(revisions, func(i, j int) bool {
		if revisions[i].Namespace != revisions[j].Namespace {
			return revisions[i].Namespace < revisions[j].Namespace
		}

		return revisions[i].Name < revisions[j].Name
	})

	return revisions, nil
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
			latest[candidateID] = b.summarizeHeadBody(ctx, candidateRevision, candidate)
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

	return result, nil
}

func (b *kubeStorageBackend) listLimitedRevisionSummaries(ctx context.Context, namespace, name string, limit int) ([]RevisionSummary, error) {
	heads, err := b.listHelmHeads(ctx, namespace, name, "")
	if err != nil {
		return nil, fmt.Errorf("list objects for release history: %w", err)
	}

	byVersion := make(map[int]*storedObject, len(heads))
	for _, head := range heads {
		revision, ok, err := revisionFromHead(head)
		if err != nil {
			if multipartMarked(head) {
				return nil, fmt.Errorf("read multipart revision from %q: %w", head.Key, err)
			}

			log.Default.Error(ctx, "Skipped storage object: %s", err)

			continue
		}

		if ok {
			byVersion[revision.Version] = head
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

	selected := make(map[string]*storedObject, len(versions))

	var bodyVersions []int

	for _, version := range versions {
		head := byVersion[version]
		if head.deleting {
			summary, err := b.summarizeHead(ctx, head, nil)
			if err != nil {
				return nil, fmt.Errorf("summarize deleting revision %d: %w", version, err)
			}

			result = append(result, summary)

			continue
		}

		selected[head.Key] = head

		bodyVersions = append(bodyVersions, version)
	}

	if len(bodyVersions) == 0 {
		return result, nil
	}

	selector, err := kubeStorageSelector(storageOwner, name, bodyVersions)
	if err != nil {
		return nil, fmt.Errorf("build selector for revision summaries: %w", err)
	}

	if err := b.listBodies(ctx, namespace, selector, func(body *storedObject) error {
		head, found := selected[body.Key]
		if !found {
			return nil
		}

		summary, err := b.summarizeHead(ctx, head, body)
		if err != nil {
			return fmt.Errorf("summarize selected release object %q: %w", body.Key, err)
		}

		result = append(result, summary)

		return nil
	}); err != nil {
		return nil, fmt.Errorf("list bodies for selected revisions: %w", err)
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
		result = append(result, b.summarizeHeadBody(ctx, revision, obj))
	}); err != nil {
		return nil, fmt.Errorf("list summary candidates for release %q: %w", name, err)
	}

	sort.Slice(result, func(i, j int) bool { return result[i].Revision.Version < result[j].Revision.Version })

	return result, nil
}

func (b *kubeStorageBackend) listSummaryCandidates(ctx context.Context, namespace, name, filter string, visit func(Revision, *storedObject)) error {
	selector, err := headListSelector(name, filter)
	if err != nil {
		return fmt.Errorf("build selector for revision summaries: %w", err)
	}

	if err := b.listBodies(ctx, namespace, selector, func(head *storedObject) error {
		revision, ok, err := revisionFromHead(head)
		if err != nil {
			if multipartMarked(head) {
				return fmt.Errorf("read multipart summary candidate %q: %w", head.Key, err)
			}

			log.Default.Error(ctx, "Skipped storage object: %s", err)

			return nil
		}

		if ok {
			visit(revision, head)
		}

		return nil
	}); err != nil {
		return fmt.Errorf("list Helm heads for revision summaries: %w", err)
	}

	return nil
}

// listHelmHeads returns the metadata of Helm heads. Multipart parts are not listed.
func (b *kubeStorageBackend) listHelmHeads(ctx context.Context, namespace, name, filter string) ([]*storedObject, error) {
	selector, err := headListSelector(name, filter)
	if err != nil {
		return nil, fmt.Errorf("build selector for revision metadata: %w", err)
	}

	var heads []*storedObject
	if err := b.listMetadataPages(ctx, namespace, selector, func(obj *storedObject) error {
		heads = append(heads, obj)

		return nil
	}); err != nil {
		return nil, fmt.Errorf("list revision metadata matching selector %q: %w", selector, err)
	}

	return heads, nil
}

// summarizeHead reads the body of the head unless it is given.
func (b *kubeStorageBackend) summarizeHead(ctx context.Context, head, body *storedObject) (RevisionSummary, error) {
	revision, _, err := revisionFromHead(head)
	if err != nil {
		return RevisionSummary{Revision: revision, DecodeErr: err}, nil
	}

	if revision.Deleting {
		return RevisionSummary{Revision: revision, DecodeErr: deletingRevisionError(revision)}, nil
	}

	if body == nil {
		body, err = b.get(ctx, head.Namespace, head.Key)
		if err != nil {
			return RevisionSummary{}, fmt.Errorf("read release %s/%s revision %d from storage object %q: %w", revision.Namespace, revision.Name, revision.Version, head.Key, err)
		}
	}

	if (head.UID != "" && body.UID != "" && head.UID != body.UID) ||
		(head.ResourceVersion != "" && body.ResourceVersion != "" && head.ResourceVersion != body.ResourceVersion) {
		err := fmt.Errorf("storage object %q for release %s/%s revision %d changed since its metadata was read; retry reading", head.Key, revision.Namespace, revision.Name, revision.Version)

		return RevisionSummary{Revision: revision, DecodeErr: err}, nil
	}

	if body.deleting {
		revision.Deleting, revision.deletingObject = true, body.Key
	}

	return b.summarizeHeadBody(ctx, revision, body), nil
}

func (b *kubeStorageBackend) summarizeHeadBody(ctx context.Context, revision Revision, body *storedObject) RevisionSummary {
	if revision.Deleting {
		return RevisionSummary{Revision: revision, DecodeErr: deletingRevisionError(revision)}
	}

	var diagnostic helmHeadDiagnostic
	if err := decodeReleaseBody(body.Body, &diagnostic); err != nil {
		return RevisionSummary{Revision: revision, DecodeErr: fmt.Errorf("%w: inspect release head %q: %w", ErrReleaseUndecodable, body.Key, err)}
	}

	state, err := b.headPayload(ctx, body, revision, bool(diagnostic.MultipartManifest))
	if err != nil {
		return RevisionSummary{Revision: revision, DecodeErr: err}
	}

	revision.Multipart = state != nil
	if state != nil {
		summary := &ReleaseSummary{
			Annotations: maps.Clone(body.Annotations),
			Chart:       copyMultipartChartSummary(state.ChartSummary),
			DeployedAt:  state.Info.LastDeployed,
		}

		return RevisionSummary{Revision: revision, Summary: summary}
	}

	summary, err := storedSummary(body, &diagnostic)

	return RevisionSummary{Revision: revision, Summary: summary, DecodeErr: err}
}

// objectRevisions skips malformed ordinary heads unless strict. Errors of heads with multipart
// markers are always returned, so that an unreadable multipart revision never yields its number.
func objectRevisions(ctx context.Context, heads []*storedObject, withAnnotations, strict bool) ([]Revision, error) {
	var revisions []Revision
	for _, head := range heads {
		revision, ok, err := revisionFromHead(head)
		if err != nil {
			if strict || multipartMarked(head) {
				return nil, fmt.Errorf("read revision from storage object %q: %w", head.Key, err)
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

// revisionFromHead reads revision metadata of a Helm head without its body. Multipart is only
// a hint from the role label, since Helm copies labels to ordinary revisions.
func revisionFromHead(head *storedObject) (Revision, bool, error) {
	if _, placeholder := head.Labels[multipartPlaceholderLabel]; placeholder {
		if multipartPlaceholderAttempt(head) == "" {
			return Revision{}, false, fmt.Errorf("%w: malformed multipart reservation on %q", ErrReleaseUndecodable, head.Key)
		}

		return Revision{}, false, nil
	}

	revision, ok, err := revisionFromStoredObject(head)
	if err != nil {
		return revision, ok, fmt.Errorf("read revision metadata: %w", err)
	}

	if !ok {
		return revision, false, nil
	}

	switch role := head.Labels[multipartRoleLabel]; role {
	case "":
	case multipartHeadRole:
		revision.Multipart = true
	default:
		return revision, false, fmt.Errorf("%w: release head %q has unexpected storage role %q", ErrReleaseUndecodable, head.Key, role)
	}

	return revision, true, nil
}

func multipartMarked(head *storedObject) bool {
	_, reserved := head.Labels[multipartPlaceholderLabel]

	return reserved || head.Labels[multipartRoleLabel] != ""
}

func headListSelector(name, filter string) (string, error) {
	selector := storageLabelOwner + "=" + storageOwner
	if name != "" {
		if problems := validation.IsValidLabelValue(name); len(problems) > 0 {
			return "", fmt.Errorf("invalid release name %q: %v", name, problems)
		}

		selector += "," + storageLabelName + "=" + name
	}

	if filter != "" {
		selector += "," + filter
	}

	return selector, nil
}

// multipartPartRevision validates the identity of a multipart part. Any other Nelm-owned object,
// including a state object of the unsupported format, is rejected.
func multipartPartRevision(obj *storedObject) (Revision, error) {
	if obj.Labels[storageLabelOwner] != multipartOwner || obj.Labels[multipartRoleLabel] != "part" || !multipartPartKeyPattern.MatchString(obj.Key) {
		return Revision{}, fmt.Errorf("%w: unrecognized multipart object %q; preserving its data", ErrReleaseUndecodable, obj.Key)
	}

	name := obj.Labels[storageLabelName]

	version, err := strconv.Atoi(obj.Labels[storageLabelVersion])
	if err != nil || name == "" || version <= 0 || obj.Labels[storageLabelVersion] != strconv.Itoa(version) {
		return Revision{}, fmt.Errorf("%w: invalid multipart object identity %q", ErrReleaseUndecodable, obj.Key)
	}

	group := obj.Labels[multipartGroupLabel]
	state := &multipartState{Name: name, Revision: version}

	indexStart := strings.LastIndex(obj.Key, ".part-")

	index, err := strconv.Atoi(obj.Key[indexStart+len(".part-"):])
	if err != nil || !lo.Contains(multipartGroups, group) || obj.Key != multipartPartName(state, group, index) {
		return Revision{}, fmt.Errorf("%w: unrecognized multipart object %q; preserving its data", ErrReleaseUndecodable, obj.Key)
	}

	return Revision{
		Name:        name,
		Namespace:   obj.Namespace,
		Version:     version,
		Status:      obj.Labels[storageLabelStatus],
		Annotations: maps.Clone(obj.Annotations),
		Multipart:   true,
		Deleting:    obj.deleting,
	}, nil
}
