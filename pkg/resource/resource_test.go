package resource_test

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/samber/lo"
	"github.com/stretchr/testify/suite"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/werf/kubedog/pkg/dyntracker/statestore"
	"github.com/werf/nelm/v2/pkg/common"
	"github.com/werf/nelm/v2/pkg/resource"
	"github.com/werf/nelm/v2/pkg/resource/spec"
	"github.com/werf/nelm/v2/pkg/test"
)

type InstallableResourceSuite struct {
	suite.Suite

	cmpOpts          cmp.Options
	releaseNamespace string
}

func (s *InstallableResourceSuite) SetupSuite() {
	s.releaseNamespace = "test-namespace"
	s.cmpOpts = cmp.Options{
		cmpopts.EquateEmpty(),
		test.CompareRegexpOption(),
		test.CompareDependencyOption(),
	}
}

func (s *InstallableResourceSuite) TestNewInstallableResourceForDefaults() {
	testCases := []installableResourceTestCase{
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				return defaultInstallableResource(resSpec)
			},
			input: func() *spec.ResourceSpec {
				return defaultResourceSpec(s.releaseNamespace)
			},
			name: "for simplest resource",
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				return defaultDeploymentInstallableResource(resSpec)
			},
			input: func() *spec.ResourceSpec {
				return defaultDeploymentResourceSpec(s.releaseNamespace)
			},
			name: "for simplest Deployment resource",
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultJobInstallableResource(resSpec)
				res.RecreateOnImmutable = true

				return res
			},
			input: func() *spec.ResourceSpec {
				return defaultJobResourceSpec(s.releaseNamespace)
			},
			name: `for simplest Job resource`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				return defaultCRDInstallableResource(resSpec)
			},
			input: func() *spec.ResourceSpec {
				return defaultCRDResourceSpec(s.releaseNamespace)
			},
			name: "for simplest CRD resource",
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultCRDInstallableResource(resSpec)
				res.Ownership = common.OwnershipAnyone
				res.DeployConditions = map[common.On][]common.Stage{
					common.InstallOnInstall:  {common.StagePrePreInstall},
					common.InstallOnUpgrade:  {common.StagePrePreInstall},
					common.InstallOnRollback: {common.StagePrePreInstall},
				}

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultCRDResourceSpec(s.releaseNamespace)
				resSpec.StoreAs = common.StoreAsNone

				return resSpec
			},
			name: "for standalone CRD resource",
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				return defaultReleaseNamespaceInstallableResource(resSpec)
			},
			input: func() *spec.ResourceSpec {
				return defaultReleaseNamespaceResourceSpec(s.releaseNamespace)
			},
			name: `for release namespace`,
		},
	}

	for _, tc := range testCases {
		s.Run(tc.name, runInstallableResourceTest(tc, s))
	}
}

func (s *InstallableResourceSuite) TestNewInstallableResourceForDeletePolicies() {
	testCases := []installableResourceTestCase{
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.Recreate = true

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/delete-policy": "before-creation",
				}))

				return resSpec
			},
			name: `for resource with werf.io/delete-policy="before-creation"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.Recreate = true
				res.DeleteOnSucceeded = true
				res.DeleteOnFailed = true

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/delete-policy": "before-creation,succeeded,failed",
				}))

				return resSpec
			},
			name: `for resource with werf.io/delete-policy="before-creation,succeeded,failed"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultHookInstallableResource(resSpec)
				res.Recreate = true

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultHookResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/delete-policy": "before-creation",
				}))

				return resSpec
			},
			name: `for hook resource with werf.io/delete-policy="before-creation"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				return defaultInstallableResource(resSpec)
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"helm.sh/hook-delete-policy": "before-hook-creation",
				}))

				return resSpec
			},
			name: `for resource with helm.sh/hook-delete-policy="before-hook-creation"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultHookInstallableResource(resSpec)
				res.Recreate = true

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultHookResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"helm.sh/hook-delete-policy": "before-hook-creation",
				}))

				return resSpec
			},
			name: `for hook resource with helm.sh/hook-delete-policy="before-hook-creation"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultHookInstallableResource(resSpec)
				res.Recreate = true
				res.DeleteOnSucceeded = true
				res.DeleteOnFailed = true

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultHookResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"helm.sh/hook-delete-policy": "before-hook-creation,hook-succeeded,hook-failed",
				}))

				return resSpec
			},
			name: `for hook resource with helm.sh/hook-delete-policy="<all possible values>"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultHookInstallableResource(resSpec)
				res.Recreate = true

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultHookResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/delete-policy":      "before-creation",
					"helm.sh/hook-delete-policy": "hook-succeeded",
				}))

				return resSpec
			},
			name: `for hook resource with werf.io/delete-policy="before-creation" and helm.sh/hook-delete-policy="hook-succeeded"`,
		},
	}

	for _, tc := range testCases {
		s.Run(tc.name, runInstallableResourceTest(tc, s))
	}
}

