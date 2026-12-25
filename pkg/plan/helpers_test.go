package plan

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"sort"
	"testing"
	"time"

	"github.com/dominikbraun/graph"
	"github.com/samber/lo"
	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	"github.com/werf/nelm/v2/pkg/common"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/kube"
	"github.com/werf/nelm/v2/pkg/legacy/progrep"
	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource"
	"github.com/werf/nelm/v2/pkg/resource/spec"
	"github.com/werf/nelm/v2/pkg/test"
)

var (
	_ meta.RESTMapper      = (*blockingRESTMapper)(nil)
	_ kube.ClientFactorier = (*analysisLifecycleClientFactory)(nil)
	_ kube.KubeClienter    = (*analysisLifecycleKubeClient)(nil)

	gvkConfigMap  = schema.GroupVersionKind{Group: "", Version: "v1", Kind: "ConfigMap"}
	gvkService    = schema.GroupVersionKind{Group: "", Version: "v1", Kind: "Service"}
	gvkDeployment = schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "Deployment"}
	gvkNamespace  = schema.GroupVersionKind{Group: "", Version: "v1", Kind: "Namespace"}
	gvkCRD        = schema.GroupVersionKind{Group: "example.com", Version: "v1", Kind: "Widget"}
)

type fakeRESTMapper struct {
	meta.RESTMapper

	mappings map[schema.GroupKind]*meta.RESTMapping
}

func newFakeRESTMapper() *fakeRESTMapper {
	namespacedScope := meta.RESTScopeNamespace
	clusterScope := meta.RESTScopeRoot

	return &fakeRESTMapper{
		mappings: map[schema.GroupKind]*meta.RESTMapping{
			{Group: "", Kind: "ConfigMap"}:      {Scope: namespacedScope},
			{Group: "", Kind: "Service"}:        {Scope: namespacedScope},
			{Group: "apps", Kind: "Deployment"}: {Scope: namespacedScope},
			{Group: "", Kind: "Namespace"}:      {Scope: clusterScope},
		},
	}
}

func (m *fakeRESTMapper) RESTMapping(gk schema.GroupKind, versions ...string) (*meta.RESTMapping, error) {
	if mapping, ok := m.mappings[gk]; ok {
		return mapping, nil
	}

	return nil, fmt.Errorf("no mapping for %v", gk)
}

type blockingRESTMapper struct {
	meta.RESTMapper

	lookupStarted chan struct{}
	releaseLookup chan struct{}
}

func (m *blockingRESTMapper) RESTMapping(groupKind schema.GroupKind, versions ...string) (*meta.RESTMapping, error) {
	close(m.lookupStarted)
	<-m.releaseLookup

	mapping, err := m.RESTMapper.RESTMapping(groupKind, versions...)
	if err != nil {
		return nil, fmt.Errorf("resolve REST mapping: %w", err)
	}

	return mapping, nil
}

type analysisLifecycleClientFactory struct {
	kube.ClientFactorier

	client kube.KubeClienter
}

func (f *analysisLifecycleClientFactory) KubeClient() kube.KubeClienter {
	return f.client
}

type analysisLifecycleKubeClient struct {
	kube.KubeClienter

	get func(context.Context, *spec.ResourceMeta, kube.KubeClientGetOptions) (*unstructured.Unstructured, error)
}

func (c *analysisLifecycleKubeClient) Get(ctx context.Context, meta *spec.ResourceMeta, opts kube.KubeClientGetOptions) (*unstructured.Unstructured, error) {
	return c.get(ctx, meta, opts)
}

// resourcesOnlyLoader serves a stored revision without its archive, as a partially read multipart
// revision would be.
type resourcesOnlyLoader struct {
	archiveReads int
}

func (l *resourcesOnlyLoader) LoadRevision(ctx context.Context, revision release.Metadata, opts release.LoadRevisionOptions) (*release.RevisionData, error) {
	if opts.Archive {
		l.archiveReads++

		return nil, errors.New("archive must not be read")
	}

	return &release.RevisionData{Metadata: revision, Loaded: opts, Resources: &release.RevisionResources{}}, nil
}

