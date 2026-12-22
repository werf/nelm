package resource

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ohler55/ojg/jp"
	"github.com/samber/lo"
	corev1 "k8s.io/api/core/v1"
	apiv1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/werf/kubedog/pkg/dyntracker/statestore"
	"github.com/werf/nelm/v2/pkg/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/log"
	"github.com/werf/nelm/v2/pkg/resource/spec"
	"github.com/werf/nelm/v2/pkg/util"
)

func ResourcePolicies(meta *spec.ResourceMeta, releaseNamespace string) []common.ResourcePolicy {
	var policies []common.ResourcePolicy
	if _, value, ok := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternWerfResourcePolicy); ok {
		policies = parseResourcePolicies(value)
	} else if _, value, ok := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternResourcePolicy); ok {
		policies = parseResourcePolicies(value)
	}

	if spec.IsReleaseNamespace(meta.Name, meta.GroupVersionKind, releaseNamespace) && !lo.Contains(policies, common.ResourcePolicySkipDelete) {
		policies = append(policies, common.ResourcePolicySkipDelete)
	}

	return policies
}

// Whether changes to the resource can trigger a new release on their own. Anything but an exact
// "false" means true, since resources from previously stored releases were never validated.
func TriggersRelease(annotations map[string]string) bool {
	_, value, found := spec.FindAnnotationOrLabelByKeyPattern(annotations, common.AnnotationKeyPatternTriggersRelease)

	return !found || value != "false"
}

func ValidateResourcePolicy(meta *spec.ResourceMeta) error {
	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternWerfResourcePolicy); found {
		if value == "" {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-empty string value", value, key)
		}

		for _, policy := range strings.Split(value, ",") {
			policy = strings.TrimSpace(policy)
			if policy == "" {
				return fmt.Errorf("invalid value %q for annotation %q, one of the comma-separated values is empty", value, key)
			}

			switch common.ResourcePolicy(policy) {
			case common.ResourcePolicySkipCreate,
				common.ResourcePolicySkipUpdate,
				common.ResourcePolicySkipRecreate,
				common.ResourcePolicySkipDelete,
				common.ResourcePolicyKeep:
			default:
				return fmt.Errorf("invalid unknown value %q for annotation %q", policy, key)
			}
		}

		return nil
	}

	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternResourcePolicy); found {
		if value == "" {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-empty string value", value, key)
		}

		switch common.ResourcePolicy(value) {
		case common.ResourcePolicyKeep:
		default:
			return fmt.Errorf("invalid unknown value %q for annotation %q", value, key)
		}
	}

	return nil
}

func deleteOnFailed(meta *spec.ResourceMeta) bool {
	deletePolicies := deletePolicies(meta)

	return lo.Contains(deletePolicies, common.DeletePolicyFailed)
}

func deleteOnSucceeded(meta *spec.ResourceMeta) bool {
	deletePolicies := deletePolicies(meta)

	return lo.Contains(deletePolicies, common.DeletePolicySucceeded)
}

func deleteStages(meta *spec.ResourceMeta) map[common.On]common.Stage {
	_, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternDeleteOn)
	if !found {
		return nil
	}

	result := map[common.On]common.Stage{}
	for _, condition := range strings.Split(value, ",") {
		on, stage, ok := parseDeleteOnCondition(strings.TrimSpace(condition))
		if !ok {
			panic(fmt.Sprintf("unknown value %q for %s", value, common.AnnotationKeyHumanDeleteOn))
		}

		result[on] = stage
	}

	return result
}

func deployConditions(meta *spec.ResourceMeta, hasManualInternalDeps bool) map[common.On][]common.Stage {
	if conditions := deployConditionsForAnnotation(meta, common.AnnotationKeyPatternDeployOn); len(conditions) > 0 {
		if spec.IsCRD(meta.GroupVersionKind.GroupKind()) || spec.IsNamespace(meta.GroupVersionKind) {
			for on := range conditions {
				conditions[on] = []common.Stage{common.StagePrePreInstall}
			}
		}

		return conditions
	}

	if spec.IsHook(meta.Annotations) {
		if conditions := deployConditionsForAnnotation(meta, common.AnnotationKeyPatternHook); len(conditions) > 0 {
			if spec.IsCRD(meta.GroupVersionKind.GroupKind()) || spec.IsNamespace(meta.GroupVersionKind) {
				for on := range conditions {
					conditions[on] = []common.Stage{common.StagePrePreInstall}
				}
			}

			return conditions
		}
	}

	if spec.IsNamespace(meta.GroupVersionKind) {
		return map[common.On][]common.Stage{
			common.InstallOnInstall:  {common.StagePrePreInstall},
			common.InstallOnUpgrade:  {common.StagePrePreInstall},
			common.InstallOnRollback: {common.StagePrePreInstall},
		}
	}

	if spec.IsCRD(meta.GroupVersionKind.GroupKind()) {
		return map[common.On][]common.Stage{
			common.InstallOnInstall:  {common.StagePrePreInstall},
			common.InstallOnUpgrade:  {common.StagePrePreInstall},
			common.InstallOnRollback: {common.StagePrePreInstall},
		}
	}

	return map[common.On][]common.Stage{
		common.InstallOnInstall:  {common.StageInstall},
		common.InstallOnUpgrade:  {common.StageInstall},
		common.InstallOnRollback: {common.StageInstall},
	}
}

func manualDeleteDependencies(meta *spec.ResourceMeta, otherResMeta []*spec.ResourceMeta, releaseNamespace string) []*Dependency {
	deps := map[string]*Dependency{}

	if annotations, found := spec.FindAnnotationsOrLabelsByKeyPattern(meta.Annotations, common.AnnotationKeyPatternDeleteDependency); found {
		for key, value := range annotations {
			matches := common.AnnotationKeyPatternDeleteDependency.FindStringSubmatch(key)
			idSubexpIndex := common.AnnotationKeyPatternDeleteDependency.SubexpIndex("id")
			depID := matches[idSubexpIndex]
			properties := lo.Must(util.ParseProperties(context.TODO(), value))

			var depState common.ResourceState
			if s := properties["state"].(string); s != "" {
				depState = common.ResourceState(s)
			} else {
				depState = common.ResourceStateAbsent
			}

			dep := &Dependency{
				ResourceMatcher: dependencyMatcher(properties, releaseNamespace),
				ResourceState:   depState,
			}

			dep.External = isExternalDependency(dep.ResourceMatcher, otherResMeta, dependencyExternal(properties))

			if dep.External {
				dep.MinMatches = common.DefaultExternalDependencyMinMatches
				dep.MaxMatches = common.DefaultExternalDependencyMaxMatches
			}

			deps[depID] = dep
		}
	}

	return lo.Values(deps)
}

