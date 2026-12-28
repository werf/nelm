package plan

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/samber/lo"
	"github.com/sourcegraph/conc/pool"
	"github.com/wI2L/jsondiff"
	v1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"

	"github.com/werf/kubedog/pkg/dyntracker/statestore"
	"github.com/werf/nelm/v2/pkg/common"
	"github.com/werf/nelm/v2/pkg/featgate"
	"github.com/werf/nelm/v2/pkg/kube"
	"github.com/werf/nelm/v2/pkg/log"
	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource"
	"github.com/werf/nelm/v2/pkg/resource/spec"
	"github.com/werf/nelm/v2/pkg/util"
)

const (
	ResourceInstallTypeNone     ResourceInstallType = "none"
	ResourceInstallTypeCreate   ResourceInstallType = "create"
	ResourceInstallTypeRecreate ResourceInstallType = "recreate"
	ResourceInstallTypeUpdate   ResourceInstallType = "update"
	// When we can't figure out whether to create or update the resource, we blindly apply it
	ResourceInstallTypeApply ResourceInstallType = "apply"
)

var OrderedResourceInstallTypes = []ResourceInstallType{
	ResourceInstallTypeNone,
	ResourceInstallTypeCreate,
	ResourceInstallTypeRecreate,
	ResourceInstallTypeUpdate,
	ResourceInstallTypeApply,
}

type ResourceInstallType string

// A data class, which stores all info to make a decision on what to do with the to-be-installed
// resource in the plan.
type InstallableResourceInfo struct {
	*spec.ResourceMeta `json:"resourceMeta"`

	LocalResource  *resource.InstallableResource `json:"localResource"`
	GetResult      *unstructured.Unstructured    `json:"getResult"`
	DryApplyResult *unstructured.Unstructured    `json:"dryApplyResult"`
	// Not serialized: an error can't be decoded back from JSON. For blind applies its text is kept in ResourceChange.Reason.
	DryApplyErr error `json:"-"`

	MustInstall                   ResourceInstallType `json:"mustInstall"`
	MustDeleteOnSuccessfulInstall bool                `json:"mustDeleteOnSuccessfulInstall"`
	MustDeleteOnFailedInstall     bool                `json:"mustDeleteOnFailedInstall"`
	MustTrackReadiness            bool                `json:"mustTrackReadiness"`
	FailMode                      statestore.FailMode `json:"failMode"`

	Stage                          common.Stage `json:"stage"`
	StageDeleteOnSuccessfulInstall common.Stage `json:"stageDeleteOnSuccessfulInstall,omitempty"`
	Iteration                      int          `json:"iteration"`
}

// A data class, which stores all info to make a decision on what to do with the to-be-deleted
// resource in the plan.
type DeletableResourceInfo struct {
	*spec.ResourceMeta

	GetResult        *unstructured.Unstructured
	LocalResource    *resource.DeletableResource
	MustDelete       bool
	MustTrackAbsence bool
	Stage            common.Stage
}

type BuildResourceInfosOptions struct {
	DiffPatches                        []*spec.CompiledPatch
	LastDeployedOrLastRelResourceSpecs []*spec.ResourceSpec
	NetworkParallelism                 int
	NoRemoveManualChanges              bool
	// OnResourceAnalyzed is optional and runs concurrently in pool workers after successful input analysis,
	// including policy and stage skips. It never runs after BuildResourceInfos returns, even on error.
	OnResourceAnalyzed func(context.Context)
}

// ResourceInfos are the results of analyzing the Resources of a release transition in the cluster:
// what is to be done with every resource and with every release revision. Release is required.
type ResourceInfos struct {
	Deletable   []*DeletableResourceInfo
	Installable []*InstallableResourceInfo
	Release     *release.Release
	Releases    []*ReleaseInfo
}