func installableInfoToDeleteOnAnyOutcome(name string) *InstallableResourceInfo {
	info := installableInfoToDeleteOnSuccessfulInstall(name)
	info.MustDeleteOnFailedInstall = true

	return info
}

func createConfigMapOp(name string) *Operation {
	return &Operation{
		Type: OperationTypeCreate, Version: OperationVersionCreate, Category: OperationCategoryResource,
		Config: &OperationConfigCreate{ResourceSpec: makeResourceSpec(name, "", gvkConfigMap)},
	}
}

func installableInfoToDeleteOnFailedInstall(name string) *InstallableResourceInfo {
	info := installableInfoNamed(name, ResourceInstallTypeApply)
	info.MustDeleteOnFailedInstall = true

	return info
}

func installableInfoToDeleteOnSuccessfulInstall(name string) *InstallableResourceInfo {
	info := installableInfoNamed(name, ResourceInstallTypeApply)
	info.MustDeleteOnSuccessfulInstall = true

	return info
}

func lifecycleInstallable(name string, stages ...common.Stage) *resource.InstallableResource {
	resSpec := makeResourceSpec(name, "default", gvkConfigMap)
	resSpec.Unstruct = &unstructured.Unstructured{Object: map[string]interface{}{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata":   map[string]interface{}{"name": name, "namespace": "default"},
	}}

	return &resource.InstallableResource{
		ResourceSpec:     resSpec,
		DeployConditions: map[common.On][]common.Stage{common.InstallOnUpgrade: stages},
	}
}

func realInstallableInfo(name string, stage common.Stage) *InstallableResourceInfo {
	return &InstallableResourceInfo{
		ResourceMeta:       makeResourceMeta(name, "default", gvkConfigMap),
		LocalResource:      &resource.InstallableResource{ResourceSpec: makeResourceSpec(name, "default", gvkConfigMap)},
		MustInstall:        ResourceInstallTypeApply,
		MustTrackReadiness: true,
		Stage:              stage,
	}
}

func deletableInfoWithUID(uid types.UID) *DeletableResourceInfo {
	return &DeletableResourceInfo{GetResult: unstructuredWithUID(uid)}
}

func installableInfoNamed(name string, installType ResourceInstallType, policies ...common.ResourcePolicy) *InstallableResourceInfo {
	return &InstallableResourceInfo{
		ResourceMeta:  makeResourceMeta(name, "test-namespace", gvkConfigMap),
		LocalResource: &resource.InstallableResource{ResourcePolicies: policies},
		MustInstall:   installType,
	}
}

func installableInfoWithUID(uid types.UID) *InstallableResourceInfo {
	return &InstallableResourceInfo{GetResult: unstructuredWithUID(uid)}
}

func lastReportOperations(t *testing.T, ch <-chan progrep.ProgressReport) []progrep.Operation {
	t.Helper()

	reports := drainChannel(ch)
	require.NotEmpty(t, reports, "expected at least one report")

	return reports[len(reports)-1].Operations
}

func makeResourceSpec(name, namespace string, gvk schema.GroupVersionKind) *spec.ResourceSpec {
	return &spec.ResourceSpec{
		ResourceMeta: makeResourceMeta(name, namespace, gvk),
	}
}

func makeUntouchedInfo(name, namespace string, gvk schema.GroupVersionKind) *InstallableResourceInfo {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(gvk)
	obj.SetName(name)
	obj.SetNamespace(namespace)

	return &InstallableResourceInfo{
		ResourceMeta: makeResourceMeta(name, namespace, gvk),
		MustInstall:  ResourceInstallTypeNone,
		GetResult:    obj,
	}
}

func newFrozenUpdateReleaseHistory(t *testing.T) *release.History {
	t.Helper()

	ctx := t.Context()
	store, err := release.NewReleaseStorage(ctx, "ns", "memory", nil, release.ReleaseStorageOptions{})
	require.NoError(t, err)
	history, err := release.BuildHistory(ctx, "app", store, release.BuildHistoryOptions{})
	require.NoError(t, err)

	persisted := &helmrelease.Release{Name: "app", Namespace: "ns", Version: 1, Manifest: testConfigMapManifest("persisted"), Info: &helmrelease.Info{
		Status:      helmreleasecommon.StatusPendingUpgrade,
		Description: "persisted",
		Deleted:     time.Unix(50, 0).UTC(),
		Notes:       "persisted notes",
		Annotations: map[string]string{"owner": "persisted"},
	}}
	require.NoError(t, history.CreateRelease(ctx, test.NewRelease(ctx, t, persisted)))

	return history
}

