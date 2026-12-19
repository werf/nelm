package plan

import (
	"context"
	"fmt"
	"sort"

	"github.com/goccy/go-yaml"
	"github.com/gookit/color"
	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/werf/nelm/v2/pkg/common"
	"github.com/werf/nelm/v2/pkg/resource"
	"github.com/werf/nelm/v2/pkg/resource/spec"
	"github.com/werf/nelm/v2/pkg/util"
)

const (
	HiddenInsignificantChanges = "<hidden insignificant changes>"
	HiddenVerboseCRDChanges    = "<hidden verbose CRD changes>"
)

type ResourceChange struct {
	// Any operations on the resource after the initial one.
	ExtraOperations []string `json:"extraOperations"`
	// The reason for the change.
	Reason       string                     `json:"reason"`
	ResourceMeta *spec.ResourceMeta         `json:"resourceMeta"`
	Type         string                     `json:"type"`
	TypeStyle    color.Style                `json:"typeStyle"`
	Before       *unstructured.Unstructured `json:"before"`
	After        *unstructured.Unstructured `json:"after"`
}

func (c *ResourceChange) UDiff(opts common.ResourceDiffOptions) (string, error) {
	sensitiveInfo := resource.GetSensitiveInfo(c.ResourceMeta.GroupVersionKind.GroupKind(), c.ResourceMeta.Annotations)

	var uDiff string

	if spec.IsCRD(c.ResourceMeta.GroupVersionKind.GroupKind()) &&
		!opts.ShowVerboseCRDDiffs &&
		(c.Before == nil || c.After == nil) {
		uDiff = HiddenVerboseCRDChanges
	} else {
		var (
			oldObjManifest string
			newObjManifest string
		)

		if c.Before != nil {
			oldUnstructClean := cleanUnstruct(c.Before, sensitiveInfo, opts)

			if oldObjByte, err := yaml.MarshalContext(context.TODO(), oldUnstructClean.Object, yaml.UseLiteralStyleIfMultiline(true)); err != nil {
				return "", fmt.Errorf("marshal old unstruct to yaml: %w", err)
			} else {
				oldObjManifest = string(oldObjByte)
			}
		}

		if c.After != nil {
			newUnstructClean := cleanUnstruct(c.After, sensitiveInfo, opts)

			if newObjByte, err := yaml.MarshalContext(context.TODO(), newUnstructClean.Object, yaml.UseLiteralStyleIfMultiline(true)); err != nil {
				return "", fmt.Errorf("marshal new unstruct to yaml: %w", err)
			} else {
				newObjManifest = string(newObjByte)
			}
		}

		uDiff = util.ColoredUnifiedDiff(oldObjManifest, newObjManifest, opts.DiffContextLines)
	}

	if uDiff == "" {
		uDiff = HiddenInsignificantChanges
	}

	return uDiff, nil
}

type CalculatePlannedChangesOptions struct {
	PlanDisplayPatches []*spec.CompiledPatch
}

// Calculate planned changes for informational purposes. Doesn't need the full plan, just having
// Installable/DeletableResourceInfos is enough. Returns the structured result and shouldn't decide
// on how to present this data.
func CalculatePlannedChanges(ctx context.Context, installableInfos []*InstallableResourceInfo, deletableInfos []*DeletableResourceInfo, opts CalculatePlannedChangesOptions) ([]*ResourceChange, error) {
	instInfosByIter := groupInstInfosByIter(installableInfos)

	instChanges, err := buildInstChanges(instInfosByIter)
	if err != nil {
		return nil, fmt.Errorf("build installable resource changes: %w", err)
	}

	sort.SliceStable(deletableInfos, func(i, j int) bool {
		return spec.ResourceMetaSortHandler(deletableInfos[i].ResourceMeta, deletableInfos[j].ResourceMeta)
	})

	delChanges, err := buildDelChanges(deletableInfos)
	if err != nil {
		return nil, fmt.Errorf("build deletable resource changes: %w", err)
	}

	changes := instChanges
	changes = append(changes, delChanges...)

	if len(opts.PlanDisplayPatches) == 0 {
		return changes, nil
	}

	for _, change := range changes {
		if err := applyPlanDisplayPatches(ctx, change, opts.PlanDisplayPatches); err != nil {
			return nil, fmt.Errorf("apply plan display patches to resource %q: %w", change.ResourceMeta.IDHuman(), err)
		}
	}

	return changes, nil
}

func applyPlanDisplayPatches(ctx context.Context, change *ResourceChange, patches []*spec.CompiledPatch) error {
	var namespace string
	if change.Before != nil {
		namespace = change.Before.GetNamespace()
	} else if change.After != nil {
		namespace = change.After.GetNamespace()
	}

	if change.Before != nil {
		before, err := spec.ApplyPatches(ctx, patches, change.ResourceMeta, namespace, change.Before, spec.ApplyPatchesOptions{
			DiffSide:  "current",
			PatchKind: "plan display",
		})
		if err != nil {
			return fmt.Errorf("apply patches to current version of resource: %w", err)
		}

		change.Before = before
	}

	if change.After != nil {
		after, err := spec.ApplyPatches(ctx, patches, change.ResourceMeta, namespace, change.After, spec.ApplyPatchesOptions{
			DiffSide:  "new",
			PatchKind: "plan display",
		})
		if err != nil {
			return fmt.Errorf("apply patches to new version of resource: %w", err)
		}

		change.After = after
	}

	return nil
}