// From Resources builds ResourceInfos. If you can do something earlier than in BuildReleaseInfos -
// do it there. Here you can access the cluster to get more info, and here we actually decide what
// to do with each resource. Initially all this logic was in BuildPlan, but it became way too
// complex, so we extracted it here. The release coordinates come from the resources' release;
// ReleaseInfos are built by the caller and attached to the result.
func BuildResourceInfos(ctx context.Context, deployType common.DeployType, resources *resource.Resources, prevReleaseFailed bool, clientFactory kube.ClientFactorier, opts BuildResourceInfosOptions) (*ResourceInfos, error) {
	releaseName := resources.Release.Name()
	releaseNamespace := resources.Release.Namespace()
	instResources := resources.Installable
	delResources := resources.Deletable

	analysisCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	totalResourcesCount := len(instResources) + len(delResources)

	routines := poolRoutines(len(instResources), totalResourcesCount, opts.NetworkParallelism)

	instResourcesPool := pool.NewWithResults[[]*InstallableResourceInfo]().WithContext(analysisCtx).WithMaxGoroutines(routines).WithCancelOnError().WithFirstError()
	for _, res := range instResources {
		instResourcesPool.Go(func(ctx context.Context) ([]*InstallableResourceInfo, error) {
			infos, err := buildInstallableResourceInfo(ctx, res, deployType, releaseNamespace, prevReleaseFailed, opts.NoRemoveManualChanges, clientFactory, opts, resources.RuntimeAnnotations, resources.RuntimeLabels, opts.DiffPatches)
			if err != nil {
				return nil, fmt.Errorf("build installable resource info: %w", err)
			}

			if opts.OnResourceAnalyzed != nil {
				opts.OnResourceAnalyzed(ctx)
			}

			return infos, nil
		})
	}

	routines = poolRoutines(len(delResources), totalResourcesCount, opts.NetworkParallelism)

	delResourcesPool := pool.NewWithResults[*DeletableResourceInfo]().WithContext(analysisCtx).WithMaxGoroutines(routines).WithCancelOnError().WithFirstError()
	for _, res := range delResources {
		delResourcesPool.Go(func(ctx context.Context) (*DeletableResourceInfo, error) {
			info, err := buildDeletableResourceInfo(ctx, res, deployType, releaseName, releaseNamespace, clientFactory)
			if err != nil {
				return nil, fmt.Errorf("build deletable resource info: %w", err)
			}

			if opts.OnResourceAnalyzed != nil {
				opts.OnResourceAnalyzed(ctx)
			}

			return info, nil
		})
	}

	infos, instErr := instResourcesPool.Wait()
	if instErr != nil {
		cancel()
	}

	delResourceInfos, err := delResourcesPool.Wait()

	if instErr != nil {
		return nil, fmt.Errorf("wait for resource pool: %w", instErr)
	}

	if err != nil {
		return nil, fmt.Errorf("wait for prev release resource pool: %w", err)
	}

	instResourceInfos := lo.Flatten(infos)

	forceReadinessTrackingForReadyDependencyTargets(instResourceInfos)

	sort.SliceStable(instResourceInfos, func(i, j int) bool {
		return InstallableResourceInfoSortByStageHandler(instResourceInfos[i], instResourceInfos[j])
	})

	sort.SliceStable(delResourceInfos, func(i, j int) bool {
		return spec.ResourceMetaSortHandler(delResourceInfos[i].LocalResource.ResourceMeta, delResourceInfos[j].LocalResource.ResourceMeta)
	})

	iterateInstallableResourceInfos(instResourceInfos)

	delResourceInfos = filterDelResourcesPresentInInstResources(instResourceInfos, delResourceInfos)
	delResourceInfos = deduplicateDeletableResourceInfos(delResourceInfos)

	log.FromContext(ctx).TraceStruct(ctx, instResourceInfos, "Built InstallableResourceInfos:")
	log.FromContext(ctx).TraceStruct(ctx, delResourceInfos, "Built DeletableResourceInfos:")

	return &ResourceInfos{
		Deletable:   delResourceInfos,
		Installable: instResourceInfos,
		Release:     resources.Release,
	}, nil
}

func ResourceInstallTypeSortHandler(type1, type2 ResourceInstallType) bool {
	type1I := lo.IndexOf(OrderedResourceInstallTypes, type1)
	type2I := lo.IndexOf(OrderedResourceInstallTypes, type2)

	return type1I < type2I
}

func buildInstallableResourceInfo(ctx context.Context, localRes *resource.InstallableResource, deployType common.DeployType, releaseNamespace string, prevRelFailed, noRemoveManualChanges bool, clientFactory kube.ClientFactorier, opts BuildResourceInfosOptions, extraRuntimeAnnotations, extraRuntimeLabels map[string]string, diffPatches []*spec.CompiledPatch) ([]*InstallableResourceInfo, error) {
	var stages []common.Stage
	switch deployType {
	case common.DeployTypeInitial, common.DeployTypeInstall:
		stages = localRes.DeployConditions[common.InstallOnInstall]
	case common.DeployTypeUpgrade:
		stages = localRes.DeployConditions[common.InstallOnUpgrade]
	case common.DeployTypeRollback:
		stages = localRes.DeployConditions[common.InstallOnRollback]
	case common.DeployTypeUninstall:
		stages = localRes.DeployConditions[common.InstallOnDelete]
	default:
		panic("unexpected deploy type")
	}

	if len(stages) == 0 {
		return nil, nil
	}

	getObj, getErr := clientFactory.KubeClient().Get(ctx, localRes.ResourceMeta, kube.KubeClientGetOptions{
		DefaultNamespace: releaseNamespace,
		TryCache:         true,
	})
	if getErr != nil && !kube.IsNotFoundErr(getErr) && !kube.IsNoSuchKindErr(getErr) {
		return nil, fmt.Errorf("get resource %q: %w", localRes.IDHuman(), getErr)
	}

	var (
		getMeta     *spec.ResourceMeta
		dryApplyObj *unstructured.Unstructured
		dryApplyErr error
	)
	if getErr == nil {
		var err error

		getObj, err = fixManagedFieldsInCluster(ctx, releaseNamespace, getObj, localRes, noRemoveManualChanges, clientFactory, opts.LastDeployedOrLastRelResourceSpecs)
		if err != nil {
			return nil, fmt.Errorf("fix managed fields for resource %q: %w", localRes.IDHuman(), err)
		}

		getMeta = spec.NewResourceMetaFromUnstructured(getObj, releaseNamespace, localRes.FilePath)

		dryApplyObj, dryApplyErr = clientFactory.KubeClient().Apply(ctx, localRes.ResourceSpec, kube.KubeClientApplyOptions{
			DefaultNamespace: releaseNamespace,
			DryRun:           true,
		})
	}

	installType, skippedByPolicy, err := resourceInstallType(ctx, localRes, getObj, dryApplyObj, dryApplyErr, extraRuntimeAnnotations, extraRuntimeLabels, localRes.ResourcePolicies, diffPatches)
	if err != nil {
		return nil, fmt.Errorf("determine install type for resource %q: %w", localRes.IDHuman(), err)
	}

	if getObj != nil && getObj.GetDeletionTimestamp() != nil && installType != ResourceInstallTypeRecreate {
		warning := fmt.Sprintf("Resource %q is being deleted and will disappear once its finalizers are removed, but it is treated as existing and is not recreated. A deploy after it is gone recreates it.", localRes.IDHuman())
		if isPersistentVolumeOrClaim(localRes.GroupVersionKind.GroupKind()) {
			warning += " Pods that use it will fail to schedule once they are recreated, and its data may be lost."
		}

		log.FromContext(ctx).Warn(ctx, "%s", warning)
	}

	mustDeleteOnSuccess := mustDeleteOnSuccessfulDeploy(localRes, getMeta, installType, releaseNamespace, skippedByPolicy)
	trackReadiness := mustTrackReadiness(localRes, installType, getObj != nil, prevRelFailed, mustDeleteOnSuccess, skippedByPolicy)

	return lo.Map(stages, func(stg common.Stage, _ int) *InstallableResourceInfo {
		return &InstallableResourceInfo{
			ResourceMeta:                   localRes.ResourceMeta,
			DryApplyErr:                    dryApplyErr,
			DryApplyResult:                 dryApplyObj,
			FailMode:                       localRes.FailMode,
			GetResult:                      getObj,
			LocalResource:                  localRes,
			MustDeleteOnFailedInstall:      mustDeleteOnFailedDeploy(localRes, getMeta, installType, releaseNamespace, trackReadiness, skippedByPolicy),
			MustDeleteOnSuccessfulInstall:  mustDeleteOnSuccess,
			MustInstall:                    installType,
			MustTrackReadiness:             trackReadiness,
			Stage:                          stg,
			StageDeleteOnSuccessfulInstall: stageDeleteOnSuccessfulInstall(mustDeleteOnSuccess, stg),
		}
	}), nil
}