func manualDeployDependencies(meta *spec.ResourceMeta, otherResMeta []*spec.ResourceMeta, releaseNamespace string) []*Dependency {
	if spec.IsCRD(meta.GroupVersionKind.GroupKind()) {
		return nil
	}

	deps := map[string]*Dependency{}

	if annotations, found := spec.FindAnnotationsOrLabelsByKeyPattern(meta.Annotations, common.AnnotationKeyPatternDeployDependency); found {
		for key, value := range annotations {
			matches := common.AnnotationKeyPatternDeployDependency.FindStringSubmatch(key)
			idSubexpIndex := common.AnnotationKeyPatternDeployDependency.SubexpIndex("id")
			depID := matches[idSubexpIndex]
			properties := lo.Must(util.ParseProperties(context.TODO(), value))

			var depState common.ResourceState
			if s := properties["state"].(string); s != "" {
				depState = common.ResourceState(s)
			} else {
				depState = common.ResourceStatePresent
			}

			dep := &Dependency{
				ResourceMatcher: dependencyMatcher(properties, releaseNamespace),
				ResourceState:   depState,
			}

			dep.External = isExternalDependency(dep.ResourceMatcher, otherResMeta, dependencyExternal(properties))

			if dep.External {
				dep.MinMatches = common.DefaultExternalDependencyMinMatches
				dep.MaxMatches = common.DefaultExternalDependencyMaxMatches
			}

			deps[depID] = dep
		}
	}

	return lo.Values(deps)
}

func recreate(meta *spec.ResourceMeta) bool {
	deletePolicies := deletePolicies(meta)

	return lo.Contains(deletePolicies, common.DeletePolicyBeforeCreation)
}

func recreateOnImmutable(meta *spec.ResourceMeta) bool {
	deletePolicies := deletePolicies(meta)

	return lo.Contains(deletePolicies, common.DeletePolicyBeforeCreationIfImmutable)
}

func validateDeleteDependencies(meta *spec.ResourceMeta, otherResMeta []*spec.ResourceMeta, releaseNamespace string) error {
	if annotations, found := spec.FindAnnotationsOrLabelsByKeyPattern(meta.Annotations, common.AnnotationKeyPatternDeleteDependency); found {
		for key, value := range annotations {
			keyMatches := common.AnnotationKeyPatternDeleteDependency.FindStringSubmatch(key)
			if keyMatches == nil {
				return fmt.Errorf("invalid key for annotation %q", key)
			}

			idSubexpIndex := common.AnnotationKeyPatternDeleteDependency.SubexpIndex("id")
			if idSubexpIndex == -1 {
				return fmt.Errorf("invalid regexp pattern %q for annotation %q", common.AnnotationKeyPatternDeleteDependency.String(), key)
			}

			if len(keyMatches) < idSubexpIndex+1 {
				return fmt.Errorf("can't parse delete dependency id from annotation key %q", key)
			}

			if value == "" {
				return fmt.Errorf("invalid value %q for annotation %q, expected non-empty string value", value, key)
			}

			properties, err := util.ParseProperties(context.TODO(), value)
			if err != nil {
				return fmt.Errorf("invalid value %q for annotation %q: %w", value, key, err)
			}

			if !lo.Some(lo.Keys(properties), []string{"group", "version", "kind", "name", "namespace"}) {
				return fmt.Errorf("invalid value %q for annotation %q, target not specified", value, key)
			}

			if _, found := properties["state"]; !found {
				return fmt.Errorf(`invalid value %q for annotation %q, "state" property must be set`, value, key)
			}

			for propKey, propVal := range properties {
				switch propKey {
				case "group", "version", "kind", "name", "namespace":
					switch pv := propVal.(type) {
					case string:
						if pv == "" {
							return fmt.Errorf("invalid value %q for property %q, expected non-empty string value", pv, propKey)
						}
					case bool:
						return fmt.Errorf("invalid boolean value %t for property %q, expected string value", pv, propKey)
					default:
						panic(fmt.Sprintf("unexpected type %T for property %q", pv, propKey))
					}
				case "state":
					switch pv := propVal.(type) {
					case string:
						switch pv {
						case "absent":
						case "":
							return fmt.Errorf("invalid value %q for property %q, expected non-empty string value", pv, propKey)
						default:
							return fmt.Errorf("unknown value %q for property %q", pv, propKey)
						}
					case bool:
						return fmt.Errorf("invalid boolean value %t for property %q, expected string value", pv, propKey)
					default:
						panic(fmt.Sprintf("unexpected type %T for property %q", pv, propKey))
					}
				case "external":
					switch pv := propVal.(type) {
					case string:
						switch common.DependencyExternal(pv) {
						case common.DependencyExternalAuto, common.DependencyExternalTrue, common.DependencyExternalFalse:
						default:
							return fmt.Errorf("invalid value %q for property %q, expected %q, %q or %q", pv, propKey, common.DependencyExternalAuto, common.DependencyExternalTrue, common.DependencyExternalFalse)
						}
					case bool:
						return fmt.Errorf("invalid boolean value %t for property %q, expected string value", pv, propKey)
					default:
						panic(fmt.Sprintf("unexpected type %T for property %q", pv, propKey))
					}
				default:
					return fmt.Errorf("unknown property %q in value of annotation %q", propKey, key)
				}
			}

			matcher := dependencyMatcher(properties, releaseNamespace)

			if isExternalDependency(matcher, otherResMeta, dependencyExternal(properties)) {
				depID := keyMatches[idSubexpIndex]

				if len(matcher.Names) == 0 {
					return fmt.Errorf("external delete dependency %q must have \"name\" property set", depID)
				}

				if len(matcher.Kinds) == 0 {
					return fmt.Errorf("external delete dependency %q must have \"kind\" property set", depID)
				}

				if len(matcher.Versions) == 0 {
					return fmt.Errorf("external delete dependency %q must have \"version\" property set", depID)
				}
			}
		}
	}

	return nil
}

