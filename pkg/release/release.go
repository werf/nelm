package release

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"hash/fnv"
	"maps"
	"sort"
	"strings"
	"unicode"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/yaml"

	"github.com/werf/nelm/v2/pkg/common"
	v3chart "github.com/werf/nelm/v2/pkg/helm/intern/chart/v3"
	v2release "github.com/werf/nelm/v2/pkg/helm/intern/release/v2"
	v2releaseutil "github.com/werf/nelm/v2/pkg/helm/intern/release/v2/util"
	chart "github.com/werf/nelm/v2/pkg/helm/pkg/chart"
	chartcommon "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common"
	helmchart "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
	chartv2util "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2/util"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	releaseutil "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1/util"
	"github.com/werf/nelm/v2/pkg/resource"
	"github.com/werf/nelm/v2/pkg/resource/spec"
	"github.com/werf/nelm/v2/pkg/util"
)

const (
	ReleaseOutdatedReasonNone                     ReleaseOutdatedReason = ""
	ReleaseOutdatedReasonNoPreviousRelease        ReleaseOutdatedReason = "there is no previously deployed release"
	ReleaseOutdatedReasonReleaseStatusNotDeployed ReleaseOutdatedReason = "the previously deployed release was not successful"
	ReleaseOutdatedReasonNotesChanged             ReleaseOutdatedReason = "the release notes changed"
	ReleaseOutdatedReasonValuesChanged            ReleaseOutdatedReason = "the release values changed"
	ReleaseOutdatedReasonHooksChanged             ReleaseOutdatedReason = "the release hooks changed"
	ReleaseOutdatedReasonManifestsChanged         ReleaseOutdatedReason = "the release manifests changed"
)

var (
	_ RevisionLoader = (*History)(nil)
	_ RevisionLoader = (*ReleaseStorage)(nil)
)

type ReleaseOutdatedReason string

type loadRevisionFunc func(ctx context.Context, revision Revision, opts LoadRevisionOptions) (*RevisionData, error)

// The aliases keep the keyed literals of the Helm releases in NewRelease apart from
// release.Release: wormatter orders the fields of a keyed literal by the bare name of its type
// and takes the order from a type of that name declared in the same file, so these literals get
// the order of Release and the rest of their fields in random order. They are needed until
// wormatter tells qualified type names apart from local ones.
type helmReleaseV1 = helmrelease.Release

// helmReleaseV2 is the same alias for the API version 2 releases.
type helmReleaseV2 = v2release.Release

type RevisionLoader interface {
	LoadRevision(ctx context.Context, revision Revision, opts LoadRevisionOptions) (*RevisionData, error)
}

type ReleaseOptions struct {
	InfoAnnotations map[string]string
	Labels          map[string]string
	Notes           string
}

type IsReleaseUpToDateResult struct {
	Reason   ReleaseOutdatedReason
	UpToDate bool
}

// Release is one revision of a release. A candidate built in memory is held as a whole; a revision
// taken from the history reads its stored groups on first use. Values made by WithStatus share the
// body and the groups read so far, but each keeps its own status. Labels, annotations and resource
// specs returned to the caller are copies; the chart and the configuration are shared and must not
// be modified. Not safe for concurrent use.
type Release struct {
	body   *releaseBody
	status helmreleasecommon.Status
}