func fixManagedFieldsInCluster(ctx context.Context, releaseNamespace string, getObj *unstructured.Unstructured, localRes *resource.InstallableResource, noRemoveManualChanges bool, clientFactory kube.ClientFactorier, lastDeployedOrLastRelResSpecs []*spec.ResourceSpec) (*unstructured.Unstructured, error) {
	if changed, err := fixManagedFields(ctx, getObj, localRes, noRemoveManualChanges, releaseNamespace, clientFactory, lastDeployedOrLastRelResSpecs); err != nil {
		return nil, fmt.Errorf("fix managed fields for resource %q: %w", localRes.IDHuman(), err)
	} else if !changed {
		return getObj, nil
	}

	unstruct := unstructured.Unstructured{Object: map[string]interface{}{}}
	unstruct.SetManagedFields(getObj.GetManagedFields())

	patch, err := json.Marshal(unstruct.UnstructuredContent())
	if err != nil {
		return nil, fmt.Errorf("marshal fixed managed fields for resource %q: %w", localRes.IDHuman(), err)
	}

	log.FromContext(ctx).Debug(ctx, "Fixing managed fields for resource %q", localRes.IDHuman())

	patchedObj, err := clientFactory.KubeClient().MergePatch(ctx, localRes.ResourceMeta, patch, kube.KubeClientMergePatchOptions{
		DefaultNamespace: releaseNamespace,
	})
	if err != nil {
		if kube.IsNotFoundErr(err) || kube.IsWebhookErr(err) {
			log.FromContext(ctx).Debug(ctx, "Skipping managed fields fix for resource %q due to transient error: %s", localRes.IDHuman(), err)

			return getObj, nil
		}

		return nil, fmt.Errorf("patch managed fields: %w", err)
	}

	return patchedObj, nil
}