func validateDeleteOn(meta *spec.ResourceMeta) error {
	key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternDeleteOn)
	if !found {
		return nil
	}

	if value == "" {
		return fmt.Errorf("invalid value %q for annotation %q, expected non-empty string value", value, key)
	}

	conditionsByOn := map[common.On]string{}
	for _, condition := range strings.Split(value, ",") {
		condition = strings.TrimSpace(condition)
		if condition == "" {
			return fmt.Errorf("invalid value %q for annotation %q, one of the comma-separated values is empty", value, key)
		}

		on, _, ok := parseDeleteOnCondition(condition)
		if !ok {
			return fmt.Errorf("value %q for annotation %q is not supported", value, key)
		}

		if prevCondition, found := conditionsByOn[on]; found {
			return fmt.Errorf("invalid value %q for annotation %q, %q and %q can't be used together, only one stage per deploy type is allowed", value, key, prevCondition, condition)
		}

		conditionsByOn[on] = condition
	}

	return nil
}

func validateDeployDependencies(meta *spec.ResourceMeta, otherResMeta []*spec.ResourceMeta, releaseNamespace string) error {
	if annotations, found := spec.FindAnnotationsOrLabelsByKeyPattern(meta.Annotations, common.AnnotationKeyPatternDeployDependency); found {
		for key, value := range annotations {
			keyMatches := common.AnnotationKeyPatternDeployDependency.FindStringSubmatch(key)
			if keyMatches == nil {
				return fmt.Errorf("invalid key for annotation %q", key)
			}

			idSubexpIndex := common.AnnotationKeyPatternDeployDependency.SubexpIndex("id")
			if idSubexpIndex == -1 {
				return fmt.Errorf("invalid regexp pattern %q for annotation %q", common.AnnotationKeyPatternDeployDependency.String(), key)
			}

			if len(keyMatches) < idSubexpIndex+1 {
				return fmt.Errorf("can't parse deploy dependency id from annotation key %q", key)
			}

			if value == "" {
				return fmt.Errorf("invalid value %q for annotation %q, expected non-empty string value", value, key)
			}

			properties, err := util.ParseProperties(context.TODO(), value)
			if err != nil {
				return fmt.Errorf("invalid value %q for annotation %q: %w", value, key, err)
			}

			if !lo.Some(lo.Keys(properties), []string{"group", "version", "kind", "name", "namespace"}) {
				return fmt.Errorf("invalid value %q for annotation %q, target not specified", value, key)
			}

			if _, found := properties["state"]; !found {
				return fmt.Errorf(`invalid value %q for annotation %q, "state" property must be set`, value, key)
			}

			for propKey, propVal := range properties {
				switch propKey {
				case "group", "version", "kind", "name", "namespace":
					switch pv := propVal.(type) {
					case string:
						if pv == "" {
							return fmt.Errorf("invalid value %q for property %q, expected non-empty string value", pv, propKey)
						}
					case bool:
						return fmt.Errorf("invalid boolean value %t for property %q, expected string value", pv, propKey)
					default:
						panic(fmt.Sprintf("unexpected type %T for property %q", pv, propKey))
					}
				case "state":
					switch pv := propVal.(type) {
					case string:
						switch pv {
						case "present", "ready":
						case "":
							return fmt.Errorf("invalid value %q for property %q, expected non-empty string value", pv, propKey)
						default:
							return fmt.Errorf("unknown value %q for property %q", pv, propKey)
						}
					case bool:
						return fmt.Errorf("invalid boolean value %t for property %q, expected string value", pv, propKey)
					default:
						panic(fmt.Sprintf("unexpected type %T for property %q", pv, propKey))
					}
				case "external":
					switch pv := propVal.(type) {
					case string:
						switch common.DependencyExternal(pv) {
						case common.DependencyExternalAuto, common.DependencyExternalTrue, common.DependencyExternalFalse:
						default:
							return fmt.Errorf("invalid value %q for property %q, expected %q, %q or %q", pv, propKey, common.DependencyExternalAuto, common.DependencyExternalTrue, common.DependencyExternalFalse)
						}
					case bool:
						return fmt.Errorf("invalid boolean value %t for property %q, expected string value", pv, propKey)
					default:
						panic(fmt.Sprintf("unexpected type %T for property %q", pv, propKey))
					}
				default:
					return fmt.Errorf("unknown property %q in value of annotation %q", propKey, key)
				}
			}

			matcher := dependencyMatcher(properties, releaseNamespace)

			if isExternalDependency(matcher, otherResMeta, dependencyExternal(properties)) {
				depID := keyMatches[idSubexpIndex]

				if len(matcher.Names) == 0 {
					return fmt.Errorf("external deploy dependency %q must have \"name\" property set", depID)
				}

				if len(matcher.Kinds) == 0 {
					return fmt.Errorf("external deploy dependency %q must have \"kind\" property set", depID)
				}

				if len(matcher.Versions) == 0 {
					return fmt.Errorf("external deploy dependency %q must have \"version\" property set", depID)
				}
			}
		}
	}

	return nil
}

func warnDependencyFallbacks(ctx context.Context, resSpecs []*spec.ResourceSpec, releaseNamespace string, deployResourceIDs map[string]struct{}, warned map[[2]string]struct{}) {
	for _, resSpec := range resSpecs {
		var otherResMeta []*spec.ResourceMeta

		for _, pattern := range []*regexp.Regexp{common.AnnotationKeyPatternDeployDependency, common.AnnotationKeyPatternDeleteDependency} {
			if pattern == common.AnnotationKeyPatternDeployDependency {
				if _, willDeploy := deployResourceIDs[resSpec.ID()]; !willDeploy || spec.IsCRD(resSpec.GroupVersionKind.GroupKind()) {
					continue
				}
			}

			annotations, _ := spec.FindAnnotationsOrLabelsByKeyPattern(resSpec.Annotations, pattern)
			for key, value := range annotations {
				properties := lo.Must(util.ParseProperties(context.TODO(), value))
				if properties["external"] != nil || dependencyExternal(properties) != common.DependencyExternalFalse {
					continue
				}

				if otherResMeta == nil {
					otherResMeta = lo.Map(lo.Without(resSpecs, resSpec), func(other *spec.ResourceSpec, _ int) *spec.ResourceMeta {
						return other.ResourceMeta
					})
				}

				if !isExternalDependency(dependencyMatcher(properties, releaseNamespace), otherResMeta, common.DependencyExternalAuto) {
					continue
				}

				warningKey := [2]string{resSpec.ID(), key}
				if _, found := warned[warningKey]; found {
					continue
				}

				warned[warningKey] = struct{}{}

				log.Default.Warn(ctx, "annotation %q in resource %q is treated as internal because name, kind or version is missing; no matching resource was found in the release; set external=false for an internal dependency or specify name, kind and version for an external dependency", key, resSpec.IDHuman())
			}
		}
	}
}