func (s *InstallableResourceSuite) TestNewInstallableResourceForDependencies() {
	testCases := []installableResourceTestCase{
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.Weight = lo.ToPtr(10)

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/weight": "10",
				}))

				return resSpec
			},
			name: `for resource with werf.io/weight="10"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultHookInstallableResource(resSpec)
				res.Weight = lo.ToPtr(10)

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultHookResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/weight": "10",
				}))

				return resSpec
			},
			name: `for hook resource with werf.io/weight="10"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				return defaultInstallableResource(resSpec)
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"helm.sh/hook-weight": "10",
				}))

				return resSpec
			},
			name: `for resource with helm.sh/hook-weight="10"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultHookInstallableResource(resSpec)
				res.Weight = lo.ToPtr(10)

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultHookResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"helm.sh/hook-weight": "10",
				}))

				return resSpec
			},
			name: `for hook resource with helm.sh/hook-weight="10"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.Weight = lo.ToPtr(10)

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/weight":      "10",
					"helm.sh/hook-weight": "20",
				}))

				return resSpec
			},
			name: `for resource with werf.io/weight="10" and helm.sh/hook-weight="20"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultHookInstallableResource(resSpec)
				res.Weight = lo.ToPtr(10)

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultHookResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/weight":      "10",
					"helm.sh/hook-weight": "20",
				}))

				return resSpec
			},
			name: `for hook resource with werf.io/weight="10" and helm.sh/hook-weight="20"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				return defaultCRDInstallableResource(resSpec)
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultCRDResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/weight":      "10",
					"helm.sh/hook-weight": "20",
				}))

				return resSpec
			},
			name: `for CRD resource with werf.io/weight="10" and helm.sh/hook-weight="20"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.ManualDependencies = []*resource.Dependency{
					{
						ResourceMatcher: &spec.ResourceMatcher{
							Names: []string{"backend"},
						},
						ResourceState: common.ResourceStatePresent,
					},
				}
				res.Weight = nil

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(
					resSpec.Annotations, map[string]string{
						"werf.io/deploy-dependency-backend": "state=present,name=backend,external=false",
					},
				))

				return resSpec
			},
			name: `for resource with werf.io/deploy-dependency-backend="state=present,name=backend,external=false"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.ManualDependencies = []*resource.Dependency{
					{
						ResourceMatcher: &spec.ResourceMatcher{
							Names:      []string{"backend"},
							Kinds:      []string{"Deployment"},
							Groups:     []string{"apps"},
							Versions:   []string{"v1"},
							Namespaces: []string{"app"},
						},
						ResourceState: common.ResourceStateReady,
					},
					{
						ResourceMatcher: &spec.ResourceMatcher{
							Names:      []string{"frontend"},
							Kinds:      []string{"StatefulSet"},
							Groups:     []string{"apps"},
							Versions:   []string{"v1"},
							Namespaces: []string{"app"},
						},
						ResourceState: common.ResourceStateReady,
					},
				}
				res.Weight = nil

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/deploy-dependency-backend":  "state=ready,kind=Deployment,group=apps,version=v1,name=backend,namespace=app,external=false",
					"werf.io/deploy-dependency-frontend": "state=ready,kind=StatefulSet,group=apps,version=v1,name=frontend,namespace=app,external=false",
				}))

				return resSpec
			},
			name: `for resource with werf.io/deploy-dependency-(backend|frontend)="<all possible options>"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultHookInstallableResource(resSpec)
				res.ManualDependencies = []*resource.Dependency{
					{
						ResourceMatcher: &spec.ResourceMatcher{
							Names: []string{"backend"},
						},
						ResourceState: common.ResourceStateReady,
					},
				}
				res.Weight = nil

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultHookResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/deploy-dependency-backend": "state=ready,name=backend,external=false",
					"werf.io/weight":                    "10",
					"helm.sh/hook-weight":               "20",
				}))

				return resSpec
			},
			name: `for hook resource with werf.io/deploy-dependency-backend="state=ready,name=backend,external=false" and werf.io/weight="10" and helm.sh/hook-weight="20"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultDeploymentInstallableResource(resSpec)
				res.AutoInternalDependencies = []*resource.Dependency{
					{
						ResourceMatcher: &spec.ResourceMatcher{
							Names:      []string{"configmap-envs"},
							Kinds:      []string{"ConfigMap"},
							Groups:     []string{""},
							Namespaces: []string{""},
						},
						ResourceState: common.ResourceStatePresent,
					},
				}

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultDeploymentResourceSpec(s.releaseNamespace)
				containers := []interface{}{
					map[string]interface{}{
						"env": []interface{}{
							map[string]interface{}{
								"name": "MY_ENV",
								"valueFrom": map[string]interface{}{
									"configMapKeyRef": map[string]interface{}{
										"name": "configmap-envs",
										"key":  "MY_ENV",
									},
								},
							},
						},
					},
				}
				err := unstructured.SetNestedSlice(resSpec.Unstruct.UnstructuredContent(), containers, "spec", "template", "spec", "containers")
				s.Require().NoError(err)

				return resSpec
			},
			name: `for Deployment resource with auto internal dependency on configmap`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.AutoInternalDependencies = []*resource.Dependency{
					{
						ResourceMatcher: &spec.ResourceMatcher{
							Names:  []string{"test-cr"},
							Groups: []string{"rbac.authorization.k8s.io"},
							Kinds:  []string{"ClusterRole"},
						},
						ResourceState: common.ResourceStatePresent,
					},
					{
						ResourceMatcher: &spec.ResourceMatcher{
							Names:      []string{"test-sa"},
							Namespaces: []string{""},
							Groups:     []string{""},
							Kinds:      []string{"ServiceAccount"},
						},
						ResourceState: common.ResourceStatePresent,
					},
				}

				return res
			},
			input: func() *spec.ResourceSpec {
				return spec.NewResourceSpec(&unstructured.Unstructured{
					Object: map[string]interface{}{
						"apiVersion": "rbac.authorization.k8s.io/v1",
						"kind":       "ClusterRoleBinding",
						"metadata": map[string]interface{}{
							"name": "test-crb",
						},
						"subjects": []interface{}{
							map[string]interface{}{
								"kind":      "ServiceAccount",
								"name":      "test-sa",
								"namespace": "test-namespace",
							},
						},
						"roleRef": map[string]interface{}{
							"apiGroup": "rbac.authorization.k8s.io",
							"kind":     "ClusterRole",
							"name":     "test-cr",
						},
					},
				}, s.releaseNamespace, spec.ResourceSpecOptions{})
			},
			name: `for ClusterRoleBinding resource with auto internal dependency on ServiceAccount from subjects`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultDeploymentInstallableResource(resSpec)
				res.AutoInternalDependencies = []*resource.Dependency{
					{
						ResourceMatcher: &spec.ResourceMatcher{
							Names:      []string{"my-sa"},
							Namespaces: []string{""},
							Groups:     []string{""},
							Kinds:      []string{"ServiceAccount"},
						},
						ResourceState: common.ResourceStatePresent,
					},
					{
						ResourceMatcher: &spec.ResourceMatcher{
							Names:      []string{"my-rb"},
							Namespaces: []string{""},
							Groups:     []string{"rbac.authorization.k8s.io"},
							Kinds:      []string{"RoleBinding"},
						},
						ResourceState: common.ResourceStatePresent,
					},
				}

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultDeploymentResourceSpec(s.releaseNamespace)
				err := unstructured.SetNestedField(resSpec.Unstruct.UnstructuredContent(), "my-sa", "spec", "template", "spec", "serviceAccountName")
				s.Require().NoError(err)

				return resSpec
			},
			name: `for Deployment with auto dependency on RoleBinding via shared ServiceAccount`,
			otherInput: func() []*spec.ResourceSpec {
				return []*spec.ResourceSpec{
					spec.NewResourceSpec(&unstructured.Unstructured{
						Object: map[string]interface{}{
							"apiVersion": "rbac.authorization.k8s.io/v1",
							"kind":       "RoleBinding",
							"metadata": map[string]interface{}{
								"name":      "my-rb",
								"namespace": "test-namespace",
							},
							"subjects": []interface{}{
								map[string]interface{}{
									"kind":      "ServiceAccount",
									"name":      "my-sa",
									"namespace": "test-namespace",
								},
							},
							"roleRef": map[string]interface{}{
								"apiGroup": "rbac.authorization.k8s.io",
								"kind":     "Role",
								"name":     "my-role",
							},
						},
					}, s.releaseNamespace, spec.ResourceSpecOptions{}),
				}
			},
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultDeploymentInstallableResource(resSpec)
				res.AutoInternalDependencies = []*resource.Dependency{
					{
						ResourceMatcher: &spec.ResourceMatcher{
							Names:      []string{"my-sa"},
							Namespaces: []string{""},
							Groups:     []string{""},
							Kinds:      []string{"ServiceAccount"},
						},
						ResourceState: common.ResourceStatePresent,
					},
					{
						ResourceMatcher: &spec.ResourceMatcher{
							Names:      []string{"my-crb"},
							Namespaces: []string{""},
							Groups:     []string{"rbac.authorization.k8s.io"},
							Kinds:      []string{"ClusterRoleBinding"},
						},
						ResourceState: common.ResourceStatePresent,
					},
				}

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultDeploymentResourceSpec(s.releaseNamespace)
				err := unstructured.SetNestedField(resSpec.Unstruct.UnstructuredContent(), "my-sa", "spec", "template", "spec", "serviceAccountName")
				s.Require().NoError(err)

				return resSpec
			},
			name: `for Deployment with auto dependency on ClusterRoleBinding via shared ServiceAccount`,
			otherInput: func() []*spec.ResourceSpec {
				return []*spec.ResourceSpec{
					spec.NewResourceSpec(&unstructured.Unstructured{
						Object: map[string]interface{}{
							"apiVersion": "rbac.authorization.k8s.io/v1",
							"kind":       "ClusterRoleBinding",
							"metadata": map[string]interface{}{
								"name": "my-crb",
							},
							"subjects": []interface{}{
								map[string]interface{}{
									"kind":      "ServiceAccount",
									"name":      "my-sa",
									"namespace": "test-namespace",
								},
							},
							"roleRef": map[string]interface{}{
								"apiGroup": "rbac.authorization.k8s.io",
								"kind":     "ClusterRole",
								"name":     "my-cr",
							},
						},
					}, s.releaseNamespace, spec.ResourceSpecOptions{}),
				}
			},
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				return defaultDeploymentInstallableResource(resSpec)
			},
			input: func() *spec.ResourceSpec {
				return defaultDeploymentResourceSpec(s.releaseNamespace)
			},
			name: `for Deployment with no explicit ServiceAccount produces no binding dependency`,
			otherInput: func() []*spec.ResourceSpec {
				return []*spec.ResourceSpec{
					spec.NewResourceSpec(&unstructured.Unstructured{
						Object: map[string]interface{}{
							"apiVersion": "rbac.authorization.k8s.io/v1",
							"kind":       "RoleBinding",
							"metadata": map[string]interface{}{
								"name":      "my-rb",
								"namespace": "test-namespace",
							},
							"subjects": []interface{}{
								map[string]interface{}{
									"kind":      "ServiceAccount",
									"name":      "other-sa",
									"namespace": "test-namespace",
								},
							},
							"roleRef": map[string]interface{}{
								"apiGroup": "rbac.authorization.k8s.io",
								"kind":     "Role",
								"name":     "my-role",
							},
						},
					}, s.releaseNamespace, spec.ResourceSpecOptions{}),
				}
			},
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.AutoInternalDependencies = []*resource.Dependency{
					{
						ResourceMatcher: &spec.ResourceMatcher{
							Names:      []string{"test-statefulset"},
							Namespaces: []string{""},
							Groups:     []string{"apps"},
							Kinds:      []string{"StatefulSet"},
						},
						ResourceState: common.ResourceStatePresent,
					},
				}

				return res
			},
			input: func() *spec.ResourceSpec {
				return spec.NewResourceSpec(&unstructured.Unstructured{
					Object: map[string]interface{}{
						"apiVersion": "keda.sh/v1alpha1",
						"kind":       "ScaledObject",
						"metadata": map[string]interface{}{
							"name": "test-scaledobject",
						},
						"spec": map[string]interface{}{
							"scaleTargetRef": map[string]interface{}{
								"name":       "test-statefulset",
								"kind":       "StatefulSet",
								"apiVersion": "apps/v1",
							},
						},
					},
				}, s.releaseNamespace, spec.ResourceSpecOptions{})
			},
			name: `for ScaledObject resource with auto internal dependency on scale target`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.AutoInternalDependencies = []*resource.Dependency{
					{
						ResourceMatcher: &spec.ResourceMatcher{
							Names:      []string{"test-deployment"},
							Namespaces: []string{""},
							Groups:     []string{"apps"},
							Kinds:      []string{"Deployment"},
						},
						ResourceState: common.ResourceStatePresent,
					},
				}

				return res
			},
			input: func() *spec.ResourceSpec {
				return spec.NewResourceSpec(&unstructured.Unstructured{
					Object: map[string]interface{}{
						"apiVersion": "keda.sh/v1alpha1",
						"kind":       "ScaledObject",
						"metadata": map[string]interface{}{
							"name": "test-scaledobject",
						},
						"spec": map[string]interface{}{
							"scaleTargetRef": map[string]interface{}{
								"name": "test-deployment",
							},
						},
					},
				}, s.releaseNamespace, spec.ResourceSpecOptions{})
			},
			name: `for ScaledObject resource with auto internal dependency on scale target with default kind and apiVersion`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				return defaultInstallableResource(resSpec)
			},
			input: func() *spec.ResourceSpec {
				return spec.NewResourceSpec(&unstructured.Unstructured{
					Object: map[string]interface{}{
						"apiVersion": "keda.sh/v1alpha1",
						"kind":       "ScaledObject",
						"metadata": map[string]interface{}{
							"name": "test-scaledobject",
						},
						"spec": map[string]interface{}{
							"scaleTargetRef": map[string]interface{}{
								"kind": "Deployment",
							},
						},
					},
				}, s.releaseNamespace, spec.ResourceSpecOptions{})
			},
			name: `for ScaledObject resource without scaleTargetRef name and therefore without auto internal dependency`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.AutoInternalDependencies = []*resource.Dependency{
					{
						ResourceMatcher: &spec.ResourceMatcher{
							Names:      []string{"test-rollout"},
							Namespaces: []string{""},
							Groups:     []string{"argoproj.io"},
							Kinds:      []string{"Rollout"},
						},
						ResourceState: common.ResourceStatePresent,
					},
				}

				return res
			},
			input: func() *spec.ResourceSpec {
				return spec.NewResourceSpec(&unstructured.Unstructured{
					Object: map[string]interface{}{
						"apiVersion": "keda.sh/v1alpha1",
						"kind":       "ScaledObject",
						"metadata": map[string]interface{}{
							"name": "test-scaledobject",
						},
						"spec": map[string]interface{}{
							"scaleTargetRef": map[string]interface{}{
								"name":       "test-rollout",
								"kind":       "Rollout",
								"apiVersion": "argoproj.io/v1alpha1",
							},
						},
					},
				}, s.releaseNamespace, spec.ResourceSpecOptions{})
			},
			name: `for ScaledObject resource with auto internal dependency on custom resource scale target`,
		},
	}

	for _, tc := range testCases {
		s.Run(tc.name, runInstallableResourceTest(tc, s))
	}
}