func fixManagedFields(ctx context.Context, unstruct *unstructured.Unstructured, localRes *resource.InstallableResource, noRemoveManualChanges bool, releaseNamespace string, clientFactory kube.ClientFactorier, lastDeployedOrLastRelResSpecs []*spec.ResourceSpec) (changed bool, err error) {
	managedFields := unstruct.GetManagedFields()
	if len(managedFields) == 0 {
		return false, nil
	}

	var oursEntry v1.ManagedFieldsEntry
	if e, found := lo.Find(managedFields, func(e v1.ManagedFieldsEntry) bool {
		return e.Manager == common.DefaultFieldManager && e.Operation == v1.ManagedFieldsOperationApply
	}); found {
		oursEntry = e
	} else {
		oursEntry = v1.ManagedFieldsEntry{
			Manager:    common.DefaultFieldManager,
			Operation:  v1.ManagedFieldsOperationApply,
			APIVersion: unstruct.GetAPIVersion(),
			Time:       lo.ToPtr(v1.Now()),
			FieldsType: "FieldsV1",
			FieldsV1:   &v1.FieldsV1{Raw: []byte("{}")},
		}
	}

	if _, found := lo.Find(managedFields, func(e v1.ManagedFieldsEntry) bool {
		return e.Manager == common.DefaultFieldManager && e.Operation == v1.ManagedFieldsOperationUpdate
	}); found {
		if newFields, fixed, err := fixHelmUpdateManagedFields(ctx, localRes, releaseNamespace, clientFactory, oursEntry.FieldsV1, lastDeployedOrLastRelResSpecs); err != nil {
			return false, err
		} else if fixed {
			oursEntry.FieldsV1 = newFields
			changed = true
		}
	}

	if required, err := isServiceAccountManagedFieldFixRequired(localRes.Unstruct, &oursEntry); err != nil {
		return false, fmt.Errorf("check if service account managed field fix is required: %w", err)
	} else if required {
		specSubPath := getServiceAccountSpecSubPath(localRes.Unstruct.GroupVersionKind())
		managedFieldsSubPath := getManagedFieldPathFromSpecPath(specSubPath)

		if err := fixServiceAccountManagedFields(&oursEntry, managedFieldsSubPath); err != nil {
			return false, fmt.Errorf("fix service account managed fields: %w", err)
		}

		changed = true
	}

	var fixedManagedFields []v1.ManagedFieldsEntry

	fixedManagedFields = append(fixedManagedFields, differentSubresourceManagers(managedFields, oursEntry)...)

	if newManagedFields, newOursEntry, chngd := removeUndesirableManagers(managedFields, oursEntry, noRemoveManualChanges); chngd {
		fixedManagedFields = append(fixedManagedFields, newManagedFields...)
		oursEntry = newOursEntry
		changed = true
	}

	if newManagedFields, chngd := exclusiveOwnershipForOurManager(managedFields, oursEntry); chngd {
		fixedManagedFields = append(fixedManagedFields, newManagedFields...)
		changed = true
	} else {
		fixedManagedFields = append(fixedManagedFields, newManagedFields...)
	}

	if string(oursEntry.FieldsV1.Raw) != "{}" {
		fixedManagedFields = append(fixedManagedFields, oursEntry)
	}

	if changed {
		unstruct.SetManagedFields(fixedManagedFields)
	}

	return changed, nil
}

func buildDeletableResourceInfo(ctx context.Context, localRes *resource.DeletableResource, deployType common.DeployType, releaseName, releaseNamespace string, clientFactory kube.ClientFactorier) (*DeletableResourceInfo, error) {
	var on common.On
	switch deployType {
	case common.DeployTypeInitial, common.DeployTypeInstall:
		on = common.InstallOnInstall
	case common.DeployTypeUpgrade:
		on = common.InstallOnUpgrade
	case common.DeployTypeRollback:
		on = common.InstallOnRollback
	case common.DeployTypeUninstall:
		on = common.InstallOnDelete
	default:
		panic("unexpected deploy type")
	}

	stage := lo.Ternary(deployType == common.DeployTypeUninstall, common.StageUninstall, common.StagePrePreUninstall)
	if delStage, found := localRes.DeleteStages[on]; found {
		stage = delStage
	}

	noDeleteInfo := &DeletableResourceInfo{
		ResourceMeta:  localRes.ResourceMeta,
		LocalResource: localRes,
		Stage:         stage,
	}

	if lo.Contains(localRes.ResourcePolicies, common.ResourcePolicySkipDelete) || localRes.Ownership == common.OwnershipAnyone {
		return noDeleteInfo, nil
	}

	getObj, getErr := clientFactory.KubeClient().Get(ctx, localRes.ResourceMeta, kube.KubeClientGetOptions{
		DefaultNamespace: releaseNamespace,
		TryCache:         true,
	})

	noDeleteInfo.GetResult = getObj
	if getErr != nil {
		if kube.IsNotFoundErr(getErr) || kube.IsNoSuchKindErr(getErr) {
			return noDeleteInfo, nil
		} else {
			return nil, fmt.Errorf("get resource %q: %w", localRes.IDHuman(), getErr)
		}
	}

	getMeta := spec.NewResourceMetaFromUnstructured(getObj, releaseNamespace, localRes.FilePath)

	if err := resource.ValidateResourcePolicy(getMeta); err != nil {
		return noDeleteInfo, nil
	} else if lo.Contains(resource.ResourcePolicies(getMeta, releaseNamespace), common.ResourcePolicySkipDelete) {
		return noDeleteInfo, nil
	}

	if orphaned(getMeta, releaseName, releaseNamespace) {
		return noDeleteInfo, nil
	}

	return &DeletableResourceInfo{
		ResourceMeta:  localRes.ResourceMeta,
		GetResult:     getObj,
		LocalResource: localRes,
		MustDelete:    true,
		// A PVC stays Terminating while Pods use it (and a PV while it is bound). On install, upgrade
		// and rollback, or before the uninstall stage of uninstall, these Pods might still be running,
		// so waiting for absence could deadlock the release.
		MustTrackAbsence: !isPersistentVolumeOrClaim(localRes.GroupVersionKind.GroupKind()) ||
			(deployType == common.DeployTypeUninstall && !common.StagesSortHandler(stage, common.StageUninstall)),
		Stage: stage,
	}, nil
}