func buildDelChanges(delInfos []*DeletableResourceInfo) ([]*ResourceChange, error) {
	var changes []*ResourceChange
	for _, info := range delInfos {
		if !info.MustDelete {
			continue
		}

		change, err := buildResourceChange(info.ResourceMeta, info.GetResult, nil, false, "delete", color.Style{color.Bold, color.Red})
		if err != nil {
			return nil, fmt.Errorf("build resource change for delete: %w", err)
		}

		changes = append(changes, change)
	}

	return changes, nil
}

func buildInstChanges(instInfosByIter [][]*InstallableResourceInfo) ([]*ResourceChange, error) {
	var changes []*ResourceChange
	for iter, instInfos := range instInfosByIter {
		if iter == 0 {
			for _, info := range instInfos {
				var change *ResourceChange
				switch info.MustInstall {
				case ResourceInstallTypeCreate:
					var err error

					change, err = buildResourceChange(info.ResourceMeta, nil, info.LocalResource.Unstruct, info.MustDeleteOnSuccessfulInstall, "create", color.Style{color.Bold, color.Green})
					if err != nil {
						return nil, fmt.Errorf("build resource change for create: %w", err)
					}
				case ResourceInstallTypeRecreate:
					var err error

					change, err = buildResourceChange(info.ResourceMeta, nil, info.LocalResource.Unstruct, info.MustDeleteOnSuccessfulInstall, "recreate", color.Style{color.Bold, color.LightGreen})
					if err != nil {
						return nil, fmt.Errorf("build resource change for recreate: %w", err)
					}
				case ResourceInstallTypeUpdate:
					var err error

					change, err = buildResourceChange(info.ResourceMeta, info.GetResult, info.DryApplyResult, info.MustDeleteOnSuccessfulInstall, "update", color.Style{color.Bold, color.Yellow})
					if err != nil {
						return nil, fmt.Errorf("build resource change for update: %w", err)
					}
				case ResourceInstallTypeApply:
					var err error

					change, err = buildResourceChange(info.ResourceMeta, nil, info.LocalResource.Unstruct, info.MustDeleteOnSuccessfulInstall, "blind apply", color.Style{color.Bold, color.LightYellow})
					if err != nil {
						return nil, fmt.Errorf("build resource change for blind apply: %w", err)
					}

					if info.DryApplyErr != nil {
						change.Reason = fmt.Sprintf("error: %s", info.DryApplyErr)
					}
				case ResourceInstallTypeNone:
					continue
				default:
					panic("unexpected resource must install condition")
				}

				changes = append(changes, change)
			}
		} else {
			for _, info := range instInfos {
				change, found := lo.Find(changes, func(change *ResourceChange) bool {
					return change.ResourceMeta.ID() == info.ID() && info.Iteration == iter-1
				})
				if !found {
					continue
				}

				switch info.MustInstall {
				case ResourceInstallTypeCreate:
					change.ExtraOperations = append(change.ExtraOperations, "create")
				case ResourceInstallTypeRecreate:
					change.ExtraOperations = append(change.ExtraOperations, "recreate")
				case ResourceInstallTypeUpdate:
					change.ExtraOperations = append(change.ExtraOperations, "update")
				case ResourceInstallTypeApply:
					change.ExtraOperations = append(change.ExtraOperations, "blind apply")
				case ResourceInstallTypeNone:
				default:
					panic("unexpected resource must install condition")
				}

				if info.MustDeleteOnSuccessfulInstall {
					change.ExtraOperations = append(change.ExtraOperations, "delete")
				}
			}
		}
	}

	return changes, nil
}

func buildResourceChange(resMeta *spec.ResourceMeta, oldUnstruct, newUnstruct *unstructured.Unstructured, deleteAfter bool, opType string, opTypeStyle color.Style) (*ResourceChange, error) {
	var extraOps []string

	if deleteAfter {
		extraOps = append(extraOps, "delete")
	}

	return &ResourceChange{
		After:           newUnstruct,
		Before:          oldUnstruct,
		ExtraOperations: extraOps,
		ResourceMeta:    resMeta,
		Type:            opType,
		TypeStyle:       opTypeStyle,
	}, nil
}

func cleanUnstruct(unstruct *unstructured.Unstructured, sensitiveInfo resource.SensitiveInfo, opts common.ResourceDiffOptions) *unstructured.Unstructured {
	var unstructClean *unstructured.Unstructured
	if sensitiveInfo.IsSensitive && !opts.ShowSensitiveDiffs {
		unstructClean = resource.RedactSensitiveData(unstruct, sensitiveInfo.SensitivePaths)
	} else {
		unstructClean = unstruct
	}

	cleanUnstructOpts := spec.CleanUnstructOptions{
		CleanRuntimeData: true,
	}

	if !opts.ShowInsignificantDiffs {
		cleanUnstructOpts.CleanHelmShAnnos = true
		cleanUnstructOpts.CleanWerfIoAnnos = true
		cleanUnstructOpts.CleanManagedFields = true
	}

	unstructClean = spec.CleanUnstruct(unstructClean, cleanUnstructOpts)

	return unstructClean
}

func groupInstInfosByIter(installableInfos []*InstallableResourceInfo) [][]*InstallableResourceInfo {
	var instInfosByIter [][]*InstallableResourceInfo
	for _, instInfo := range installableInfos {
		if len(instInfosByIter) < instInfo.Iteration+1 {
			instInfosByIter = append(instInfosByIter, []*InstallableResourceInfo{})
		}

		instInfosByIter[instInfo.Iteration] = append(instInfosByIter[instInfo.Iteration], instInfo)
	}

	for _, instInfos := range instInfosByIter {
		sort.SliceStable(instInfos, func(i, j int) bool {
			return InstallableResourceInfoSortByMustInstallHandler(instInfos[i], instInfos[j])
		})
	}

	return instInfosByIter
}