func (s *InstallableResourceSuite) TestNewInstallableResourceForHooksAndDeployConditions() {
	testCases := []installableResourceTestCase{
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.DeployConditions = map[common.On][]common.Stage{
					common.InstallOnInstall: {common.StageInstall},
				}

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/deploy-on": "install",
				}))

				return resSpec
			},
			name: `for resource with werf.io/deploy-on="install"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.DeployConditions = map[common.On][]common.Stage{
					common.InstallOnInstall:  {common.StagePreInstall, common.StageInstall, common.StagePostInstall},
					common.InstallOnUpgrade:  {common.StageInstall},
					common.InstallOnRollback: {common.StageInstall},
					common.InstallOnDelete:   {common.StageInstall},
					common.InstallOnTest:     {common.StageInstall},
				}

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/deploy-on": "pre-install,install,post-install,upgrade,rollback,delete,test",
				}))

				return resSpec
			},
			name: `for resource with werf.io/deploy-on="<all possible values>"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				return defaultHookInstallableResource(resSpec)
			},
			input: func() *spec.ResourceSpec {
				return defaultHookResourceSpec(s.releaseNamespace)
			},
			name: `for resource with helm.sh/hook="pre-install"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultHookInstallableResource(resSpec)
				res.DeployConditions = map[common.On][]common.Stage{
					common.InstallOnInstall:  {common.StagePreInstall, common.StagePostInstall},
					common.InstallOnUpgrade:  {common.StagePreInstall, common.StagePostInstall},
					common.InstallOnRollback: {common.StagePreInstall, common.StagePostInstall},
					common.InstallOnDelete:   {common.StagePreInstall, common.StagePostInstall},
				}

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultHookResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"helm.sh/hook": "pre-install,post-install,pre-upgrade,post-upgrade,pre-rollback,post-rollback,pre-delete,post-delete",
				}))

				return resSpec
			},
			name: `for resource with helm.sh/hook="<all possible values>"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultHookInstallableResource(resSpec)
				res.DeployConditions = map[common.On][]common.Stage{
					common.InstallOnInstall: {common.StagePrePreInstall},
				}
				res.RequestedDeployConditions = map[common.On][]common.Stage{
					common.InstallOnInstall: {common.StagePreInstall, common.StagePostInstall},
				}

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultCRDResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"helm.sh/hook": "pre-install,post-install",
				}))

				return resSpec
			},
			name: `for CRD resource with helm.sh/hook="pre-install,post-install"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultHookInstallableResource(resSpec)
				res.DeployConditions = map[common.On][]common.Stage{
					common.InstallOnInstall: {common.StageInstall},
				}

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultHookResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/deploy-on": "install",
				}))

				return resSpec
			},
			name: `for resource with werf.io/deploy-on="install" and helm.sh/hook="pre-install"`,
		},
	}

	for _, tc := range testCases {
		s.Run(tc.name, runInstallableResourceTest(tc, s))
	}
}

func (s *InstallableResourceSuite) TestNewInstallableResourceForLogFilters() {
	testCases := []installableResourceTestCase{
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.LogRegex = regexp.MustCompile("^Error:.*")

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/log-regex": "^Error:.*",
				}))

				return resSpec
			},
			name: `for resource with werf.io/log-regex="^Error:.*"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.LogRegexesForContainers = map[string]*regexp.Regexp{
					"backend": regexp.MustCompile("^Error:.*"),
				}

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/log-regex-for-backend": "^Error:.*",
				}))

				return resSpec
			},
			name: `for resource with werf.io/log-regex-for-backend="^Error:.*"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.ShowLogsOnlyForContainers = []string{"backend", "worker"}

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/show-logs-only-for-containers": "backend,worker",
				}))

				return resSpec
			},
			name: `for resource with werf.io/show-logs-only-for-containers="backend,worker"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.ShowServiceMessages = true

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/show-service-messages": "true",
				}))

				return resSpec
			},
			name: `for resource with werf.io/show-service-messages="true"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.ShowLogsOnlyForNumberOfReplicas = 2

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/show-logs-only-for-number-of-replicas": "2",
				}))

				return resSpec
			},
			name: `for resource with werf.io/show-logs-only-for-number-of-replicas="2"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.SkipLogs = true

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/skip-logs": "true",
				}))

				return resSpec
			},
			name: `for resource with werf.io/skip-logs="true"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.SkipLogsForContainers = []string{"backend", "worker"}

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/skip-logs-for-containers": "backend,worker",
				}))

				return resSpec
			},
			name: `for resource with werf.io/skip-logs-for-containers="backend,worker"`,
		},
	}

	for _, tc := range testCases {
		s.Run(tc.name, runInstallableResourceTest(tc, s))
	}
}

func (s *InstallableResourceSuite) TestNewInstallableResourceForOwnership() {
	testCases := []installableResourceTestCase{
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.Ownership = common.OwnershipAnyone

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/ownership": "anyone",
				}))

				return resSpec
			},
			name: `for resource with werf.io/ownership="anyone"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultHookInstallableResource(resSpec)
				res.Ownership = common.OwnershipRelease

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultHookResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/ownership": "release",
				}))

				return resSpec
			},
			name: `for hook resource with werf.io/ownership="release"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultCRDInstallableResource(resSpec)
				res.Ownership = common.OwnershipAnyone
				res.DeployConditions = map[common.On][]common.Stage{
					common.InstallOnInstall:  {common.StagePrePreInstall},
					common.InstallOnUpgrade:  {common.StagePrePreInstall},
					common.InstallOnRollback: {common.StagePrePreInstall},
				}

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultCRDResourceSpec(s.releaseNamespace)
				resSpec.StoreAs = common.StoreAsNone
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/ownership": "release",
				}))

				return resSpec
			},
			name: `for standalone CRD with werf.io/ownership="release"`,
		},
	}

	for _, tc := range testCases {
		s.Run(tc.name, runInstallableResourceTest(tc, s))
	}
}

func (s *InstallableResourceSuite) TestNewInstallableResourceForResourcePolicies() {
	testCases := []installableResourceTestCase{
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.ResourcePolicies = []common.ResourcePolicy{common.ResourcePolicySkipDelete}

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"helm.sh/resource-policy": "keep",
				}))

				return resSpec
			},
			name: `for resource with helm.sh/resource-policy="keep"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.ResourcePolicies = []common.ResourcePolicy{common.ResourcePolicySkipDelete}

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/resource-policy": "keep",
				}))

				return resSpec
			},
			name: `for resource with werf.io/resource-policy="keep"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.ResourcePolicies = []common.ResourcePolicy{common.ResourcePolicySkipDelete}

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/resource-policy": "skip-delete",
				}))

				return resSpec
			},
			name: `for resource with werf.io/resource-policy="skip-delete"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.ResourcePolicies = []common.ResourcePolicy{
					common.ResourcePolicySkipCreate,
					common.ResourcePolicySkipUpdate,
					common.ResourcePolicySkipRecreate,
					common.ResourcePolicySkipDelete,
				}

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/resource-policy": "skip-create, skip-update, skip-recreate, skip-delete",
				}))

				return resSpec
			},
			name: `for resource with werf.io/resource-policy listing all skip directives`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.ResourcePolicies = []common.ResourcePolicy{common.ResourcePolicySkipUpdate}

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"helm.sh/resource-policy": "keep",
					"werf.io/resource-policy": "skip-update",
				}))

				return resSpec
			},
			name: `for resource where werf.io/resource-policy overrides helm.sh/resource-policy`,
		},
	}

	for _, tc := range testCases {
		s.Run(tc.name, runInstallableResourceTest(tc, s))
	}
}