// Construct Helm release.
func NewRelease(name, namespace string, revision int, deployType common.DeployType, resources []*spec.ResourceSpec, chrt chart.Accessor, releaseConfig map[string]interface{}, opts ReleaseOptions) (*Release, error) {
	if err := chartv2util.ValidateReleaseName(name); err != nil {
		return nil, fmt.Errorf("release name %q is not valid: %w", name, err)
	}

	var status helmreleasecommon.Status
	switch deployType {
	case common.DeployTypeInitial,
		common.DeployTypeInstall:
		status = helmreleasecommon.StatusPendingInstall
	case common.DeployTypeUpgrade:
		status = helmreleasecommon.StatusPendingUpgrade
	case common.DeployTypeRollback:
		status = helmreleasecommon.StatusPendingRollback
	case common.DeployTypeUninstall:
		status = helmreleasecommon.StatusUninstalling
	default:
		panic("unexpected deploy type")
	}

	sort.SliceStable(resources, func(i, j int) bool {
		return spec.ResourceSpecSortHandler(resources[i], resources[j])
	})

	_, isV3 := chrt.Charter().(*v3chart.Chart)

	var (
		unstoredResources []string
		regularResources  []string
		v1HookResources   []*helmrelease.Hook
		v2HookResources   []*v2release.Hook
	)

	for _, res := range resources {
		switch res.StoreAs {
		case common.StoreAsHook:
			manifest, err := resourceSpecToManifest(name, namespace, revision, res)
			if err != nil {
				return nil, fmt.Errorf("convert resource spec to manifest: %w", err)
			}

			if isV3 {
				hook, err := v2releaseutil.HookManifestToHook(manifest, res.FilePath)
				if err != nil {
					return nil, fmt.Errorf("convert hook manifest to hook: %w", err)
				}

				v2HookResources = append(v2HookResources, hook)
			} else {
				hook, err := releaseutil.HookManifestToHook(manifest, res.FilePath)
				if err != nil {
					return nil, fmt.Errorf("convert hook manifest to hook: %w", err)
				}

				v1HookResources = append(v1HookResources, hook)
			}
		case common.StoreAsRegular:
			manifest, err := resourceSpecToManifest(name, namespace, revision, res)
			if err != nil {
				return nil, fmt.Errorf("convert resource spec to manifest: %w", err)
			}

			regularResources = append(regularResources, manifest)
		case common.StoreAsNone:
			manifest, err := resourceSpecToManifest(name, namespace, revision, res)
			if err != nil {
				return nil, fmt.Errorf("convert resource spec to manifest: %w", err)
			}

			unstoredResources = append(unstoredResources, manifest)
		default:
			panic(fmt.Sprintf("unknown resource store type %q", res.StoreAs))
		}
	}

	opts.Notes = strings.TrimRightFunc(opts.Notes, unicode.IsSpace)

	var releaser helmrel.Releaser
	switch chartObj := chrt.Charter().(type) {
	case *helmchart.Chart:
		releaser = &helmReleaseV1{
			Namespace: namespace,
			Manifest:  strings.Join(regularResources, "\n---\n"),
			Config:    releaseConfig,
			Info: &helmrelease.Info{
				Status:      status,
				Notes:       opts.Notes,
				Annotations: opts.InfoAnnotations,
			},
			Version:          revision,
			Hooks:            v1HookResources,
			UnstoredManifest: strings.Join(unstoredResources, "\n---\n"),
			Name:             name,
			Labels:           opts.Labels,
			Chart:            chartObj,
		}
	case *v3chart.Chart:
		releaser = &helmReleaseV2{
			Version:          revision,
			Namespace:        namespace,
			Config:           releaseConfig,
			UnstoredManifest: strings.Join(unstoredResources, "\n---\n"),
			Labels:           opts.Labels,
			Hooks:            v2HookResources,
			Manifest:         strings.Join(regularResources, "\n---\n"),
			Name:             name,
			Chart:            chartObj,
			Info: &v2release.Info{
				Status:      status,
				Notes:       opts.Notes,
				Annotations: opts.InfoAnnotations,
			},
		}
	default:
		return nil, fmt.Errorf("unexpected chart type: %T", chrt.Charter())
	}

	acc, err := helmrel.NewAccessor(releaser)
	if err != nil {
		return nil, fmt.Errorf("wrap release: %w", err)
	}

	return newReleaseFromAccessor(acc), nil
}

// NewReleaseFromRevision returns a stored revision without reading its body. The revision is a
// concrete row of the history metadata: its number and labels are known at once, and the latest
// revision is selected by the caller before.
func NewReleaseFromRevision(ctx context.Context, revision Revision, loader RevisionLoader) *Release {
	if revision.Version <= 0 {
		panic(fmt.Sprintf("revision of release %q in namespace %q has no version: select a concrete revision", revision.Name, revision.Namespace))
	}

	return &Release{
		body: &releaseBody{
			loader:   loader,
			revision: revision,
		},
		status: helmreleasecommon.Status(revision.Status),
	}
}