func isServiceAccountManagedFieldFixRequired(localRes *unstructured.Unstructured, entry *v1.ManagedFieldsEntry) (bool, error) {
	gvk := localRes.GroupVersionKind()

	path := getServiceAccountSpecSubPath(gvk)

	if len(path) == 0 {
		return false, nil
	}

	if ok, err := isServiceAccountFieldManaged(*entry, getManagedFieldPathFromSpecPath(path)); err != nil {
		return false, fmt.Errorf("check if service account field managed: %w", err)
	} else if !ok {
		return false, nil
	}

	found, err := findServiceAccountRefBySubPath(localRes.Object, path)
	if err != nil {
		return false, fmt.Errorf("find service account reference: %w", err)
	}

	return !found, nil
}

func deduplicateDeletableResourceInfos(infos []*DeletableResourceInfo) []*DeletableResourceInfo {
	return lo.UniqBy(infos, func(info *DeletableResourceInfo) string {
		return info.ID()
	})
}

func differentSubresourceManagers(managedFields []v1.ManagedFieldsEntry, oursEntry v1.ManagedFieldsEntry) (newManagedFields []v1.ManagedFieldsEntry) {
	for _, managedField := range managedFields {
		if managedField.Subresource != oursEntry.Subresource {
			newManagedFields = append(newManagedFields, managedField)
			continue
		}
	}

	return newManagedFields
}

func exclusiveOwnershipForOurManager(managedFields []v1.ManagedFieldsEntry, oursEntry v1.ManagedFieldsEntry) (newManagedFields []v1.ManagedFieldsEntry, changed bool) {
	oursFieldsByte := lo.Must(json.Marshal(oursEntry.FieldsV1))

	for _, managedField := range managedFields {
		if managedField.Subresource != oursEntry.Subresource {
			continue
		}

		fieldsByte := lo.Must(json.Marshal(managedField.FieldsV1))

		if managedField.Manager == common.DefaultFieldManager ||
			managedField.Manager == common.KubectlEditFieldManager ||
			(featgate.FeatGateAdoptDeckhouseControllerFields.Enabled() && managedField.Manager == common.OldDeckhouseControllerManager) ||
			strings.HasPrefix(managedField.Manager, common.OldFieldManagerPrefix) {
			continue
		}

		subtracted, subtractChanged := lo.Must2(util.SubtractJSON(fieldsByte, oursFieldsByte))
		if !subtractChanged {
			newManagedFields = append(newManagedFields, managedField)
			continue
		}

		if string(subtracted) != "{}" {
			lo.Must0(managedField.FieldsV1.UnmarshalJSON(subtracted))
			newManagedFields = append(newManagedFields, managedField)
		}

		changed = true
	}

	return newManagedFields, changed
}

func filterDelResourcesPresentInInstResources(instResourceInfos []*InstallableResourceInfo, delResourceInfos []*DeletableResourceInfo) []*DeletableResourceInfo {
	instResourcesUIDs := make(map[types.UID]struct{}, len(instResourceInfos))
	for _, instInfo := range instResourceInfos {
		if instInfo.GetResult == nil {
			continue
		}

		instResourcesUIDs[instInfo.GetResult.GetUID()] = struct{}{}
	}

	var filteredDelResourceInfos []*DeletableResourceInfo
	for _, delInfo := range delResourceInfos {
		if delInfo.GetResult != nil && lo.HasKey(instResourcesUIDs, delInfo.GetResult.GetUID()) {
			continue
		}

		filteredDelResourceInfos = append(filteredDelResourceInfos, delInfo)
	}

	return filteredDelResourceInfos
}

func findServiceAccountRefBySubPath(data map[string]interface{}, subPath []string) (bool, error) {
	for _, v := range []string{"serviceAccount", "serviceAccountName"} {
		if _, found, err := unstructured.NestedString(data, append(subPath, v)...); err != nil {
			return false, fmt.Errorf("cannot check if %q param exists: %w", v, err)
		} else if found {
			return true, nil
		}
	}

	return false, nil
}

func fixHelmUpdateManagedFields(ctx context.Context, localRes *resource.InstallableResource, releaseNamespace string, clientFactory kube.ClientFactorier, origFields *v1.FieldsV1, lastDeployedOrLastRelResSpecs []*spec.ResourceSpec) (*v1.FieldsV1, bool, error) {
	prevRelResSpec, found := lo.Find(lastDeployedOrLastRelResSpecs, func(s *spec.ResourceSpec) bool {
		return s.ID() == localRes.ID()
	})
	if !found {
		return origFields, false, nil
	}

	dryApplyObj, err := clientFactory.KubeClient().Apply(ctx, prevRelResSpec, kube.KubeClientApplyOptions{
		DefaultNamespace: releaseNamespace,
		DryRun:           true,
	})
	if err != nil {
		if kube.IsInvalidErr(err) || kube.IsTypedObjectErr(err) {
			log.FromContext(ctx).Warn(ctx, "Skipping Helm managed fields reconstruction for resource %q: previously deployed manifest is invalid: %s", localRes.IDHuman(), err)

			return origFields, false, nil
		}

		return nil, false, fmt.Errorf("dry-run apply for helm managed fields fix: %w", err)
	}

	fixedEntry, found := lo.Find(dryApplyObj.GetManagedFields(), func(e v1.ManagedFieldsEntry) bool {
		return e.Manager == common.DefaultFieldManager && e.Operation == v1.ManagedFieldsOperationApply
	})
	if !found {
		// Server-side apply records no entry if the manifest owns no fields, e.g. it has only identity fields.
		return origFields, false, nil
	}

	resurrectedFieldsBytes, err := json.Marshal(fixedEntry.FieldsV1)
	if err != nil {
		return nil, false, fmt.Errorf("marshal resurrected managed fields: %w", err)
	}

	oursFieldsBytes, err := json.Marshal(origFields)
	if err != nil {
		return nil, false, fmt.Errorf("marshal original managed fields: %w", err)
	}

	merged, mergeChanged, err := util.MergeJSON(resurrectedFieldsBytes, oursFieldsBytes)
	if err != nil {
		return nil, false, fmt.Errorf("merge managed fields: %w", err)
	}

	if !mergeChanged {
		return origFields, false, nil
	}

	newFields := origFields.DeepCopy()
	if err := newFields.UnmarshalJSON(merged); err != nil {
		return nil, false, fmt.Errorf("unmarshal merged managed fields: %w", err)
	}

	return newFields, true, nil
}