func (s *InstallableResourceSuite) TestNewInstallableResourceForTracking() {
	testCases := []installableResourceTestCase{
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				return defaultInstallableResource(resSpec)
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/fail-mode": "FailWholeDeployProcessImmediately",
				}))

				return resSpec
			},
			name: `for resource with werf.io/fail-mode="FailWholeDeployProcessImmediately"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.FailMode = statestore.IgnoreAndContinueDeployProcess

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/fail-mode": "IgnoreAndContinueDeployProcess",
				}))

				return resSpec
			},
			name: `for resource with werf.io/fail-mode="IgnoreAndContinueDeployProcess"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultDeploymentInstallableResource(resSpec)
				res.FailuresAllowed = 0

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultDeploymentResourceSpec(s.releaseNamespace)
				err := unstructured.SetNestedField(resSpec.Unstruct.UnstructuredContent(), string(corev1.RestartPolicyNever), "spec", "template", "spec", "restartPolicy")
				s.Require().NoError(err)

				return resSpec
			},
			name: `for Deployment resource with Pod restartPolicy: "Never"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.FailuresAllowed = 100

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/failures-allowed-per-replica": "100",
				}))

				return resSpec
			},
			name: `for resource with werf.io/failures-allowed="100"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultDeploymentInstallableResource(resSpec)
				res.FailuresAllowed = 100

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultDeploymentResourceSpec(s.releaseNamespace)
				err := unstructured.SetNestedField(resSpec.Unstruct.UnstructuredContent(), int64(10), "spec", "replicas")
				s.Require().NoError(err)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/failures-allowed-per-replica": "10",
				}))

				return resSpec
			},
			name: `for Deployment resource with 10 replicas and werf.io/failures-allowed-per-replica="10"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.NoActivityTimeout = 100 * time.Minute

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/no-activity-timeout": "100m",
				}))

				return resSpec
			},
			name: `for resource with werf.io/no-activity-timeout="100m"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				return defaultInstallableResource(resSpec)
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/track-termination-mode": "WaitUntilResourceReady",
				}))

				return resSpec
			},
			name: `for resource with werf.io/track-termination-mode="WaitUntilResourceReady"`,
		},
		{
			expect: func(resSpec *spec.ResourceSpec) *resource.InstallableResource {
				res := defaultInstallableResource(resSpec)
				res.TrackTerminationMode = statestore.NonBlocking

				return res
			},
			input: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/track-termination-mode": "NonBlocking",
				}))

				return resSpec
			},
			name: `for resource with werf.io/track-termination-mode="NonBlocking"`,
		},
	}

	for _, tc := range testCases {
		s.Run(tc.name, runInstallableResourceTest(tc, s))
	}
}