func defaultReplicasOnCreation(meta *spec.ResourceMeta, releaseNamespace string) *int {
	_, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternReplicasOnCreation)
	if !found {
		return nil
	}

	return lo.ToPtr(lo.Must(strconv.Atoi(value)))
}

func deletePolicies(meta *spec.ResourceMeta) []common.DeletePolicy {
	var deletePolicies []common.DeletePolicy
	if spec.IsHook(meta.Annotations) {
		_, hookDeletePolicies, hookDeletePoliciesFound := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternHookDeletePolicy)

		_, generalDeletePolicies, generalDeletePoliciesFound := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternDeletePolicy)

		if !hookDeletePoliciesFound && !generalDeletePoliciesFound {
			deletePolicies = append(deletePolicies, common.DeletePolicyBeforeCreation)
		} else if generalDeletePoliciesFound {
			for _, deletePolicy := range strings.Split(generalDeletePolicies, ",") {
				deletePolicy = strings.TrimSpace(deletePolicy)
				deletePolicies = append(deletePolicies, common.DeletePolicy(deletePolicy))
			}
		} else {
			for _, deletePolicy := range strings.Split(hookDeletePolicies, ",") {
				deletePolicy = strings.TrimSpace(deletePolicy)

				switch deletePolicy {
				case string(helmrelease.HookSucceeded):
					deletePolicies = append(deletePolicies, common.DeletePolicySucceeded)
				case string(helmrelease.HookFailed):
					deletePolicies = append(deletePolicies, common.DeletePolicyFailed)
				case string(helmrelease.HookBeforeHookCreation):
					deletePolicies = append(deletePolicies, common.DeletePolicyBeforeCreation)
				}
			}
		}
	} else {
		if _, generalDeletePolicies, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternDeletePolicy); found {
			for _, deletePolicy := range strings.Split(generalDeletePolicies, ",") {
				deletePolicy = strings.TrimSpace(deletePolicy)
				deletePolicies = append(deletePolicies, common.DeletePolicy(deletePolicy))
			}
		}

		if len(deletePolicies) == 0 {
			if meta.GroupVersionKind.GroupKind() == (schema.GroupKind{Kind: "Job", Group: "batch"}) {
				deletePolicies = append(deletePolicies, common.DeletePolicyBeforeCreationIfImmutable)
			}
		}
	}

	return deletePolicies
}

func deletePropagation(meta *spec.ResourceMeta, defaultDeletePropagation apiv1.DeletionPropagation) apiv1.DeletionPropagation {
	if _, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternDeletePropagation); found {
		return apiv1.DeletionPropagation(value)
	}

	if defaultDeletePropagation != "" {
		return defaultDeletePropagation
	}

	return common.DefaultDeletePropagation
}

func dependencyExternal(properties map[string]any) common.DependencyExternal {
	if external := properties["external"]; external != nil {
		return common.DependencyExternal(external.(string))
	}

	if properties["name"] == nil || properties["kind"] == nil || properties["version"] == nil {
		return common.DependencyExternalFalse
	}

	return common.DefaultDependencyExternal
}

func dependencyMatcher(properties map[string]any, releaseNamespace string) *spec.ResourceMatcher {
	var depNames []string
	if depName, found := properties["name"]; found {
		depNames = []string{depName.(string)}
	}

	var depNamespaces []string
	if depNamespace, found := properties["namespace"]; found {
		ns := depNamespace.(string)
		if ns == releaseNamespace {
			ns = ""
		}

		depNamespaces = []string{ns}
	}

	var depGroups []string
	if depGroup, found := properties["group"]; found {
		depGroups = []string{depGroup.(string)}
	}

	var depVersions []string
	if depVersion, found := properties["version"]; found {
		depVersions = []string{depVersion.(string)}
	}

	var depKinds []string
	if depKind, found := properties["kind"]; found {
		depKinds = []string{depKind.(string)}
	}

	return &spec.ResourceMatcher{
		Names:      depNames,
		Namespaces: depNamespaces,
		Groups:     depGroups,
		Versions:   depVersions,
		Kinds:      depKinds,
	}
}

func deployConditionsForAnnotation(meta *spec.ResourceMeta, annoPattern *regexp.Regexp) map[common.On][]common.Stage {
	key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, annoPattern)
	if !found {
		return nil
	}

	valConditions := lo.Map(strings.Split(value, ","), func(p string, _ int) string {
		return strings.TrimSpace(p)
	})

	result := map[common.On][]common.Stage{}
	for _, valCondition := range valConditions {
		switch valCondition {
		case string(helmrelease.HookPreInstall):
			result[common.InstallOnInstall] = append(result[common.InstallOnInstall], common.StagePreInstall)
		case string(helmrelease.HookPostInstall):
			result[common.InstallOnInstall] = append(result[common.InstallOnInstall], common.StagePostInstall)
		case string(helmrelease.HookPreUpgrade):
			result[common.InstallOnUpgrade] = append(result[common.InstallOnUpgrade], common.StagePreInstall)
		case string(helmrelease.HookPostUpgrade):
			result[common.InstallOnUpgrade] = append(result[common.InstallOnUpgrade], common.StagePostInstall)
		case string(helmrelease.HookPreRollback):
			result[common.InstallOnRollback] = append(result[common.InstallOnRollback], common.StagePreInstall)
		case string(helmrelease.HookPostRollback):
			result[common.InstallOnRollback] = append(result[common.InstallOnRollback], common.StagePostInstall)
		case string(helmrelease.HookPreDelete):
			result[common.InstallOnDelete] = append(result[common.InstallOnDelete], common.StagePreInstall)
		case string(helmrelease.HookPostDelete):
			result[common.InstallOnDelete] = append(result[common.InstallOnDelete], common.StagePostInstall)
		case string(helmrelease.HookTest), "test-success":
			result[common.InstallOnTest] = append(result[common.InstallOnTest], common.StageInstall)
		case string(common.InstallOnInstall):
			result[common.InstallOnInstall] = append(result[common.InstallOnInstall], common.StageInstall)
		case string(common.InstallOnUpgrade):
			result[common.InstallOnUpgrade] = append(result[common.InstallOnUpgrade], common.StageInstall)
		case string(common.InstallOnRollback):
			result[common.InstallOnRollback] = append(result[common.InstallOnRollback], common.StageInstall)
		case string(common.InstallOnDelete):
			result[common.InstallOnDelete] = append(result[common.InstallOnDelete], common.StageInstall)
		default:
			panic(fmt.Sprintf("unknown value %q for %s", value, key))
		}
	}

	for on := range result {
		sort.SliceStable(result[on], func(i, j int) bool {
			return common.StagesSortHandler(result[on][i], result[on][j])
		})
	}

	return result
}