func fixServiceAccountManagedFields(entry *v1.ManagedFieldsEntry, subPath []string) error {
	unstruct := make(map[string]interface{})

	if err := json.Unmarshal(entry.FieldsV1.Raw, &unstruct); err != nil {
		return fmt.Errorf("unmarshal managed field: %w", err)
	}

	for _, v := range []string{"f:serviceAccount", "f:serviceAccountName"} {
		if err := unstructured.SetNestedField(unstruct, make(map[string]interface{}), append(subPath, v)...); err != nil {
			return fmt.Errorf("set nested field: %w", err)
		}
	}

	updatedEntryRaw, err := json.Marshal(unstruct)
	if err != nil {
		return fmt.Errorf("marshal managed field: %w", err)
	}

	if err := entry.FieldsV1.UnmarshalJSON(updatedEntryRaw); err != nil {
		return fmt.Errorf("unmarshal updated managed field: %w", err)
	}

	return nil
}

func forceReadinessTrackingForReadyDependencyTargets(infos []*InstallableResourceInfo) {
	type readyMatcher struct {
		matcher *spec.ResourceMatcher
		stage   common.Stage
	}

	var readyMatchers []readyMatcher
	for _, info := range infos {
		// A dependent without operations in this stage has nothing to order after the target's
		// readiness, so tracking an otherwise untracked target would only make a no-op deploy
		// look like a change.
		if info.MustInstall == ResourceInstallTypeNone && !info.MustTrackReadiness {
			continue
		}

		for _, dep := range info.LocalResource.ManualDependencies {
			// External dependencies get their own track-readiness operation keyed on the
			// dependency itself, so forcing a same-named local resource would not serve the
			// edge and would silently override its chart-authored fail mode.
			if dep.External {
				continue
			}

			if dep.ResourceState == common.ResourceStateReady {
				readyMatchers = append(readyMatchers, readyMatcher{matcher: dep.ResourceMatcher, stage: info.Stage})
			}
		}
	}

	if len(readyMatchers) == 0 {
		return
	}

	for _, info := range infos {
		if spec.IsCRD(info.GroupVersionKind.GroupKind()) {
			continue
		}

		if info.MustInstall == ResourceInstallTypeNone && info.GetResult == nil {
			continue
		}

		matched := lo.SomeBy(readyMatchers, func(rm readyMatcher) bool {
			return rm.stage == info.Stage && rm.matcher.Match(info.ResourceMeta)
		})
		if !matched {
			continue
		}

		info.MustTrackReadiness = true
		info.FailMode = statestore.FailWholeDeployProcessImmediately
	}
}

func getManagedFieldPathFromSpecPath(subPath []string) []string {
	path := make([]string, len(subPath))

	for i, s := range subPath {
		path[i] = "f:" + s
	}

	return path
}

func getServiceAccountSpecSubPath(gvk schema.GroupVersionKind) []string {
	var path []string

	switch gvk.Group {
	case "":
		if gvk.Kind == "Pod" {
			path = []string{"spec"}
		}
	case "apps":
		switch gvk.Kind {
		case "Deployment", "StatefulSet", "DaemonSet":
			path = []string{"spec", "template", "spec"}
		}
	case "batch":
		switch gvk.Kind {
		case "CronJob":
			path = []string{"spec", "jobTemplate", "spec", "template", "spec"}
		case "Job":
			path = []string{"spec", "template", "spec"}
		}
	}

	return path
}

func isPersistentVolumeOrClaim(groupKind schema.GroupKind) bool {
	return groupKind == schema.GroupKind{Kind: "PersistentVolumeClaim"} ||
		groupKind == schema.GroupKind{Kind: "PersistentVolume"}
}

func isServiceAccountFieldManaged(entry v1.ManagedFieldsEntry, subPath []string) (bool, error) {
	var fieldsV1 map[string]interface{}

	if err := json.Unmarshal(entry.FieldsV1.Raw, &fieldsV1); err != nil {
		return false, fmt.Errorf("unmarshal managed field: %w", err)
	}

	for _, v := range []string{"f:serviceAccount", "f:serviceAccountName"} {
		if _, found, err := unstructured.NestedFieldNoCopy(fieldsV1, append(subPath, v)...); err != nil {
			return false, fmt.Errorf("check if %q field is managed: %w", v, err)
		} else if found {
			return true, nil
		}
	}

	return false, nil
}