func newReleaseFromAccessor(acc helmrel.Accessor) *Release {
	return &Release{
		body: &releaseBody{
			full:     acc,
			revision: NewRevisionFromAccessor(acc),
		},
		status: helmreleasecommon.Status(acc.Status()),
	}
}

// Annotations returns a copy of the annotations of the release. A revision that was not read yet
// takes them from the history metadata when they are there; a release stored by Helm keeps them
// only in its body, which is read then.
func (r *Release) Annotations(ctx context.Context) (map[string]string, error) {
	if r.body.data == nil && r.body.revision.Annotations != nil {
		return maps.Clone(r.body.revision.Annotations), nil
	}

	acc, err := r.accessor(ctx, LoadRevisionOptions{})
	if err != nil {
		return nil, fmt.Errorf("get release annotations: %w", err)
	}

	return maps.Clone(acc.Annotations()), nil
}

// Chart returns the chart saved in the release, reading the archive group of a stored revision if
// needed. The chart is shared by the values of the release and must not be modified.
func (r *Release) Chart(ctx context.Context) (chart.Accessor, error) {
	acc, err := r.accessor(ctx, LoadRevisionOptions{Archive: true})
	if err != nil {
		return nil, fmt.Errorf("get release chart: %w", err)
	}

	accessor, err := chart.NewAccessor(acc.Chart())
	if err != nil {
		return nil, fmt.Errorf("access release chart: %w", err)
	}

	return accessor, nil
}

// ChartPatches returns the patches of the patches.yaml of the root chart saved in the release, or
// the zero value without the file. Reading them never needs the archive group.
func (r *Release) ChartPatches(ctx context.Context) (spec.Patches, error) {
	saved, chartScope := []byte(nil), ""

	if r.body.loader == nil {
		acc, err := chart.NewAccessor(r.body.full.Chart())
		if err != nil {
			return spec.Patches{}, fmt.Errorf("access release chart: %w", err)
		}

		switch chrt := acc.Charter().(type) {
		case *helmchart.Chart:
			if chrt == nil {
				return spec.Patches{}, nil
			}

			if chrt.Metadata != nil {
				chartScope = acc.Name()
			}
		case *v3chart.Chart:
			if chrt == nil {
				return spec.Patches{}, nil
			}

			if chrt.Metadata != nil {
				chartScope = acc.Name()
			}
		}

		if file, found := lo.Find(acc.Files(), func(file *chartcommon.File) bool { return file != nil && file.Name == "patches.yaml" }); found {
			saved = file.Data
		}
	} else {
		data, err := r.data(ctx, LoadRevisionOptions{Resources: true}, r.loadRevision)
		if err != nil {
			return spec.Patches{}, fmt.Errorf("get release chart patches: read release groups: %w", err)
		}

		if data.Resources != nil {
			saved = data.Resources.Patches
		}

		if data.Chart != nil {
			chartScope = data.Chart.Name
		}
	}

	if saved == nil {
		return spec.Patches{}, nil
	}

	patches, err := spec.ParseChartPatchesData(ctx, saved, chartScope)
	if err != nil {
		return spec.Patches{}, fmt.Errorf("parse release chart patches: %w", err)
	}

	return patches, nil
}

// Config returns the configuration saved in the release, reading the resources group of a stored
// revision if needed. The map is shared by the values of the release and must not be modified.
func (r *Release) Config(ctx context.Context) (map[string]any, error) {
	acc, err := r.accessor(ctx, LoadRevisionOptions{Resources: true})
	if err != nil {
		return nil, fmt.Errorf("get release config: %w", err)
	}

	return acc.Config(), nil
}

// Labels returns a copy of the storage labels of the revision as they were read with its metadata,
// without reading the storage: the labels of the history snapshot the revision was selected from,
// or those the release was built with. Labels written after the snapshot are seen by the next one.
func (r *Release) Labels(_ context.Context) (map[string]string, error) {
	return maps.Clone(r.body.revision.Labels), nil
}