func failMode(meta *spec.ResourceMeta) statestore.FailMode {
	_, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternFailMode)
	if !found {
		return statestore.FailWholeDeployProcessImmediately
	}

	return statestore.FailMode(value)
}

func failuresAllowed(unstruct *unstructured.Unstructured) int {
	gk := unstruct.GroupVersionKind().GroupKind()

	if gk == (schema.GroupKind{Group: "batch", Kind: "Job"}) {
		return 0
	}

	if restartPolicy, found, err := unstructured.NestedString(unstruct.UnstructuredContent(), "spec", "template", "spec", "restartPolicy"); err == nil && found && restartPolicy == string(corev1.RestartPolicyNever) {
		return 0
	}

	var failuresAllowed int

	_, value, found := spec.FindAnnotationOrLabelByKeyPattern(unstruct.GetAnnotations(), common.AnnotationKeyPatternFailuresAllowedPerReplica)
	if found {
		failuresAllowed = lo.Must(strconv.Atoi(value))
	} else {
		switch gk {
		case schema.GroupKind{Group: "apps", Kind: "Deployment"},
			schema.GroupKind{Group: "extensions", Kind: "Deployment"},
			schema.GroupKind{Group: "apps", Kind: "DaemonSet"},
			schema.GroupKind{Group: "extensions", Kind: "DaemonSet"},
			schema.GroupKind{Group: "flagger.app", Kind: "Canary"},
			schema.GroupKind{Group: "apps", Kind: "StatefulSet"}:
			failuresAllowed = 1
		default:
			return 0
		}
	}

	if replicas, found, err := unstructured.NestedInt64(unstruct.UnstructuredContent(), "spec", "replicas"); err == nil && found {
		failuresAllowed = int(replicas) * failuresAllowed
	}

	return failuresAllowed
}

func ignoreReadinessProbeFailsForContainers(meta *spec.ResourceMeta) map[string]time.Duration {
	annotations, found := spec.FindAnnotationsOrLabelsByKeyPattern(meta.Annotations, common.AnnotationKeyPatternIgnoreReadinessProbeFailsFor)
	if !found {
		return nil
	}

	durationByContainer := map[string]time.Duration{}
	for key, value := range annotations {
		keyMatches := common.AnnotationKeyPatternIgnoreReadinessProbeFailsFor.FindStringSubmatch(key)
		containerSubexpIndex := common.AnnotationKeyPatternIgnoreReadinessProbeFailsFor.SubexpIndex("container")
		container := keyMatches[containerSubexpIndex]
		duration := lo.Must(time.ParseDuration(value))
		durationByContainer[container] = duration
	}

	return durationByContainer
}

func isExternalDependency(matcher *spec.ResourceMatcher, otherResMeta []*spec.ResourceMeta, external common.DependencyExternal) bool {
	switch external {
	case common.DependencyExternalAuto:
		matched := lo.Filter(otherResMeta, func(resMeta *spec.ResourceMeta, _ int) bool {
			return matcher.Match(resMeta)
		})

		return len(matched) == 0
	case common.DependencyExternalTrue:
		return true
	case common.DependencyExternalFalse:
		return false
	default:
		panic(fmt.Sprintf("unexpected external dependency value: %q", external))
	}
}

func logRegex(meta *spec.ResourceMeta) *regexp.Regexp {
	_, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternLogRegex)
	if !found {
		return nil
	}

	return regexp.MustCompile(value)
}

func logRegexesForContainers(meta *spec.ResourceMeta) map[string]*regexp.Regexp {
	annotations, found := spec.FindAnnotationsOrLabelsByKeyPattern(meta.Annotations, common.AnnotationKeyPatternLogRegexFor)
	if !found {
		return nil
	}

	regexByContainer := map[string]*regexp.Regexp{}
	for key, value := range annotations {
		keyMatches := common.AnnotationKeyPatternLogRegexFor.FindStringSubmatch(key)
		containerSubexpIndex := common.AnnotationKeyPatternLogRegexFor.SubexpIndex("container")
		container := keyMatches[containerSubexpIndex]
		regexByContainer[container] = regexp.MustCompile(value)
	}

	return regexByContainer
}

func noActivityTimeout(meta *spec.ResourceMeta) time.Duration {
	_, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternNoActivityTimeout)
	if !found {
		return 4 * time.Minute
	}

	return lo.Must(time.ParseDuration(value))
}

func ownership(meta *spec.ResourceMeta, releaseNamespace string, storeAs common.StoreAs) common.Ownership {
	if spec.IsReleaseNamespace(meta.Name, meta.GroupVersionKind, releaseNamespace) ||
		storeAs == common.StoreAsNone {
		return common.OwnershipAnyone
	}

	if _, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternOwnership); found {
		return common.Ownership(value)
	}

	if spec.IsHook(meta.Annotations) {
		return common.OwnershipAnyone
	}

	switch storeAs {
	case common.StoreAsHook:
		return common.OwnershipAnyone
	case common.StoreAsRegular:
		return common.OwnershipRelease
	default:
		panic("unexpected storeAs value")
	}
}

func parseDeleteOnCondition(condition string) (common.On, common.Stage, bool) {
	switch condition {
	case string(helmrelease.HookPreInstall):
		return common.InstallOnInstall, common.StagePreUninstall, true
	case string(common.InstallOnInstall):
		return common.InstallOnInstall, common.StageUninstall, true
	case string(helmrelease.HookPostInstall):
		return common.InstallOnInstall, common.StagePostUninstall, true
	case string(helmrelease.HookPreUpgrade):
		return common.InstallOnUpgrade, common.StagePreUninstall, true
	case string(common.InstallOnUpgrade):
		return common.InstallOnUpgrade, common.StageUninstall, true
	case string(helmrelease.HookPostUpgrade):
		return common.InstallOnUpgrade, common.StagePostUninstall, true
	case string(helmrelease.HookPreRollback):
		return common.InstallOnRollback, common.StagePreUninstall, true
	case string(common.InstallOnRollback):
		return common.InstallOnRollback, common.StageUninstall, true
	case string(helmrelease.HookPostRollback):
		return common.InstallOnRollback, common.StagePostUninstall, true
	case string(helmrelease.HookPreDelete):
		return common.InstallOnDelete, common.StagePreUninstall, true
	case string(common.InstallOnDelete):
		return common.InstallOnDelete, common.StageUninstall, true
	case string(helmrelease.HookPostDelete):
		return common.InstallOnDelete, common.StagePostUninstall, true
	default:
		return "", "", false
	}
}