type installableResourceTestCase struct {
	expect     func(resSpec *spec.ResourceSpec) *resource.InstallableResource
	input      func() *spec.ResourceSpec
	name       string
	otherInput func() []*spec.ResourceSpec
	skip       bool
}

type DeletableResourceSuite struct {
	suite.Suite

	cmpOpts          cmp.Options
	releaseNamespace string
}

func (s *DeletableResourceSuite) SetupSuite() {
	s.releaseNamespace = "test-namespace"
	s.cmpOpts = cmp.Options{
		cmpopts.EquateEmpty(),
	}
}

func (s *DeletableResourceSuite) TestNewDeletableResourceForAutoDependencies() {
	testCases := []deletableResourceTestCase{
		{
			expectFunc: func(resSpec *spec.ResourceSpec) *resource.DeletableResource {
				res := defaultDeletableResource(resSpec.ResourceMeta)
				res.AutoInternalDependencies = []*resource.Dependency{
					{
						ResourceMatcher: &spec.ResourceMatcher{
							Names:      []string{"test-crb"},
							Namespaces: []string{""},
							Groups:     []string{"rbac.authorization.k8s.io"},
							Kinds:      []string{"ClusterRoleBinding"},
						},
						ResourceState: common.ResourceStateAbsent,
					},
				}

				return res
			},
			inputFunc: func() *spec.ResourceSpec {
				return spec.NewResourceSpec(&unstructured.Unstructured{
					Object: map[string]interface{}{
						"apiVersion": "v1",
						"kind":       "ServiceAccount",
						"metadata": map[string]interface{}{
							"name": "test-sa",
						},
					},
				}, s.releaseNamespace, spec.ResourceSpecOptions{})
			},
			name: "for ServiceAccount resource with auto internal delete dependency on ClusterRoleBinding from subjects",
			otherInputSpec: []*spec.ResourceSpec{
				spec.NewResourceSpec(&unstructured.Unstructured{
					Object: map[string]interface{}{
						"apiVersion": "rbac.authorization.k8s.io/v1",
						"kind":       "ClusterRoleBinding",
						"metadata": map[string]interface{}{
							"name": "test-crb",
						},
						"subjects": []interface{}{
							map[string]interface{}{
								"kind":      "ServiceAccount",
								"name":      "test-sa",
								"namespace": "test-namespace",
							},
						},
						"roleRef": map[string]interface{}{
							"apiGroup": "rbac.authorization.k8s.io",
							"kind":     "ClusterRole",
							"name":     "test-cr",
						},
					},
				}, s.releaseNamespace, spec.ResourceSpecOptions{}),
			},
		},
	}

	for _, tc := range testCases {
		s.Run(tc.name, runDeletableResourceTest(tc, s))
	}
}