func buildTestPlan(ops []*Operation, deps map[int][]int) *Plan {
	p := NewPlan()

	for _, op := range ops {
		if err := p.Graph.AddVertex(op); err != nil {
			panic(fmt.Sprintf("add vertex: %v", err))
		}
	}

	for toIdx, fromIdxs := range deps {
		for _, fromIdx := range fromIdxs {
			if err := p.Graph.AddEdge(ops[fromIdx].ID(), ops[toIdx].ID()); err != nil {
				panic(fmt.Sprintf("add edge: %v", err))
			}
		}
	}

	return p
}

func drainChannel(ch <-chan progrep.ProgressReport) []progrep.ProgressReport {
	var reports []progrep.ProgressReport

	for {
		select {
		case r := <-ch:
			reports = append(reports, r)
		default:
			return reports
		}
	}
}

// graphRootsAndSinks treats the given operations as a self-contained graph: roots have no
// dependencies among them, sinks are not depended upon by any of them.
func graphRootsAndSinks(ops []progrep.Operation) ([]string, []string) {
	ids := lo.SliceToMap(ops, func(op progrep.Operation) (string, struct{}) {
		return op.ID, struct{}{}
	})

	dependedUpon := make(map[string]struct{})

	var roots []string
	for _, op := range ops {
		internalDeps := lo.Filter(op.DependsOn, func(id string, _ int) bool {
			return lo.HasKey(ids, id)
		})

		if len(internalDeps) == 0 {
			roots = append(roots, op.ID)
		}

		for _, id := range internalDeps {
			dependedUpon[id] = struct{}{}
		}
	}

	var sinks []string
	for _, op := range ops {
		if !lo.HasKey(dependedUpon, op.ID) {
			sinks = append(sinks, op.ID)
		}
	}

	sort.Strings(roots)
	sort.Strings(sinks)

	return roots, sinks
}

func makeResourceMeta(name, namespace string, gvk schema.GroupVersionKind) *spec.ResourceMeta {
	return &spec.ResourceMeta{
		Name:             name,
		Namespace:        namespace,
		GroupVersionKind: gvk,
	}
}

// testResources wraps resources into a carrier with the given deploy type's pending status.
func testResources(t *testing.T, deployType common.DeployType, name, namespace string, inst []*resource.InstallableResource, del []*resource.DeletableResource) *resource.Resources {
	t.Helper()

	status := map[common.DeployType]helmreleasecommon.Status{
		common.DeployTypeInitial:   helmreleasecommon.StatusPendingInstall,
		common.DeployTypeInstall:   helmreleasecommon.StatusPendingInstall,
		common.DeployTypeUpgrade:   helmreleasecommon.StatusPendingUpgrade,
		common.DeployTypeRollback:  helmreleasecommon.StatusPendingRollback,
		common.DeployTypeUninstall: helmreleasecommon.StatusUninstalling,
	}[deployType]

	return &resource.Resources{
		Release:     newTestReleaseForPlan(t.Context(), t, name, namespace, 1, status),
		Installable: inst,
		Deletable:   del,
	}
}

// resourceInfosFor wraps resource infos into a carrier of the given release.
func resourceInfosFor(rel *release.Release, inst []*InstallableResourceInfo, del []*DeletableResourceInfo, rels []*ReleaseInfo) *ResourceInfos {
	return &ResourceInfos{
		Release:     rel,
		Installable: inst,
		Deletable:   del,
		Releases:    rels,
	}
}