func iterateInstallableResourceInfos(infos []*InstallableResourceInfo) {
	seenInfos := make(map[string]*InstallableResourceInfo, len(infos))
	for _, info := range infos {
		id := info.ID()

		if seenInfo, seen := seenInfos[id]; seen {
			info.Iteration = seenInfo.Iteration + 1

			continue
		}

		seenInfos[id] = info
	}

	var highestIteration int

	nonZeroIterInfos := lo.Filter(infos, func(info *InstallableResourceInfo, _ int) bool {
		highestIteration = lo.Max([]int{highestIteration, info.Iteration})

		return info.Iteration > 0
	})

	if highestIteration == 0 {
		return
	}

	for iter := 1; iter <= highestIteration; iter++ {
		iterInfos := lo.Filter(nonZeroIterInfos, func(info *InstallableResourceInfo, _ int) bool {
			return info.Iteration == iter
		})

		for _, iterInfo := range iterInfos {
			if iterInfo.MustInstall == ResourceInstallTypeNone {
				continue
			}

			prevIterInfo := seenInfos[iterInfo.ID()]

			if prevIterInfo.MustDeleteOnSuccessfulInstall && !lo.Contains(iterInfo.LocalResource.ResourcePolicies, common.ResourcePolicySkipCreate) {
				iterInfo.MustInstall = ResourceInstallTypeCreate
			}
		}
	}
}

func mustDeleteOnFailedDeploy(res *resource.InstallableResource, getMeta *spec.ResourceMeta, installType ResourceInstallType, releaseNamespace string, mustTrackReadiness, skippedByPolicy bool) bool {
	if skippedByPolicy ||
		!res.DeleteOnFailed ||
		lo.Contains(res.ResourcePolicies, common.ResourcePolicySkipDelete) ||
		installType == ResourceInstallTypeNone ||
		!mustTrackReadiness {
		return false
	}

	if getMeta != nil {
		if err := resource.ValidateResourcePolicy(getMeta); err != nil {
			return false
		} else if lo.Contains(resource.ResourcePolicies(getMeta, releaseNamespace), common.ResourcePolicySkipDelete) {
			return false
		}
	}

	return true
}

func mustDeleteOnSuccessfulDeploy(localRes *resource.InstallableResource, getMeta *spec.ResourceMeta, installType ResourceInstallType, releaseNamespace string, skippedByPolicy bool) bool {
	if skippedByPolicy ||
		!localRes.DeleteOnSucceeded ||
		lo.Contains(localRes.ResourcePolicies, common.ResourcePolicySkipDelete) {
		return false
	}

	if getMeta != nil {
		if err := resource.ValidateResourcePolicy(getMeta); err != nil {
			return false
		} else if lo.Contains(resource.ResourcePolicies(getMeta, releaseNamespace), common.ResourcePolicySkipDelete) {
			return false
		}
	}

	if installType == ResourceInstallTypeNone {
		return getMeta != nil
	}

	return true
}

func mustTrackReadiness(res *resource.InstallableResource, resInstallType ResourceInstallType, exists, prevRelFailed, mustDeleteOnSuccessfulInstall, skippedByPolicy bool) bool {
	if skippedByPolicy ||
		spec.IsCRD(res.Unstruct.GroupVersionKind().GroupKind()) ||
		res.TrackTerminationMode == statestore.NonBlocking {
		return false
	}

	if resInstallType == ResourceInstallTypeNone {
		if exists && (prevRelFailed || mustDeleteOnSuccessfulInstall) {
			return true
		}

		return false
	}

	return true
}

func orphaned(meta *spec.ResourceMeta, releaseName, releaseNamespace string) bool {
	if _, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternReleaseName); !found || value != releaseName {
		return true
	}

	if _, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternReleaseNamespace); !found || value != releaseNamespace {
		return true
	}

	if _, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Labels, common.LabelKeyPatternManagedBy); !found || value != "Helm" {
		return true
	}

	return false
}

func poolRoutines(resourcesCount, totalResourcesCount, networkParallelism int) int {
	return lo.Max([]int{resourcesCount * networkParallelism / lo.Max([]int{totalResourcesCount, 1}), 1})
}

func removeUndesirableManagers(managedFields []v1.ManagedFieldsEntry, oursEntry v1.ManagedFieldsEntry, noRemoveManualChanges bool) (newManagedFields []v1.ManagedFieldsEntry, newOursEntry v1.ManagedFieldsEntry, changed bool) {
	oursFieldsByte := lo.Must(json.Marshal(oursEntry.FieldsV1))

	newOursEntry = oursEntry
	for _, managedField := range managedFields {
		if managedField.Subresource != oursEntry.Subresource {
			continue
		}

		fieldsByte := lo.Must(json.Marshal(managedField.FieldsV1))

		if managedField.Manager == common.DefaultFieldManager {
			if managedField.Operation == v1.ManagedFieldsOperationApply {
				continue
			}

			merged, mergeChanged := lo.Must2(util.MergeJSON(fieldsByte, oursFieldsByte))
			if mergeChanged {
				oursFieldsByte = merged
				lo.Must0(newOursEntry.FieldsV1.UnmarshalJSON(merged))
			}

			changed = true
		} else if (!noRemoveManualChanges && managedField.Manager == common.KubectlEditFieldManager) ||
			(featgate.FeatGateAdoptDeckhouseControllerFields.Enabled() && managedField.Manager == common.OldDeckhouseControllerManager) ||
			strings.HasPrefix(managedField.Manager, common.OldFieldManagerPrefix) {
			merged, mergeChanged := lo.Must2(util.MergeJSON(fieldsByte, oursFieldsByte))
			if mergeChanged {
				oursFieldsByte = merged
				lo.Must0(newOursEntry.FieldsV1.UnmarshalJSON(merged))
			}

			changed = true
		}
	}

	return newManagedFields, newOursEntry, changed
}