func (s *DeletableResourceSuite) TestNewDeletableResourceForDefaults() {
	testCases := []deletableResourceTestCase{
		{
			expectFunc: func(resSpec *spec.ResourceSpec) *resource.DeletableResource {
				return defaultDeletableResource(resSpec.ResourceMeta)
			},
			inputFunc: func() *spec.ResourceSpec {
				return defaultResourceSpec(s.releaseNamespace)
			},
			name: "for simplest resource",
		},
		{
			expectFunc: func(resSpec *spec.ResourceSpec) *resource.DeletableResource {
				return defaultReleaseNamespaceDeletableResource(resSpec)
			},
			inputFunc: func() *spec.ResourceSpec {
				return defaultReleaseNamespaceResourceSpec(s.releaseNamespace)
			},
			name: `for release namespace`,
		},
	}

	for _, tc := range testCases {
		s.Run(tc.name, runDeletableResourceTest(tc, s))
	}
}

func (s *DeletableResourceSuite) TestNewDeletableResourceForOwnership() {
	testCases := []deletableResourceTestCase{
		{
			expectFunc: func(resSpec *spec.ResourceSpec) *resource.DeletableResource {
				res := defaultDeletableResource(resSpec.ResourceMeta)
				res.Ownership = common.OwnershipAnyone

				return res
			},
			inputFunc: func() *spec.ResourceSpec {
				resSpec := defaultResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/ownership": "anyone",
				}))

				return resSpec
			},
			name: `for resource with werf.io/ownership="anyone"`,
		},
		{
			expectFunc: func(resSpec *spec.ResourceSpec) *resource.DeletableResource {
				res := defaultHookDeletableResource(resSpec)
				res.Ownership = common.OwnershipRelease

				return res
			},
			inputFunc: func() *spec.ResourceSpec {
				resSpec := defaultHookResourceSpec(s.releaseNamespace)
				resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
					"werf.io/ownership": "release",
				}))

				return resSpec
			},
			name: `for hook resource with werf.io/ownership="release"`,
		},
	}

	for _, tc := range testCases {
		s.Run(tc.name, runDeletableResourceTest(tc, s))
	}
}