func parseResourcePolicies(value string) []common.ResourcePolicy {
	var policies []common.ResourcePolicy
	for _, p := range strings.Split(value, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}

		policy := common.ResourcePolicy(p)
		if policy == common.ResourcePolicyKeep {
			policy = common.ResourcePolicySkipDelete
		}

		policies = append(policies, policy)
	}

	return policies
}

func showLogsOnlyForContainers(meta *spec.ResourceMeta) []string {
	_, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternShowLogsOnlyForContainers)
	if !found {
		return nil
	}

	var containers []string
	for _, container := range strings.Split(value, ",") {
		container = strings.TrimSpace(container)
		containers = append(containers, strings.TrimSpace(container))
	}

	return containers
}

func showLogsOnlyForNumberOfReplicas(meta *spec.ResourceMeta) int {
	_, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternShowLogsOnlyForNumberOfReplicas)
	if !found {
		return 1
	}

	return lo.Must(strconv.Atoi(value))
}

func showServiceMessages(meta *spec.ResourceMeta) bool {
	_, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternShowServiceMessages)
	if !found {
		return false
	}

	return lo.Must(strconv.ParseBool(value))
}

func skipLogRegex(meta *spec.ResourceMeta) *regexp.Regexp {
	_, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternLogRegexSkip)
	if !found {
		return nil
	}

	return regexp.MustCompile(value)
}

func skipLogRegexesForContainers(meta *spec.ResourceMeta) map[string]*regexp.Regexp {
	annotations, found := spec.FindAnnotationsOrLabelsByKeyPattern(meta.Annotations, common.AnnotationKeyPatternSkipLogRegexFor)
	if !found {
		return nil
	}

	regexByContainer := map[string]*regexp.Regexp{}
	for key, value := range annotations {
		keyMatches := common.AnnotationKeyPatternSkipLogRegexFor.FindStringSubmatch(key)
		containerSubexpIndex := common.AnnotationKeyPatternSkipLogRegexFor.SubexpIndex("container")
		container := keyMatches[containerSubexpIndex]
		regexByContainer[container] = regexp.MustCompile(value)
	}

	return regexByContainer
}

func skipLogs(meta *spec.ResourceMeta, noPodLogs bool) bool {
	if noPodLogs {
		return true
	}

	_, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternSkipLogs)
	if !found {
		return false
	}

	return lo.Must(strconv.ParseBool(value))
}

func skipLogsForContainers(meta *spec.ResourceMeta) []string {
	_, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternSkipLogsForContainers)
	if !found {
		return nil
	}

	var containers []string
	for _, container := range strings.Split(value, ",") {
		container = strings.TrimSpace(container)
		containers = append(containers, strings.TrimSpace(container))
	}

	return containers
}

func trackTerminationMode(meta *spec.ResourceMeta) statestore.TrackTerminationMode {
	_, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternTrackTerminationMode)
	if !found {
		return statestore.WaitUntilResourceReady
	}

	return statestore.TrackTerminationMode(value)
}

func validateDeletePolicy(meta *spec.ResourceMeta) error {
	annotations := meta.Annotations

	if spec.IsHook(annotations) {
		if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(annotations, common.AnnotationKeyPatternHookDeletePolicy); found && value != "" {
			for _, hookDeletePolicy := range strings.Split(value, ",") {
				hookDeletePolicy = strings.TrimSpace(hookDeletePolicy)
				if hookDeletePolicy == "" {
					return fmt.Errorf("invalid value %q for annotation %q, one of the comma-separated values is empty", value, key)
				}

				switch hookDeletePolicy {
				case string(helmrelease.HookSucceeded),
					string(helmrelease.HookFailed),
					string(helmrelease.HookBeforeHookCreation):
				default:
					return fmt.Errorf("value %q for annotation %q is not supported", value, key)
				}
			}
		}
	}

	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(annotations, common.AnnotationKeyPatternDeletePolicy); found && value != "" {
		for _, deletePolicy := range strings.Split(value, ",") {
			deletePolicy = strings.TrimSpace(deletePolicy)
			if deletePolicy == "" {
				return fmt.Errorf("invalid value %q for annotation %q, one of the comma-separated values is empty", value, key)
			}

			switch deletePolicy {
			case string(common.DeletePolicySucceeded),
				string(common.DeletePolicyFailed),
				string(common.DeletePolicyBeforeCreation),
				string(common.DeletePolicyBeforeCreationIfImmutable):
			default:
				return fmt.Errorf("value %q for annotation %q is not supported", value, key)
			}
		}
	}

	return nil
}

func validateDeletePropagation(meta *spec.ResourceMeta) error {
	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternDeletePropagation); found {
		if value == "" {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-empty string value", value, key)
		}

		switch apiv1.DeletionPropagation(value) {
		case apiv1.DeletePropagationForeground, apiv1.DeletePropagationBackground, apiv1.DeletePropagationOrphan:
		default:
			return fmt.Errorf("invalid unknown value %q for annotation %q", value, key)
		}
	}

	return nil
}

func validateDeployOn(meta *spec.ResourceMeta) error {
	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternDeployOn); found {
		if value == "" {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-empty string value", value, key)
		}

		for _, on := range strings.Split(value, ",") {
			on = strings.TrimSpace(on)
			if on == "" {
				return fmt.Errorf("invalid value %q for annotation %q, one of the comma-separated values is empty", value, key)
			}

			switch on {
			case string(helmrelease.HookPreInstall),
				string(helmrelease.HookPostInstall),
				string(helmrelease.HookPreUpgrade),
				string(helmrelease.HookPostUpgrade),
				string(helmrelease.HookPreRollback),
				string(helmrelease.HookPostRollback),
				string(helmrelease.HookPreDelete),
				string(helmrelease.HookPostDelete),
				string(helmrelease.HookTest),
				string(common.InstallOnInstall),
				string(common.InstallOnUpgrade),
				string(common.InstallOnRollback),
				string(common.InstallOnDelete),
				"test-success":
			default:
				return fmt.Errorf("value %q for annotation %q is not supported", value, key)
			}
		}
	}

	return nil
}