func resourceInstallType(ctx context.Context, localRes *resource.InstallableResource, getObj, dryApplyObj *unstructured.Unstructured, dryApplyErr error, extraRuntimeAnnotations, extraRuntimeLabels map[string]string, resourcePolicies []common.ResourcePolicy, diffPatches []*spec.CompiledPatch) (installType ResourceInstallType, skippedByPolicy bool, err error) {
	skipCreate := lo.Contains(resourcePolicies, common.ResourcePolicySkipCreate)
	skipUpdate := lo.Contains(resourcePolicies, common.ResourcePolicySkipUpdate)
	skipRecreate := lo.Contains(resourcePolicies, common.ResourcePolicySkipRecreate)

	if getObj == nil {
		if skipCreate {
			return ResourceInstallTypeNone, true, nil
		}

		return ResourceInstallTypeCreate, false, nil
	}

	isImmutable := dryApplyErr != nil && kube.IsImmutableErr(dryApplyErr)

	if skipRecreate && (localRes.Recreate || (isImmutable && (localRes.RecreateOnImmutable || !localRes.Recreate))) {
		return ResourceInstallTypeNone, true, nil
	}

	if isImmutable && !localRes.Recreate && !localRes.RecreateOnImmutable {
		return "", false, fmt.Errorf("immutable fields change in resource %q, but recreation is not requested: %w", localRes.IDHuman(), dryApplyErr)
	}

	if localRes.Recreate || (isImmutable && localRes.RecreateOnImmutable) {
		return ResourceInstallTypeRecreate, false, nil
	}

	if dryApplyErr != nil {
		if skipCreate || skipUpdate {
			return ResourceInstallTypeNone, true, nil
		}

		return ResourceInstallTypeApply, false, nil
	}

	patchedGetObj := getObj

	patchedDryApplyObj := dryApplyObj
	if len(diffPatches) > 0 {
		// getObj is non-nil here and carries the resource's true namespace, which is
		// empty only for genuinely cluster-scoped resources (unlike the blanked
		// ResourceMeta.Namespace), so it is the authoritative value for the
		// namespace selector dimension.
		namespace := getObj.GetNamespace()

		if patchedGetObj, err = spec.ApplyPatches(ctx, diffPatches, localRes.ResourceMeta, namespace, getObj, spec.ApplyPatchesOptions{DiffSide: "live"}); err != nil {
			return "", false, fmt.Errorf("apply diff patches to live version of resource %q: %w", localRes.IDHuman(), err)
		}

		if patchedDryApplyObj, err = spec.ApplyPatches(ctx, diffPatches, localRes.ResourceMeta, namespace, dryApplyObj, spec.ApplyPatchesOptions{DiffSide: "dry-apply"}); err != nil {
			return "", false, fmt.Errorf("apply diff patches to dry-apply version of resource %q: %w", localRes.IDHuman(), err)
		}
	}

	diffableGetObj := spec.CleanUnstruct(patchedGetObj, spec.CleanUnstructOptions{
		CleanHelmShAnnos: true,
		CleanWerfIoAnnos: true,
		CleanRuntimeData: true,
		CleanAnnotations: extraRuntimeAnnotations,
		CleanLabels:      extraRuntimeLabels,
	})

	diffableDryApplyObj := spec.CleanUnstruct(patchedDryApplyObj, spec.CleanUnstructOptions{
		CleanHelmShAnnos: true,
		CleanWerfIoAnnos: true,
		CleanRuntimeData: true,
		CleanAnnotations: extraRuntimeAnnotations,
		CleanLabels:      extraRuntimeLabels,
	})

	if patch, err := jsondiff.Compare(diffableGetObj, diffableDryApplyObj); err != nil {
		return "", false, fmt.Errorf("compare live and dry-apply versions of resource %q: %w", localRes.IDHuman(), err)
	} else if len(patch) > 0 {
		if skipUpdate {
			return ResourceInstallTypeNone, true, nil
		}

		log.FromContext(ctx).Trace(ctx, "Get/DryApply patch for %q: %s", localRes.IDHuman(), patch.String())

		return ResourceInstallTypeUpdate, false, nil
	}

	return ResourceInstallTypeNone, false, nil
}

func stageDeleteOnSuccessfulInstall(shouldDelete bool, installStg common.Stage) common.Stage {
	if !shouldDelete {
		return ""
	}

	switch installStg {
	case common.StagePreInstall:
		return common.StagePreUninstall
	case common.StageInstall:
		return common.StageUninstall
	case common.StagePostInstall:
		return common.StagePostUninstall
	case common.StagePostPostInstall:
		return common.StagePostPostUninstall
	default:
		panic("unexpected resource install stage")
	}
}