type deletableResourceTestCase struct {
	expectFunc     func(resSpec *spec.ResourceSpec) *resource.DeletableResource
	inputFunc      func() *spec.ResourceSpec
	name           string
	otherInputSpec []*spec.ResourceSpec
	skip           bool
}

func TestResourceSuites(t *testing.T) {
	suite.Run(t, new(InstallableResourceSuite))
	suite.Run(t, new(DeletableResourceSuite))
}

func defaultCRDInstallableResource(resSpec *spec.ResourceSpec) *resource.InstallableResource {
	res := defaultInstallableResource(resSpec)
	res.DeployConditions = map[common.On][]common.Stage{
		common.InstallOnInstall:  {common.StagePrePreInstall},
		common.InstallOnUpgrade:  {common.StagePrePreInstall},
		common.InstallOnRollback: {common.StagePrePreInstall},
	}
	res.RequestedDeployConditions = map[common.On][]common.Stage{
		common.InstallOnInstall:  {common.StageInstall},
		common.InstallOnUpgrade:  {common.StageInstall},
		common.InstallOnRollback: {common.StageInstall},
	}

	return res
}

func defaultDeploymentInstallableResource(resSpec *spec.ResourceSpec) *resource.InstallableResource {
	res := defaultInstallableResource(resSpec)
	res.FailuresAllowed = 1

	return res
}

func defaultHookDeletableResource(resSpec *spec.ResourceSpec) *resource.DeletableResource {
	res := defaultDeletableResource(resSpec.ResourceMeta)
	res.Ownership = common.OwnershipAnyone

	return res
}

func defaultHookInstallableResource(resSpec *spec.ResourceSpec) *resource.InstallableResource {
	res := defaultInstallableResource(resSpec)
	res.Ownership = common.OwnershipAnyone
	res.Recreate = true
	res.DeployConditions = map[common.On][]common.Stage{
		common.InstallOnInstall: {common.StagePreInstall},
	}

	return res
}

func defaultHookResourceSpec(releaseNamespace string) *spec.ResourceSpec {
	resSpec := defaultResourceSpec(releaseNamespace)
	resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
		"helm.sh/hook": "pre-install",
	}))

	return resSpec
}

func defaultJobInstallableResource(resSpec *spec.ResourceSpec) *resource.InstallableResource {
	res := defaultInstallableResource(resSpec)

	return res
}

func defaultReleaseNamespaceDeletableResource(resSpec *spec.ResourceSpec) *resource.DeletableResource {
	res := defaultDeletableResource(resSpec.ResourceMeta)
	res.Ownership = common.OwnershipAnyone
	res.ResourcePolicies = []common.ResourcePolicy{common.ResourcePolicySkipDelete}

	return res
}