func validateHook(meta *spec.ResourceMeta) error {
	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternHook); found {
		if value == "" {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-empty string value", value, key)
		}

		for _, hookType := range strings.Split(value, ",") {
			hookType = strings.TrimSpace(hookType)
			if hookType == "" {
				return fmt.Errorf("invalid value %q for annotation %q, one of the comma-separated values is empty", value, key)
			}

			switch hookType {
			case string(helmrelease.HookPreInstall),
				string(helmrelease.HookPostInstall),
				string(helmrelease.HookPreUpgrade),
				string(helmrelease.HookPostUpgrade),
				string(helmrelease.HookPreRollback),
				string(helmrelease.HookPostRollback),
				string(helmrelease.HookPreDelete),
				string(helmrelease.HookPostDelete),
				string(helmrelease.HookTest),
				"test-success":
			default:
				return fmt.Errorf("value %q for annotation %q is not supported", value, key)
			}
		}
	}

	return nil
}

func validateOwnership(meta *spec.ResourceMeta) error {
	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternOwnership); found {
		if value == "" {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-empty string value", value, key)
		}

		switch common.Ownership(value) {
		case common.OwnershipAnyone:
		case common.OwnershipRelease:
		default:
			return fmt.Errorf("invalid unknown value %q for annotation %q", value, key)
		}
	}

	return nil
}

func validateReplicasOnCreation(meta *spec.ResourceMeta) error {
	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternReplicasOnCreation); found {
		if value == "" {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-empty numeric value", value, key)
		}

		replicas, err := strconv.Atoi(value)
		if err != nil {
			return fmt.Errorf("invalid value %q for annotation %q, value must be a number", value, key)
		}

		if replicas < 0 {
			return fmt.Errorf("invalid value %q for annotation %q, value must be a positive number or zero", value, key)
		}
	}

	return nil
}

func validateSensitive(meta *spec.ResourceMeta) error {
	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternSensitive); found {
		if value == "" {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-empty boolean value", value, key)
		}

		if _, err := strconv.ParseBool(value); err != nil {
			return fmt.Errorf("invalid value %q for annotation %q, expected boolean value", value, key)
		}
	}

	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternSensitivePaths); found {
		if value == "" {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-empty comma-separated list of JSONPath strings", value, key)
		}

		paths := ParseSensitivePaths(value)
		if len(paths) == 0 {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-empty comma-separated list of JSONPath strings", value, key)
		}

		for _, path := range paths {
			if strings.TrimSpace(path) == "" {
				return fmt.Errorf("invalid value %q for annotation %q, JSONPath cannot be empty", value, key)
			}

			if _, err := jp.ParseString(path); err != nil {
				return fmt.Errorf("invalid JSONPath expression %q in annotation %q: %w", path, key, err)
			}
		}
	}

	return nil
}