func newTestReleaseForPlan(ctx context.Context, t *testing.T, name, namespace string, version int, status helmreleasecommon.Status) *release.Release {
	t.Helper()

	return test.NewRelease(ctx, t, &helmrelease.Release{
		Name:      name,
		Namespace: namespace,
		Version:   version,
		Info:      &helmrelease.Info{Status: status},
	})
}

func operationIDs(ops []progrep.Operation) []string {
	return lo.Map(ops, func(op progrep.Operation, _ int) string {
		return op.ID
	})
}

func operationsByID(ops []progrep.Operation) map[string]progrep.Operation {
	return lo.SliceToMap(ops, func(op progrep.Operation) (string, progrep.Operation) {
		return op.ID, op
	})
}

func randomTrackingGraph(rnd *rand.Rand, opsCount int, edgeChance float64) ([]OperationCategory, map[int][]int) {
	allCategories := []OperationCategory{OperationCategoryResource, OperationCategoryTrack, OperationCategoryMeta}

	categories := make([]OperationCategory, opsCount)
	for i := range categories {
		categories[i] = allCategories[rnd.Intn(len(allCategories))]
	}

	deps := map[int][]int{}
	for from := 0; from < opsCount; from++ {
		for to := from + 1; to < opsCount; to++ {
			if rnd.Float64() < edgeChance {
				deps[to] = append(deps[to], from)
			}
		}
	}

	return categories, deps
}

func reachesThroughDependsOn(byID map[string]progrep.Operation, from, to string) bool {
	visited := make(map[string]struct{})
	queue := []string{from}

	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]

		if id == to {
			return true
		}

		if _, ok := visited[id]; ok {
			continue
		}

		visited[id] = struct{}{}
		queue = append(queue, byID[id].DependsOn...)
	}

	return false
}

// Pre-optimization implementation of squashFinalTrackingOperations, kept as a reference to assert
// the optimized one against.
func squashFinalTrackingOperationsReference(p *Plan) {
	ops := p.Operations()
	trackingOps := lo.Filter(ops, func(op *Operation, _ int) bool {
		return op.Category == OperationCategoryTrack
	})

	for _, trackingOp := range trackingOps {
		var foundDependentResourceOps bool
		lo.Must0(graph.BFS(p.Graph, trackingOp.ID(), func(opID string) bool {
			op := lo.Must(p.Operation(opID))
			if op.Category == OperationCategoryResource {
				foundDependentResourceOps = true

				return true
			}

			return false
		}))

		if !foundDependentResourceOps {
			p.SquashOperation(trackingOp)
		}
	}
}

func stageMetaOp(opID string) *Operation {
	return &Operation{
		Type: OperationTypeNoop, Version: OperationVersionNoop, Category: OperationCategoryMeta,
		Config: &OperationConfigNoop{OpID: opID},
	}
}

func startTestPlan(reporter *LegacyProgressReporter, p *Plan, untouched []*InstallableResourceInfo, opts StartPlanOptions) {
	reporter.StartPlan(p, "default", untouched, newFakeRESTMapper(), opts)
}

func storedTestRelease(ctx context.Context, t *testing.T, history *release.History, version int) *release.RevisionData {
	t.Helper()

	revisions, err := history.Revisions(ctx)
	require.NoError(t, err)

	revision, found := lo.Find(revisions, func(r release.Metadata) bool { return r.Version == version })
	require.True(t, found)

	data, err := history.LoadRevision(ctx, revision, release.LoadRevisionOptions{Resources: true, Archive: true})
	require.NoError(t, err)

	return data
}

func testConfigMapManifest(name string) string {
	return "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: " + name + "\n  namespace: ns\ndata:\n  key: value\n"
}

func trackingTestOperations(categories []OperationCategory) []*Operation {
	return lo.Map(categories, func(category OperationCategory, i int) *Operation {
		return &Operation{
			Type:     OperationTypeNoop,
			Version:  OperationVersionNoop,
			Category: category,
			Config:   &OperationConfigNoop{OpID: fmt.Sprintf("op-%d", i)},
		}
	})
}

func unstructuredWithUID(uid types.UID) *unstructured.Unstructured {
	unstruct := &unstructured.Unstructured{Object: map[string]interface{}{}}
	unstruct.SetUID(uid)

	return unstruct
}