func defaultReleaseNamespaceInstallableResource(resSpec *spec.ResourceSpec) *resource.InstallableResource {
	res := defaultInstallableResource(resSpec)
	res.Ownership = common.OwnershipAnyone
	res.ResourcePolicies = []common.ResourcePolicy{common.ResourcePolicySkipDelete}
	res.DeployConditions = map[common.On][]common.Stage{
		common.InstallOnInstall:  {common.StagePrePreInstall},
		common.InstallOnUpgrade:  {common.StagePrePreInstall},
		common.InstallOnRollback: {common.StagePrePreInstall},
	}
	res.RequestedDeployConditions = map[common.On][]common.Stage{
		common.InstallOnInstall:  {common.StageInstall},
		common.InstallOnUpgrade:  {common.StageInstall},
		common.InstallOnRollback: {common.StageInstall},
	}

	return res
}

func defaultCRDResourceSpec(releaseNamespace string) *spec.ResourceSpec {
	return spec.NewResourceSpec(&unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "apiextensions.k8s.io/v1",
			"kind":       "CustomResourceDefinition",
			"metadata": map[string]interface{}{
				"name": "test-crd.example.com",
			},
			"spec": map[string]interface{}{
				"group": "example.com",
			},
		},
	}, releaseNamespace, spec.ResourceSpecOptions{})
}

func defaultDeletableResource(resMeta *spec.ResourceMeta) *resource.DeletableResource {
	return &resource.DeletableResource{
		ResourceMeta:      resMeta,
		Ownership:         common.OwnershipRelease,
		DeletePropagation: metav1.DeletePropagationBackground,
	}
}

func defaultDeploymentResourceSpec(releaseNamespace string) *spec.ResourceSpec {
	return spec.NewResourceSpec(&unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata": map[string]interface{}{
				"name": "test-deployment",
			},
			"spec": map[string]interface{}{
				"selector": map[string]interface{}{},
			},
		},
	}, releaseNamespace, spec.ResourceSpecOptions{})
}

func defaultInstallableResource(resSpec *spec.ResourceSpec) *resource.InstallableResource {
	return &resource.InstallableResource{
		ResourceSpec:                    resSpec,
		Ownership:                       common.OwnershipRelease,
		FailMode:                        statestore.FailWholeDeployProcessImmediately,
		NoActivityTimeout:               4 * time.Minute,
		ShowLogsOnlyForNumberOfReplicas: 1,
		TrackTerminationMode:            statestore.WaitUntilResourceReady,
		Weight:                          lo.ToPtr(0),
		DeployConditions: map[common.On][]common.Stage{
			common.InstallOnInstall:  {common.StageInstall},
			common.InstallOnUpgrade:  {common.StageInstall},
			common.InstallOnRollback: {common.StageInstall},
		},
		DeletePropagation: metav1.DeletePropagationBackground,
	}
}

func defaultJobResourceSpec(releaseNamespace string) *spec.ResourceSpec {
	return spec.NewResourceSpec(&unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "batch/v1",
			"kind":       "Job",
			"metadata": map[string]interface{}{
				"name": "test-job",
			},
			"spec": map[string]interface{}{},
		},
	}, releaseNamespace, spec.ResourceSpecOptions{})
}

func defaultReleaseNamespaceResourceSpec(releaseNamespace string) *spec.ResourceSpec {
	return spec.NewResourceSpec(&unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "Namespace",
			"metadata": map[string]interface{}{
				"name": releaseNamespace,
			},
		},
	}, releaseNamespace, spec.ResourceSpecOptions{})
}

func defaultResourceSpec(releaseNamespace string) *spec.ResourceSpec {
	return spec.NewResourceSpec(&unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "ConfigMap",
			"metadata": map[string]interface{}{
				"name": "test-configmap",
			},
			"data": map[string]interface{}{
				"key": "value",
			},
		},
	}, releaseNamespace, spec.ResourceSpecOptions{})
}

func runDeletableResourceTest(tc deletableResourceTestCase, s *DeletableResourceSuite) func() {
	return func() {
		if tc.skip {
			s.T().Skip()
		}

		resSpec := tc.inputFunc()

		otherSpecs := tc.otherInputSpec
		if otherSpecs == nil {
			otherSpecs = []*spec.ResourceSpec{}
		}

		res, _ := resource.NewDeletableResource(context.Background(), resSpec, otherSpecs, s.releaseNamespace, resource.DeletableResourceOptions{})

		expectRes := tc.expectFunc(resSpec)

		if !cmp.Equal(expectRes, res, s.cmpOpts) {
			s.T().Fatalf("unexpected deletable resource (-want +got):\n%s", cmp.Diff(expectRes, res, s.cmpOpts...))
		}
	}
}

func runInstallableResourceTest(tc installableResourceTestCase, s *InstallableResourceSuite) func() {
	return func() {
		if tc.skip {
			s.T().Skip()
		}

		resSpec := tc.input()

		var otherResSpecs []*spec.ResourceSpec
		if tc.otherInput != nil {
			otherResSpecs = tc.otherInput()
		}

		res, err := resource.NewInstallableResource(context.Background(), resSpec, otherResSpecs, s.releaseNamespace, resource.InstallableResourceOptions{})
		s.Require().NoError(err)

		expectRes := tc.expect(resSpec)

		if !cmp.Equal(expectRes, res, s.cmpOpts) {
			s.T().Fatalf("unexpected installable resource (-want +got):\n%s", cmp.Diff(expectRes, res, s.cmpOpts...))
		}
	}
}