func validateTrack(meta *spec.ResourceMeta) error {
	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternFailMode); found {
		if value == "" {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-empty string value", value, key)
		}

		switch value {
		case string(statestore.IgnoreAndContinueDeployProcess):
		case string(statestore.FailWholeDeployProcessImmediately):
		case string(statestore.LegacyHopeUntilEndOfDeployProcess):
		default:
			return fmt.Errorf("invalid unknown value %q for annotation %q", value, key)
		}
	}

	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternFailuresAllowedPerReplica); found {
		if value == "" {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-empty integer value", value, key)
		}

		if failures, err := strconv.Atoi(value); err != nil {
			return fmt.Errorf("invalid value %q for annotation %q, expected integer value", value, key)
		} else if failures < 0 {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-negative integer value", value, key)
		}
	}

	if annotations, found := spec.FindAnnotationsOrLabelsByKeyPattern(meta.Annotations, common.AnnotationKeyPatternIgnoreReadinessProbeFailsFor); found {
		for key, value := range annotations {
			keyMatches := common.AnnotationKeyPatternIgnoreReadinessProbeFailsFor.FindStringSubmatch(key)
			if keyMatches == nil {
				return fmt.Errorf("invalid key for annotation %q", key)
			}

			containerSubexpIndex := common.AnnotationKeyPatternIgnoreReadinessProbeFailsFor.SubexpIndex("container")
			if containerSubexpIndex == -1 {
				return fmt.Errorf("invalid regexp pattern %q for annotation %q", common.AnnotationKeyPatternIgnoreReadinessProbeFailsFor.String(), key)
			}

			if len(keyMatches) < containerSubexpIndex+1 {
				return fmt.Errorf("can't parse container name for annotation %q", key)
			}

			if value == "" {
				return fmt.Errorf("invalid value %q for annotation %q, expected non-empty value", value, key)
			}

			duration, err := time.ParseDuration(value)
			if err != nil {
				return fmt.Errorf("invalid value %q for annotation %q, expected valid duration", value, key)
			}

			if math.Signbit(duration.Seconds()) {
				return fmt.Errorf("invalid value %q for annotation %q, expected positive duration value", value, key)
			}
		}
	}

	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternLogRegex); found {
		if value == "" {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-empty string value", value, key)
		}

		if _, err := regexp.Compile(value); err != nil {
			return fmt.Errorf("invalid value %q for annotation %q, expected valid regexp", value, key)
		}
	}

	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternLogRegexSkip); found {
		if value == "" {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-empty string value", value, key)
		}

		if _, err := regexp.Compile(value); err != nil {
			return fmt.Errorf("invalid value %q for annotation %q, expected valid regexp", value, key)
		}
	}

	if annotations, found := spec.FindAnnotationsOrLabelsByKeyPattern(meta.Annotations, common.AnnotationKeyPatternLogRegexFor); found {
		for key, value := range annotations {
			keyMatches := common.AnnotationKeyPatternLogRegexFor.FindStringSubmatch(key)
			if keyMatches == nil {
				return fmt.Errorf("invalid key for annotation %q", key)
			}

			containerSubexpIndex := common.AnnotationKeyPatternLogRegexFor.SubexpIndex("container")
			if containerSubexpIndex == -1 {
				return fmt.Errorf("invalid regexp pattern %q for annotation %q", common.AnnotationKeyPatternLogRegexFor.String(), key)
			}

			if len(keyMatches) < containerSubexpIndex+1 {
				return fmt.Errorf("can't parse container name for annotation %q", key)
			}

			if value == "" {
				return fmt.Errorf("invalid value %q for annotation %q, expected non-empty value", value, key)
			}

			if _, err := regexp.Compile(value); err != nil {
				return fmt.Errorf("invalid value %q for annotation %q, expected valid regular expression", value, key)
			}
		}
	}

	if annotations, found := spec.FindAnnotationsOrLabelsByKeyPattern(meta.Annotations, common.AnnotationKeyPatternSkipLogRegexFor); found {
		for key, value := range annotations {
			keyMatches := common.AnnotationKeyPatternSkipLogRegexFor.FindStringSubmatch(key)
			if keyMatches == nil {
				return fmt.Errorf("invalid key for annotation %q", key)
			}

			containerSubexpIndex := common.AnnotationKeyPatternSkipLogRegexFor.SubexpIndex("container")
			if containerSubexpIndex == -1 {
				return fmt.Errorf("invalid regexp pattern %q for annotation %q", common.AnnotationKeyPatternSkipLogRegexFor.String(), key)
			}

			if len(keyMatches) < containerSubexpIndex+1 {
				return fmt.Errorf("can't parse container name for annotation %q", key)
			}

			if value == "" {
				return fmt.Errorf("invalid value %q for annotation %q, expected non-empty value", value, key)
			}

			if _, err := regexp.Compile(value); err != nil {
				return fmt.Errorf("invalid value %q for annotation %q, expected valid regular expression", value, key)
			}
		}
	}

	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternNoActivityTimeout); found {
		if value == "" {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-empty duration value", value, key)
		}

		duration, err := time.ParseDuration(value)
		if err != nil {
			return fmt.Errorf("invalid value %q for annotation %q, expected valid duration", value, key)
		}

		if duration.Seconds() < 0 {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-negative duration value", value, key)
		}
	}

	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternShowLogsOnlyForContainers); found {
		if value == "" {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-empty string value", value, key)
		}

		if strings.Contains(value, ",") {
			for _, container := range strings.Split(value, ",") {
				container = strings.TrimSpace(container)
				if container == "" {
					return fmt.Errorf("invalid value %q for annotation %q, one of the comma-separated values is empty", value, key)
				}
			}
		}
	}

	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternShowServiceMessages); found {
		if value == "" {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-empty boolean value", value, key)
		}

		if _, err := strconv.ParseBool(value); err != nil {
			return fmt.Errorf("invalid value %q for annotation %q, expected boolean value", value, key)
		}
	}

	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternShowLogsOnlyForNumberOfReplicas); found {
		if value == "" {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-empty integer value", value, key)
		}

		if replicas, err := strconv.Atoi(value); err != nil {
			return fmt.Errorf("invalid value %q for annotation %q, expected integer value", value, key)
		} else if replicas < 0 {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-negative integer value", value, key)
		}
	}

	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternSkipLogs); found {
		if value == "" {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-empty boolean value", value, key)
		}

		if _, err := strconv.ParseBool(value); err != nil {
			return fmt.Errorf("invalid value %q for annotation %q, expected boolean value", value, key)
		}
	}

	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternSkipLogsForContainers); found {
		if value == "" {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-empty string value", value, key)
		}

		if strings.Contains(value, ",") {
			for _, container := range strings.Split(value, ",") {
				container = strings.TrimSpace(container)
				if container == "" {
					return fmt.Errorf("invalid value %q for annotation %q, one of the comma-separated values is empty", value, key)
				}
			}
		}
	}

	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternTrackTerminationMode); found {
		if value == "" {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-empty string value", value, key)
		}

		switch value {
		case string(statestore.WaitUntilResourceReady):
		case string(statestore.NonBlocking):
		default:
			return fmt.Errorf("invalid unknown value %q for annotation %q", value, key)
		}
	}

	return nil
}

func validateTriggersRelease(meta *spec.ResourceMeta) error {
	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternTriggersRelease); found {
		switch value {
		case "true", "false":
		default:
			return fmt.Errorf(`invalid value %q for annotation %q, expected "true" or "false"`, value, key)
		}
	}

	return nil
}

func validateWeight(meta *spec.ResourceMeta) error {
	if spec.IsHook(meta.Annotations) {
		if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternHookWeight); found {
			if value == "" {
				return fmt.Errorf("invalid value %q for annotation %q, expected non-empty integer value", value, key)
			}

			if _, err := strconv.Atoi(value); err != nil {
				return fmt.Errorf("invalid value %q for annotation %q, expected integer value", value, key)
			}
		}
	}

	if key, value, found := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternWeight); found {
		if value == "" {
			return fmt.Errorf("invalid value %q for annotation %q, expected non-empty integer value", value, key)
		}

		if _, err := strconv.Atoi(value); err != nil {
			return fmt.Errorf("invalid value %q for annotation %q, expected integer value", value, key)
		}
	}

	return nil
}

func warnDeprecatedExternalDependencies(ctx context.Context, meta *spec.ResourceMeta) {
	deprecatedAnnotationPattern := regexp.MustCompile(`^(?P<id>.+)\.external-dependency\.werf\.io(/resource|/namespace)?$`)

	if annotations, found := spec.FindAnnotationsOrLabelsByKeyPattern(meta.Annotations, deprecatedAnnotationPattern); found {
		for key := range annotations {
			log.Default.Warn(ctx, "annotation %q in resource %q is no longer supported, use %q or %q instead", key, meta.IDHuman(), common.AnnotationKeyHumanDeployDependency, common.AnnotationKeyHumanDeleteDependency)
		}
	}
}

func weight(meta *spec.ResourceMeta, hasManualInternalDeps bool) *int {
	if hasManualInternalDeps {
		return nil
	}

	if spec.IsCRD(meta.GroupVersionKind.GroupKind()) || spec.IsNamespace(meta.GroupVersionKind) {
		return lo.ToPtr(0)
	}

	var weightValue string
	if spec.IsHook(meta.Annotations) {
		_, hookWeightValue, hookWeightFound := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternHookWeight)

		_, generalWeightValue, weightFound := spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternWeight)

		if !hookWeightFound && !weightFound {
			return lo.ToPtr(0)
		} else if weightFound {
			weightValue = generalWeightValue
		} else {
			weightValue = hookWeightValue
		}
	} else {
		var found bool

		_, weightValue, found = spec.FindAnnotationOrLabelByKeyPattern(meta.Annotations, common.AnnotationKeyPatternWeight)
		if !found {
			return lo.ToPtr(0)
		}
	}

	return lo.ToPtr(lo.Must(strconv.Atoi(weightValue)))
}