// LoadFull reads the groups of a stored revision that were not read yet, so the whole revision is
// held in memory, in every value sharing the body. A revision held in memory is already whole.
func (r *Release) LoadFull(ctx context.Context) error {
	if r.body.loader == nil {
		return nil
	}

	if _, err := r.data(ctx, LoadRevisionOptions{Archive: true, Resources: true}, r.loadRevision); err != nil {
		return fmt.Errorf("load revision groups: %w", err)
	}

	if _, err := r.loadedRelease(); err != nil {
		return fmt.Errorf("get release %q revision %d: %w", r.Name(), r.Version(), err)
	}

	return nil
}

// LoadHead reads the head of a stored revision, which makes it identifiable and readable, without
// reading its groups. A revision held in memory is already whole.
func (r *Release) LoadHead(ctx context.Context) error {
	if r.body.loader == nil {
		return nil
	}

	if _, err := r.data(ctx, LoadRevisionOptions{}, r.loadRevision); err != nil {
		return fmt.Errorf("load revision head: %w", err)
	}

	return nil
}

func (r *Release) MarshalJSON() ([]byte, error) {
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

func (r *Release) Name() string {
	return r.body.revision.Name
}

func (r *Release) Namespace() string {
	return r.body.revision.Namespace
}

// Notes returns the release notes, reading the resources group of a stored revision if needed.
func (r *Release) Notes(ctx context.Context) (string, error) {
	acc, err := r.accessor(ctx, LoadRevisionOptions{Resources: true})
	if err != nil {
		return "", fmt.Errorf("get release notes: %w", err)
	}

	return acc.Notes(), nil
}

// ResourceSpecs converts the resources of the release to resource specs. The specs are new objects
// that do not change the release.
func (r *Release) ResourceSpecs(ctx context.Context) ([]*spec.ResourceSpec, error) {
	acc, err := r.accessor(ctx, LoadRevisionOptions{Resources: true})
	if err != nil {
		return nil, fmt.Errorf("get release resources: %w", err)
	}

	specs, err := releaseToResourceSpecs(ctx, acc, r.Namespace())
	if err != nil {
		return nil, fmt.Errorf("convert resources of revision %d: %w", r.Version(), err)
	}

	return specs, nil
}

// Revision is the storage metadata of the revision with the status of this value, read without the
// storage. The maps of the result are copies.
func (r *Release) Revision() Revision {
	body := r.body
	revision := body.revision

	if body.loader != nil && body.data != nil {
		// A release stored by Helm keeps its annotations only in its body.
		revision.Annotations = nil
		if annotations := body.data.Revision.Annotations; annotations[storageAnnotationReleaseVersion] == storageAnnotationReleaseVersionV1 {
			revision.Annotations = annotations
		}
	}

	revision.Annotations = maps.Clone(revision.Annotations)
	revision.Labels = maps.Clone(revision.Labels)
	revision.Status = r.Status().String()

	return revision
}

// Status is the status of this value or, until one is known, the stored one.
func (r *Release) Status() helmreleasecommon.Status {
	if r.status == "" && r.body.data != nil {
		return helmreleasecommon.Status(r.body.data.Revision.Status)
	}

	return r.status
}

func (r *Release) UnmarshalJSON(data []byte) error {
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

	*r = *newReleaseFromAccessor(acc)

	return nil
}

func (r *Release) Version() int {
	return r.body.revision.Version
}

// WithStatus returns a view of the same revision with its own status. The body and the groups read
// so far are shared with the original value.
func (r *Release) WithStatus(ctx context.Context, status helmreleasecommon.Status) *Release {
	return &Release{
		body:   r.body,
		status: status,
	}
}

// accessor returns the release with at least the requested groups, reading the groups of a stored
// revision that were not read yet. The result must not be modified.
func (r *Release) accessor(ctx context.Context, opts LoadRevisionOptions) (helmrel.Accessor, error) {
	return r.accessorWith(ctx, opts, r.loadRevision)
}

func (r *Release) accessorWith(ctx context.Context, opts LoadRevisionOptions, load loadRevisionFunc) (helmrel.Accessor, error) {
	if r.body.loader == nil {
		return r.body.full, nil
	}

	data, err := r.data(ctx, opts, load)
	if err != nil {
		return nil, fmt.Errorf("read release groups: %w", err)
	}

	if r.body.full != nil {
		return r.body.full, nil
	}

	acc, err := helmrel.NewAccessor(revisionDataRelease(data))
	if err != nil {
		return nil, fmt.Errorf("wrap release revision %d of release %q: %w", r.Version(), r.Name(), err)
	}

	return acc, nil
}

func (r *Release) data(ctx context.Context, opts LoadRevisionOptions, load loadRevisionFunc) (*RevisionData, error) {
	body := r.body

	if body.data == nil {
		data, err := load(ctx, body.revision, opts)
		if err != nil {
			return nil, fmt.Errorf("load revision %d of release %q: %w", body.revision.Version, body.revision.Name, err)
		}

		want, got := body.revision, data.Revision
		if got.Name != want.Name || got.Namespace != want.Namespace || got.Version != want.Version {
			return nil, fmt.Errorf("%w: loaded revision %d of release %q (namespace: %q) instead of revision %d of release %q (namespace: %q)", ErrReleaseUndecodable, got.Version, got.Name, got.Namespace, want.Version, want.Name, want.Namespace)
		}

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

// fullAccessor returns a copy of the whole release with the status of this value, reading the groups
// that were not read yet through load.
func (r *Release) fullAccessor(ctx context.Context, load loadRevisionFunc) (helmrel.Accessor, error) {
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

func (r *Release) loadRevision(ctx context.Context, revision Revision, opts LoadRevisionOptions) (*RevisionData, error) {
	data, err := r.body.loader.LoadRevision(ctx, revision, opts)
	if err != nil {
		return nil, fmt.Errorf("read stored revision: %w", err)
	}

	return data, nil
}

// loadedRelease returns the whole release of the body, which must be held in memory as a whole.
// It does not read the storage.
func (r *Release) loadedRelease() (helmrel.Accessor, error) {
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

type releaseBody struct {
	// data holds the groups read so far from the storage. It is nil until the first read and for
	// a release held in memory.
	data *RevisionData
	// full is the whole release: given on construction or assembled by LoadFull.
	full helmrel.Accessor
	// loader is nil for a release held in memory as a whole.
	loader   RevisionLoader
	revision Revision
}

type versionedReleaseEnvelope struct {
	Version string          `json:"version"`
	Release json.RawMessage `json:"release"`
}

// Check if the new Release is up-to-date compared to the old Release. It doesn't check any
// resources of the release in the cluster, just compares Release objects. Manifests of resources
// that don't trigger releases are not compared. The resources group of a deployed previous
// release is read if it was not read yet.
func IsReleaseUpToDate(ctx context.Context, prevRel, newRel *Release) (IsReleaseUpToDateResult, error) {
	if prevRel == nil {
		return IsReleaseUpToDateResult{Reason: ReleaseOutdatedReasonNoPreviousRelease}, nil
	}

	cmpOpts := cmp.Options{
		cmpopts.EquateEmpty(),
	}

	if prevRel.Status() != helmreleasecommon.StatusDeployed {
		return IsReleaseUpToDateResult{Reason: ReleaseOutdatedReasonReleaseStatusNotDeployed}, nil
	}

	oldRel, err := prevRel.accessor(ctx, LoadRevisionOptions{Resources: true})
	if err != nil {
		return IsReleaseUpToDateResult{}, fmt.Errorf("get previous release resources: %w", err)
	}

	newResources, err := newRel.accessor(ctx, LoadRevisionOptions{Resources: true})
	if err != nil {
		return IsReleaseUpToDateResult{}, fmt.Errorf("get new release resources: %w", err)
	}

	if oldRel.Notes() != newResources.Notes() {
		return IsReleaseUpToDateResult{Reason: ReleaseOutdatedReasonNotesChanged}, nil
	}

	oldConfig, err := jsonRoundTripConfig(oldRel.Config())
	if err != nil {
		return IsReleaseUpToDateResult{}, fmt.Errorf("normalize old release values: %w", err)
	}

	newConfig, err := jsonRoundTripConfig(newResources.Config())
	if err != nil {
		return IsReleaseUpToDateResult{}, fmt.Errorf("normalize new release values: %w", err)
	}

	if !cmp.Equal(oldConfig, newConfig, cmpOpts) {
		return IsReleaseUpToDateResult{Reason: ReleaseOutdatedReasonValuesChanged}, nil
	}

	oldHookResourcesHash := fnv.New32a()
	for _, oldHook := range oldRel.Hooks() {
		hookAcc, err := helmrel.NewHookAccessor(oldHook)
		if err != nil {
			return IsReleaseUpToDateResult{}, fmt.Errorf("get old hook accessor: %w", err)
		}

		obj, _, err := scheme.Codecs.UniversalDecoder().Decode([]byte(hookAcc.Manifest()), nil, &unstructured.Unstructured{})
		if err != nil {
			return IsReleaseUpToDateResult{}, fmt.Errorf("decode old hook: %w", err)
		}

		if !resource.TriggersRelease(obj.(*unstructured.Unstructured).GetAnnotations()) {
			continue
		}

		unstruct := cleanUnstruct(obj.(*unstructured.Unstructured))

		if err := writeUnstructHash(unstruct, oldHookResourcesHash); err != nil {
			return IsReleaseUpToDateResult{}, fmt.Errorf("write old hook hash: %w", err)
		}
	}

	newHookResourcesHash := fnv.New32a()
	for _, newHook := range newResources.Hooks() {
		hookAcc, err := helmrel.NewHookAccessor(newHook)
		if err != nil {
			return IsReleaseUpToDateResult{}, fmt.Errorf("get new hook accessor: %w", err)
		}

		obj, _, err := scheme.Codecs.UniversalDecoder().Decode([]byte(hookAcc.Manifest()), nil, &unstructured.Unstructured{})
		if err != nil {
			return IsReleaseUpToDateResult{}, fmt.Errorf("decode new hook: %w", err)
		}

		if !resource.TriggersRelease(obj.(*unstructured.Unstructured).GetAnnotations()) {
			continue
		}

		unstruct := cleanUnstruct(obj.(*unstructured.Unstructured))

		if err := writeUnstructHash(unstruct, newHookResourcesHash); err != nil {
			return IsReleaseUpToDateResult{}, fmt.Errorf("write new hook hash: %w", err)
		}
	}

	if oldHookResourcesHash.Sum32() != newHookResourcesHash.Sum32() {
		return IsReleaseUpToDateResult{Reason: ReleaseOutdatedReasonHooksChanged}, nil
	}

	oldRelManifests := util.SplitManifests(oldRel.Manifest())

	oldRegularResourcesHash := fnv.New32a()
	for _, manifest := range oldRelManifests {
		obj, _, err := scheme.Codecs.UniversalDecoder().Decode([]byte(manifest), nil, &unstructured.Unstructured{})
		if err != nil {
			return IsReleaseUpToDateResult{}, fmt.Errorf("decode old regular resource: %w", err)
		}

		if !resource.TriggersRelease(obj.(*unstructured.Unstructured).GetAnnotations()) {
			continue
		}

		unstruct := cleanUnstruct(obj.(*unstructured.Unstructured))

		if err := writeUnstructHash(unstruct, oldRegularResourcesHash); err != nil {
			return IsReleaseUpToDateResult{}, fmt.Errorf("write old regular resource hash: %w", err)
		}
	}

	newRelManifests := util.SplitManifests(newResources.Manifest())

	newRegularResourcesHash := fnv.New32a()
	for _, manifest := range newRelManifests {
		obj, _, err := scheme.Codecs.UniversalDecoder().Decode([]byte(manifest), nil, &unstructured.Unstructured{})
		if err != nil {
			return IsReleaseUpToDateResult{}, fmt.Errorf("decode new regular resource: %w", err)
		}

		if !resource.TriggersRelease(obj.(*unstructured.Unstructured).GetAnnotations()) {
			continue
		}

		unstruct := cleanUnstruct(obj.(*unstructured.Unstructured))

		if err := writeUnstructHash(unstruct, newRegularResourcesHash); err != nil {
			return IsReleaseUpToDateResult{}, fmt.Errorf("write new regular resource hash: %w", err)
		}
	}

	if oldRegularResourcesHash.Sum32() != newRegularResourcesHash.Sum32() {
		return IsReleaseUpToDateResult{Reason: ReleaseOutdatedReasonManifestsChanged}, nil
	}

	return IsReleaseUpToDateResult{UpToDate: true}, nil
}

func cleanUnstruct(unstruct *unstructured.Unstructured) *unstructured.Unstructured {
	cleaned := spec.CleanUnstruct(unstruct, spec.CleanUnstructOptions{
		CleanManagedFields:      true,
		CleanReleaseAnnosLabels: true,
		CleanRuntimeData:        true,
		CleanWerfIoRuntimeAnnos: true,
	})

	// Empty or null annotations and labels must compare equal to absent ones: resources rebuilt from
	// a stored release (e.g. on rollback) get empty maps instead of none, and cleaning above can empty them too.
	for _, field := range []string{"annotations", "labels"} {
		value, found, err := unstructured.NestedFieldNoCopy(cleaned.Object, "metadata", field)
		if err != nil || !found {
			continue
		}

		if m, isMap := value.(map[string]interface{}); value == nil || isMap && len(m) == 0 {
			unstructured.RemoveNestedField(cleaned.Object, "metadata", field)
		}
	}

	return cleaned
}

// Values of a stored release are decoded from JSON (numbers become float64), while fresh values keep
// the types they were parsed with (e.g. int64 from set values). Round-trip both through JSON so that only
// changes that survive storage are detected.
func jsonRoundTripConfig(config map[string]any) (map[string]any, error) {
	data, err := json.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("marshal values: %w", err)
	}

	var result map[string]any
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, fmt.Errorf("unmarshal values: %w", err)
	}

	return result, nil
}

// Constructs ResourceSpecs from a Release object.
func releaseToResourceSpecs(ctx context.Context, rel helmrel.Accessor, releaseNamespace string) ([]*spec.ResourceSpec, error) {
	var resources []*spec.ResourceSpec
	for _, manifest := range util.SplitManifests(rel.UnstoredManifest()) {
		if res, err := spec.NewResourceSpecFromManifest(ctx, manifest, releaseNamespace, spec.ResourceSpecOptions{
			StoreAs:                         common.StoreAsNone,
			DropInvalidAnnotationsAndLabels: true,
		}); err != nil {
			return nil, fmt.Errorf("construct resource spec from unstored manifest: %w", err)
		} else {
			resources = append(resources, res)
		}
	}

	for _, manifest := range util.SplitManifests(rel.Manifest()) {
		if res, err := spec.NewResourceSpecFromManifest(ctx, manifest, releaseNamespace, spec.ResourceSpecOptions{
			StoreAs:                         common.StoreAsRegular,
			DropInvalidAnnotationsAndLabels: true,
		}); err != nil {
			return nil, fmt.Errorf("construct resource spec from regular manifest: %w", err)
		} else {
			resources = append(resources, res)
		}
	}

	for _, hook := range rel.Hooks() {
		hookAcc, err := helmrel.NewHookAccessor(hook)
		if err != nil {
			return nil, fmt.Errorf("get hook accessor: %w", err)
		}

		if res, err := spec.NewResourceSpecFromManifest(ctx, hookAcc.Manifest(), releaseNamespace, spec.ResourceSpecOptions{
			StoreAs:                         common.StoreAsHook,
			DropInvalidAnnotationsAndLabels: true,
		}); err != nil {
			return nil, fmt.Errorf("construct resource spec from hook manifest: %w", err)
		} else {
			resources = append(resources, res)
		}
	}

	return resources, nil
}

func resourceSpecToManifest(name, namespace string, revision int, res *spec.ResourceSpec) (string, error) {
	manifestByte, err := yaml.Marshal(res.Unstruct.UnstructuredContent())
	if err != nil {
		return "", fmt.Errorf("marshal resource %q for release %q (namespace: %q, revision: %d): %w", res.IDHuman(), name, namespace, revision, err)
	}

	var manifest string
	if res.FilePath != "" {
		manifest = fmt.Sprintf("# Source: %s\n%s", res.FilePath, string(manifestByte))
	} else {
		manifest = string(manifestByte)
	}

	return manifest, nil
}

func writeUnstructHash(unstruct *unstructured.Unstructured, hash hash.Hash32) error {
	if b, err := unstruct.MarshalJSON(); err != nil {
		return fmt.Errorf("unmarshal resource: %w", err)
	} else {
		hash.Write(b)
	}

	return nil
}
