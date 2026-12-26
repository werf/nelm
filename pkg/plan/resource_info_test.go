package plan_test

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"
	"github.com/google/go-cmp/cmp/cmpopts"
	"github.com/samber/lo"
	"github.com/stretchr/testify/suite"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/werf/kubedog/pkg/dyntracker/statestore"
	"github.com/werf/logboek"
	"github.com/werf/nelm/v2/pkg/common"
	"github.com/werf/nelm/v2/pkg/kube"
	"github.com/werf/nelm/v2/pkg/kube/fake"
	"github.com/werf/nelm/v2/pkg/log"
	"github.com/werf/nelm/v2/pkg/plan"
	"github.com/werf/nelm/v2/pkg/resource"
	"github.com/werf/nelm/v2/pkg/resource/spec"
	"github.com/werf/nelm/v2/pkg/test"
)

type ResourceInfoSuite struct {
	suite.Suite

	clientFactory    *fake.ClientFactory
	cmpOpts          cmp.Options
	releaseName      string
	releaseNamespace string
}

func (s *ResourceInfoSuite) SetupSubTest() {
	var err error

	s.clientFactory, err = fake.NewClientFactory(context.Background())
	s.Require().NoError(err)
}

func (s *ResourceInfoSuite) SetupSuite() {
	s.releaseName = "test-release"
	s.releaseNamespace = "test-namespace"

	s.cmpOpts = cmp.Options{
		cmpopts.EquateEmpty(),
		test.CompareRegexpOption(),
		test.CompareDependencyOption(),
		test.CompareResourceMetadataOption(s.releaseNamespace),
	}
}

func (s *ResourceInfoSuite) TestBuildDeletableResourceInfo() {
	testCases := []buildDeletableResourceInfoTestCase{
		{
			expect: func(localRes *resource.DeletableResource) *plan.DeletableResourceInfo {
				return defaultDeletableResourceInfo(localRes, s.releaseName, s.releaseNamespace)
			},
			input: func() (*resource.DeletableResource, common.DeployType) {
				return defaultDeletableResource(s.releaseName, s.releaseNamespace), common.DeployTypeUninstall
			},
			name: `for existing resource, uninstall deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.DeletableResource) *plan.DeletableResourceInfo {
				info := defaultDeletableResourceInfo(localRes, s.releaseName, s.releaseNamespace)
				info.GetResult = nil
				info.MustDelete = false
				info.MustTrackAbsence = false

				return info
			},
			input: func() (*resource.DeletableResource, common.DeployType) {
				return defaultDeletableResource(s.releaseName, s.releaseNamespace), common.DeployTypeUninstall
			},
			name: `for non-existing resource, uninstall deploy`,
		},
		{
			expect: func(localRes *resource.DeletableResource) *plan.DeletableResourceInfo {
				info := defaultDeletableResourceInfo(localRes, s.releaseName, s.releaseNamespace)
				info.MustDelete = false
				info.MustTrackAbsence = false
				info.GetResult = nil

				return info
			},
			input: func() (*resource.DeletableResource, common.DeployType) {
				localRes := defaultDeletableResource(s.releaseName, s.releaseNamespace)
				localRes.ResourcePolicies = []common.ResourcePolicy{common.ResourcePolicySkipDelete}

				return localRes, common.DeployTypeUninstall
			},
			name: `for existing resource, keep resource, uninstall deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.DeletableResource) *plan.DeletableResourceInfo {
				info := defaultDeletableResourceInfo(localRes, s.releaseName, s.releaseNamespace)
				info.GetResult = nil
				info.MustDelete = false
				info.MustTrackAbsence = false

				return info
			},
			input: func() (*resource.DeletableResource, common.DeployType) {
				localRes := defaultDeletableResource(s.releaseName, s.releaseNamespace)
				localRes.Ownership = common.OwnershipAnyone

				return localRes, common.DeployTypeUninstall
			},
			name: `for existing resource, owned by anyone, uninstall deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.DeletableResource) *plan.DeletableResourceInfo {
				info := defaultDeletableResourceInfo(localRes, s.releaseName, s.releaseNamespace)
				annos := info.GetResult.GetAnnotations()
				annos["meta.helm.sh/release-name"] = "another-release"
				info.GetResult.SetAnnotations(annos)
				info.MustDelete = false
				info.MustTrackAbsence = false

				return info
			},
			input: func() (*resource.DeletableResource, common.DeployType) {
				return defaultDeletableResource(s.releaseName, s.releaseNamespace), common.DeployTypeUninstall
			},
			name: `for existing resource, with invalid release annotation, uninstall deploy`,
			prepare: func() {
				resSpec := defaultResourceSpec(s.releaseName, s.releaseNamespace)
				annos := resSpec.Unstruct.GetAnnotations()
				annos["meta.helm.sh/release-name"] = "another-release"
				resSpec.Unstruct.SetAnnotations(annos)

				_, err := s.clientFactory.KubeClient().Create(context.Background(), resSpec, kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.DeletableResource) *plan.DeletableResourceInfo {
				info := defaultDeletableResourceInfo(localRes, s.releaseName, s.releaseNamespace)
				info.GetResult.SetAnnotations(lo.OmitByKeys(info.GetResult.GetAnnotations(), []string{"meta.helm.sh/release-name"}))
				info.MustDelete = false
				info.MustTrackAbsence = false

				return info
			},
			input: func() (*resource.DeletableResource, common.DeployType) {
				return defaultDeletableResource(s.releaseName, s.releaseNamespace), common.DeployTypeUninstall
			},
			name: `for existing resource, with non-present release annotation, uninstall deploy`,
			prepare: func() {
				resSpec := defaultResourceSpec(s.releaseName, s.releaseNamespace)
				resSpec.Unstruct.SetAnnotations(lo.OmitByKeys(resSpec.Unstruct.GetAnnotations(), []string{"meta.helm.sh/release-name"}))

				_, err := s.clientFactory.KubeClient().Create(context.Background(), resSpec, kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.DeletableResource) *plan.DeletableResourceInfo {
				info := defaultDeletableResourceInfo(localRes, s.releaseName, s.releaseNamespace)
				info.Stage = common.StagePrePreUninstall

				return info
			},
			input: func() (*resource.DeletableResource, common.DeployType) {
				return defaultDeletableResource(s.releaseName, s.releaseNamespace), common.DeployTypeInstall
			},
			name: `for existing resource, initial deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.DeletableResource) *plan.DeletableResourceInfo {
				info := defaultDeletableResourceInfo(localRes, s.releaseName, s.releaseNamespace)
				info.GetResult = storageResourceSpec("PersistentVolumeClaim", s.releaseName, s.releaseNamespace).Unstruct
				info.MustTrackAbsence = false
				info.Stage = common.StagePrePreUninstall

				return info
			},
			input: func() (*resource.DeletableResource, common.DeployType) {
				return storageDeletableResource("PersistentVolumeClaim", s.releaseName, s.releaseNamespace), common.DeployTypeUpgrade
			},
			name: `for existing PersistentVolumeClaim, upgrade deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), storageResourceSpec("PersistentVolumeClaim", s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.DeletableResource) *plan.DeletableResourceInfo {
				info := defaultDeletableResourceInfo(localRes, s.releaseName, s.releaseNamespace)
				info.GetResult = storageResourceSpec("PersistentVolume", s.releaseName, s.releaseNamespace).Unstruct
				info.MustTrackAbsence = false
				info.Stage = common.StagePrePreUninstall

				return info
			},
			input: func() (*resource.DeletableResource, common.DeployType) {
				return storageDeletableResource("PersistentVolume", s.releaseName, s.releaseNamespace), common.DeployTypeRollback
			},
			name: `for existing PersistentVolume, rollback deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), storageResourceSpec("PersistentVolume", s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.DeletableResource) *plan.DeletableResourceInfo {
				info := defaultDeletableResourceInfo(localRes, s.releaseName, s.releaseNamespace)
				info.GetResult = storageResourceSpec("PersistentVolumeClaim", s.releaseName, s.releaseNamespace).Unstruct

				return info
			},
			input: func() (*resource.DeletableResource, common.DeployType) {
				return storageDeletableResource("PersistentVolumeClaim", s.releaseName, s.releaseNamespace), common.DeployTypeUninstall
			},
			name: `for existing PersistentVolumeClaim, uninstall deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), storageResourceSpec("PersistentVolumeClaim", s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.DeletableResource) *plan.DeletableResourceInfo {
				info := defaultDeletableResourceInfo(localRes, s.releaseName, s.releaseNamespace)
				info.Stage = common.StagePostUninstall

				return info
			},
			input: func() (*resource.DeletableResource, common.DeployType) {
				localRes := defaultDeletableResource(s.releaseName, s.releaseNamespace)
				localRes.DeleteStages = map[common.On]common.Stage{
					common.InstallOnInstall: common.StagePreUninstall,
					common.InstallOnUpgrade: common.StagePostUninstall,
				}

				return localRes, common.DeployTypeUpgrade
			},
			name: `for existing resource with delete stage for upgrade, upgrade deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.DeletableResource) *plan.DeletableResourceInfo {
				info := defaultDeletableResourceInfo(localRes, s.releaseName, s.releaseNamespace)
				info.Stage = common.StagePrePreUninstall

				return info
			},
			input: func() (*resource.DeletableResource, common.DeployType) {
				localRes := defaultDeletableResource(s.releaseName, s.releaseNamespace)
				localRes.DeleteStages = map[common.On]common.Stage{
					common.InstallOnUpgrade: common.StagePostUninstall,
				}

				return localRes, common.DeployTypeRollback
			},
			name: `for existing resource without delete stage for rollback, rollback deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.DeletableResource) *plan.DeletableResourceInfo {
				info := defaultDeletableResourceInfo(localRes, s.releaseName, s.releaseNamespace)
				info.Stage = common.StagePreUninstall

				return info
			},
			input: func() (*resource.DeletableResource, common.DeployType) {
				localRes := defaultDeletableResource(s.releaseName, s.releaseNamespace)
				localRes.DeleteStages = map[common.On]common.Stage{
					common.InstallOnInstall: common.StagePreUninstall,
				}

				return localRes, common.DeployTypeInstall
			},
			name: `for existing resource with delete stage for install, install deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.DeletableResource) *plan.DeletableResourceInfo {
				info := defaultDeletableResourceInfo(localRes, s.releaseName, s.releaseNamespace)
				info.Stage = common.StagePreUninstall

				return info
			},
			input: func() (*resource.DeletableResource, common.DeployType) {
				localRes := defaultDeletableResource(s.releaseName, s.releaseNamespace)
				localRes.DeleteStages = map[common.On]common.Stage{
					common.InstallOnDelete: common.StagePreUninstall,
				}

				return localRes, common.DeployTypeUninstall
			},
			name: `for existing resource with delete stage for uninstall, uninstall deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.DeletableResource) *plan.DeletableResourceInfo {
				info := defaultDeletableResourceInfo(localRes, s.releaseName, s.releaseNamespace)
				info.GetResult = storageResourceSpec("PersistentVolumeClaim", s.releaseName, s.releaseNamespace).Unstruct
				info.MustTrackAbsence = false
				info.Stage = common.StagePreUninstall

				return info
			},
			input: func() (*resource.DeletableResource, common.DeployType) {
				localRes := storageDeletableResource("PersistentVolumeClaim", s.releaseName, s.releaseNamespace)
				localRes.DeleteStages = map[common.On]common.Stage{
					common.InstallOnDelete: common.StagePreUninstall,
				}

				return localRes, common.DeployTypeUninstall
			},
			name: `for existing PersistentVolumeClaim with pre-delete stage, uninstall deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), storageResourceSpec("PersistentVolumeClaim", s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.DeletableResource) *plan.DeletableResourceInfo {
				info := defaultDeletableResourceInfo(localRes, s.releaseName, s.releaseNamespace)
				info.GetResult = storageResourceSpec("PersistentVolume", s.releaseName, s.releaseNamespace).Unstruct
				info.Stage = common.StagePostUninstall

				return info
			},
			input: func() (*resource.DeletableResource, common.DeployType) {
				localRes := storageDeletableResource("PersistentVolume", s.releaseName, s.releaseNamespace)
				localRes.DeleteStages = map[common.On]common.Stage{
					common.InstallOnDelete: common.StagePostUninstall,
				}

				return localRes, common.DeployTypeUninstall
			},
			name: `for existing PersistentVolume with post-delete stage, uninstall deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), storageResourceSpec("PersistentVolume", s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.DeletableResource) *plan.DeletableResourceInfo {
				info := defaultDeletableResourceInfo(localRes, s.releaseName, s.releaseNamespace)
				info.GetResult = storageResourceSpec("PersistentVolumeClaim", s.releaseName, s.releaseNamespace).Unstruct
				info.MustTrackAbsence = false
				info.Stage = common.StagePostUninstall

				return info
			},
			input: func() (*resource.DeletableResource, common.DeployType) {
				localRes := storageDeletableResource("PersistentVolumeClaim", s.releaseName, s.releaseNamespace)
				localRes.DeleteStages = map[common.On]common.Stage{
					common.InstallOnUpgrade: common.StagePostUninstall,
				}

				return localRes, common.DeployTypeUpgrade
			},
			name: `for existing PersistentVolumeClaim with post-upgrade stage, upgrade deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), storageResourceSpec("PersistentVolumeClaim", s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
	}

	for _, tc := range testCases {
		s.Run(tc.name, runBuildDeletableResourceInfoTest(tc, s))
	}
}

func (s *ResourceInfoSuite) TestBuildInstallableResourceInfo() {
	testCases := []buildInstallableResourceInfoTestCase{
		{
			expect: func(localRes *resource.InstallableResource) []*plan.InstallableResourceInfo {
				return []*plan.InstallableResourceInfo{defaultInstallableResourceInfo(localRes)}
			},
			input: func() (*resource.InstallableResource, common.DeployType, bool) {
				return defaultInstallableResource(s.releaseName, s.releaseNamespace), common.DeployTypeInitial, false
			},
			name: `for non-existing resource, initial deploy`,
		},
		{
			expect: func(localRes *resource.InstallableResource) []*plan.InstallableResourceInfo {
				info := defaultInstallableResourceInfo(localRes)
				info.GetResult = defaultResourceSpec(s.releaseName, s.releaseNamespace).Unstruct
				info.DryApplyResult = updatedResourceSpec(&s.Suite, s.releaseName, s.releaseNamespace).Unstruct
				info.MustInstall = plan.ResourceInstallTypeUpdate

				return []*plan.InstallableResourceInfo{info}
			},
			input: func() (*resource.InstallableResource, common.DeployType, bool) {
				return updatedInstallableResource(&s.Suite, s.releaseName, s.releaseNamespace), common.DeployTypeInitial, false
			},
			name: `for outdated resource, initial deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.InstallableResource) []*plan.InstallableResourceInfo {
				info := defaultInstallableResourceInfo(localRes)
				info.GetResult = defaultResourceSpec(s.releaseName, s.releaseNamespace).Unstruct
				info.DryApplyResult = defaultResourceSpec(s.releaseName, s.releaseNamespace).Unstruct
				info.MustInstall = plan.ResourceInstallTypeNone
				info.MustTrackReadiness = false

				return []*plan.InstallableResourceInfo{info}
			},
			input: func() (*resource.InstallableResource, common.DeployType, bool) {
				return defaultInstallableResource(s.releaseName, s.releaseNamespace), common.DeployTypeInitial, false
			},
			name: `for up-to-date resource, initial deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.InstallableResource) []*plan.InstallableResourceInfo {
				info := defaultInstallableResourceInfo(localRes)
				info.GetResult = defaultResourceSpec(s.releaseName, s.releaseNamespace).Unstruct
				info.DryApplyResult = updatedResourceSpec(&s.Suite, s.releaseName, s.releaseNamespace).Unstruct
				info.MustInstall = plan.ResourceInstallTypeRecreate

				return []*plan.InstallableResourceInfo{info}
			},
			input: func() (*resource.InstallableResource, common.DeployType, bool) {
				localRes := updatedInstallableResource(&s.Suite, s.releaseName, s.releaseNamespace)
				localRes.Recreate = true

				return localRes, common.DeployTypeInitial, false
			},
			name: `for outdated resource, recreate instead of apply, initial deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.InstallableResource) []*plan.InstallableResourceInfo {
				info := defaultInstallableResourceInfo(localRes)
				info.GetResult = defaultResourceSpec(s.releaseName, s.releaseNamespace).Unstruct
				info.DryApplyResult = defaultResourceSpec(s.releaseName, s.releaseNamespace).Unstruct
				info.MustInstall = plan.ResourceInstallTypeNone
				info.MustDeleteOnSuccessfulInstall = true
				info.StageDeleteOnSuccessfulInstall = common.StageUninstall

				return []*plan.InstallableResourceInfo{info}
			},
			input: func() (*resource.InstallableResource, common.DeployType, bool) {
				localRes := defaultInstallableResource(s.releaseName, s.releaseNamespace)
				localRes.DeleteOnSucceeded = true

				return localRes, common.DeployTypeInitial, false
			},
			name: `for up-to-date resource, delete after, initial deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.InstallableResource) []*plan.InstallableResourceInfo {
				info := defaultInstallableResourceInfo(localRes)
				info.GetResult = defaultResourceSpec(s.releaseName, s.releaseNamespace).Unstruct
				info.DryApplyResult = defaultResourceSpec(s.releaseName, s.releaseNamespace).Unstruct
				info.MustTrackReadiness = false
				info.MustInstall = plan.ResourceInstallTypeNone
				info.MustDeleteOnFailedInstall = false

				return []*plan.InstallableResourceInfo{info}
			},
			input: func() (*resource.InstallableResource, common.DeployType, bool) {
				localRes := defaultInstallableResource(s.releaseName, s.releaseNamespace)
				localRes.DeleteOnFailed = true

				return localRes, common.DeployTypeInitial, false
			},
			name: `for up-to-date resource, delete on failure, initial deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.InstallableResource) []*plan.InstallableResourceInfo {
				return []*plan.InstallableResourceInfo{defaultInstallableResourceInfo(localRes)}
			},
			input: func() (*resource.InstallableResource, common.DeployType, bool) {
				return defaultInstallableResource(s.releaseName, s.releaseNamespace), common.DeployTypeUpgrade, false
			},
			name: `for non-existing resource, upgrade deploy`,
		},
		{
			expect: func(localRes *resource.InstallableResource) []*plan.InstallableResourceInfo {
				info := defaultInstallableResourceInfo(localRes)
				info.GetResult = defaultResourceSpec(s.releaseName, s.releaseNamespace).Unstruct
				info.DryApplyResult = updatedResourceSpec(&s.Suite, s.releaseName, s.releaseNamespace).Unstruct
				info.MustInstall = plan.ResourceInstallTypeUpdate

				return []*plan.InstallableResourceInfo{info}
			},
			input: func() (*resource.InstallableResource, common.DeployType, bool) {
				return updatedInstallableResource(&s.Suite, s.releaseName, s.releaseNamespace), common.DeployTypeUpgrade, false
			},
			name: `for outdated resource, upgrade deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.InstallableResource) []*plan.InstallableResourceInfo {
				info := defaultInstallableResourceInfo(localRes)
				info.GetResult = defaultResourceSpec(s.releaseName, s.releaseNamespace).Unstruct
				info.DryApplyResult = defaultResourceSpec(s.releaseName, s.releaseNamespace).Unstruct
				info.MustInstall = plan.ResourceInstallTypeNone
				info.MustTrackReadiness = false

				return []*plan.InstallableResourceInfo{info}
			},
			input: func() (*resource.InstallableResource, common.DeployType, bool) {
				return defaultInstallableResource(s.releaseName, s.releaseNamespace), common.DeployTypeUpgrade, false
			},
			name: `for up-to-date resource, upgrade deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.InstallableResource) []*plan.InstallableResourceInfo {
				info := defaultInstallableResourceInfo(localRes)
				info.GetResult = defaultResourceSpec(s.releaseName, s.releaseNamespace).Unstruct
				info.DryApplyResult = updatedResourceSpec(&s.Suite, s.releaseName, s.releaseNamespace).Unstruct
				info.MustInstall = plan.ResourceInstallTypeRecreate

				return []*plan.InstallableResourceInfo{info}
			},
			input: func() (*resource.InstallableResource, common.DeployType, bool) {
				localRes := updatedInstallableResource(&s.Suite, s.releaseName, s.releaseNamespace)
				localRes.Recreate = true

				return localRes, common.DeployTypeUpgrade, false
			},
			name: `for outdated resource, recreate instead of apply, upgrade deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.InstallableResource) []*plan.InstallableResourceInfo {
				info := defaultInstallableResourceInfo(localRes)
				info.GetResult = defaultResourceSpec(s.releaseName, s.releaseNamespace).Unstruct
				info.DryApplyResult = defaultResourceSpec(s.releaseName, s.releaseNamespace).Unstruct
				info.MustInstall = plan.ResourceInstallTypeNone
				info.MustTrackReadiness = true

				return []*plan.InstallableResourceInfo{info}
			},
			input: func() (*resource.InstallableResource, common.DeployType, bool) {
				return defaultInstallableResource(s.releaseName, s.releaseNamespace), common.DeployTypeUpgrade, true
			},
			name: `for up-to-date resource, previous release failed, upgrade deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.InstallableResource) []*plan.InstallableResourceInfo {
				return []*plan.InstallableResourceInfo{}
			},
			input: func() (*resource.InstallableResource, common.DeployType, bool) {
				return defaultInstallableResource(s.releaseName, s.releaseNamespace), common.DeployTypeUninstall, false
			},
			name: `for non-existing resource, uninstall deploy`,
		},
		{
			expect: func(localRes *resource.InstallableResource) []*plan.InstallableResourceInfo {
				info := defaultInstallableResourceInfo(localRes)
				info.MustInstall = plan.ResourceInstallTypeNone
				info.MustTrackReadiness = false

				return []*plan.InstallableResourceInfo{info}
			},
			input: func() (*resource.InstallableResource, common.DeployType, bool) {
				localRes := defaultInstallableResource(s.releaseName, s.releaseNamespace)
				localRes.ResourcePolicies = []common.ResourcePolicy{common.ResourcePolicySkipCreate}

				return localRes, common.DeployTypeInitial, false
			},
			name: `for non-existing resource with skip-create, initial deploy`,
		},
		{
			expect: func(localRes *resource.InstallableResource) []*plan.InstallableResourceInfo {
				info := defaultInstallableResourceInfo(localRes)
				info.GetResult = defaultResourceSpec(s.releaseName, s.releaseNamespace).Unstruct
				info.DryApplyResult = updatedResourceSpec(&s.Suite, s.releaseName, s.releaseNamespace).Unstruct
				info.MustInstall = plan.ResourceInstallTypeNone
				info.MustTrackReadiness = false

				return []*plan.InstallableResourceInfo{info}
			},
			input: func() (*resource.InstallableResource, common.DeployType, bool) {
				localRes := updatedInstallableResource(&s.Suite, s.releaseName, s.releaseNamespace)
				localRes.ResourcePolicies = []common.ResourcePolicy{common.ResourcePolicySkipUpdate}

				return localRes, common.DeployTypeInitial, false
			},
			name: `for outdated resource with skip-update, initial deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
		{
			expect: func(localRes *resource.InstallableResource) []*plan.InstallableResourceInfo {
				info := defaultInstallableResourceInfo(localRes)
				info.GetResult = defaultResourceSpec(s.releaseName, s.releaseNamespace).Unstruct
				info.DryApplyResult = updatedResourceSpec(&s.Suite, s.releaseName, s.releaseNamespace).Unstruct
				info.MustInstall = plan.ResourceInstallTypeNone
				info.MustTrackReadiness = false

				return []*plan.InstallableResourceInfo{info}
			},
			input: func() (*resource.InstallableResource, common.DeployType, bool) {
				localRes := updatedInstallableResource(&s.Suite, s.releaseName, s.releaseNamespace)
				localRes.Recreate = true
				localRes.ResourcePolicies = []common.ResourcePolicy{common.ResourcePolicySkipRecreate}

				return localRes, common.DeployTypeInitial, false
			},
			name: `for outdated resource with skip-recreate, initial deploy`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
	}

	for _, tc := range testCases {
		s.Run(tc.name, runBuildInstallableResourceInfoTest(tc, s))
	}
}

func (s *ResourceInfoSuite) TestBuildInstallableResourceInfoRecreatesHookWithHelmResourcePolicyKeep() {
	s.Run("existing hook with helm.sh/resource-policy keep and default hook-delete-policy, upgrade", func() {
		_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
			DefaultNamespace: s.releaseNamespace,
		})
		s.Require().NoError(err)

		resSpec := defaultResourceSpec(s.releaseName, s.releaseNamespace)
		resSpec.SetAnnotations(lo.Assign(resSpec.Annotations, map[string]string{
			"helm.sh/hook":            "pre-install,pre-upgrade",
			"helm.sh/resource-policy": "keep",
		}))
		resSpec.StoreAs = common.StoreAsHook

		localRes, err := resource.NewInstallableResource(context.Background(), resSpec, nil, s.releaseNamespace, resource.InstallableResourceOptions{})
		s.Require().NoError(err)
		s.Require().True(localRes.Recreate)
		s.Require().Contains(localRes.ResourcePolicies, common.ResourcePolicySkipDelete)

		resInfos, err := plan.BuildInstallableResourceInfo(context.Background(), localRes, common.DeployTypeUpgrade, s.releaseNamespace, false, true, s.clientFactory, plan.BuildResourceInfosOptions{}, nil, nil, nil)
		s.Require().NoError(err)
		s.Require().NotEmpty(resInfos)

		for _, info := range resInfos {
			s.Equal(plan.ResourceInstallTypeRecreate, info.MustInstall)
		}
	})
}

func (s *ResourceInfoSuite) TestBuildInstallableResourceInfoTerminatingWarning() {
	terminatingSpec := func(resSpec *spec.ResourceSpec) *spec.ResourceSpec {
		resSpec.Unstruct.SetDeletionTimestamp(lo.ToPtr(metav1.Now()))
		resSpec.Unstruct.SetFinalizers([]string{"example.com/finalizer"})

		return resSpec
	}

	build := func(localRes *resource.InstallableResource, deployType common.DeployType, prevRelFailed bool) ([]*plan.InstallableResourceInfo, string) {
		var output bytes.Buffer

		ctx := logboek.NewContext(context.Background(), logboek.NewLogger(&output, &output))

		resInfos, err := plan.BuildInstallableResourceInfo(ctx, localRes, deployType, s.releaseNamespace, prevRelFailed, true, s.clientFactory, plan.BuildResourceInfosOptions{}, nil, nil, nil)
		s.Require().NoError(err)
		s.Require().Len(resInfos, 1)

		return resInfos, output.String()
	}

	create := func(resSpec *spec.ResourceSpec) {
		_, err := s.clientFactory.KubeClient().Create(context.Background(), resSpec, kube.KubeClientCreateOptions{
			DefaultNamespace: s.releaseNamespace,
		})
		s.Require().NoError(err)
	}

	for _, deployType := range []common.DeployType{common.DeployTypeInstall, common.DeployTypeUpgrade, common.DeployTypeRollback} {
		s.Run(fmt.Sprintf("terminating ConfigMap warns without changing the plan, %s", deployType), func() {
			create(terminatingSpec(defaultResourceSpec(s.releaseName, s.releaseNamespace)))

			resInfos, output := build(defaultInstallableResource(s.releaseName, s.releaseNamespace), deployType, deployType == common.DeployTypeRollback)

			s.Contains(output, `Resource "ConfigMap/test-configmap" is being deleted`)
			s.NotContains(output, "fail to schedule")
			s.Equal(plan.ResourceInstallTypeNone, resInfos[0].MustInstall)
			s.Equal(deployType == common.DeployTypeRollback, resInfos[0].MustTrackReadiness)
		})

		s.Run(fmt.Sprintf("live ConfigMap does not warn, %s", deployType), func() {
			create(defaultResourceSpec(s.releaseName, s.releaseNamespace))

			resInfos, output := build(defaultInstallableResource(s.releaseName, s.releaseNamespace), deployType, deployType == common.DeployTypeRollback)

			s.NotContains(output, "is being deleted")
			s.Equal(plan.ResourceInstallTypeNone, resInfos[0].MustInstall)
			s.Equal(deployType == common.DeployTypeRollback, resInfos[0].MustTrackReadiness)
		})
	}

	for _, kind := range []string{"PersistentVolumeClaim", "PersistentVolume"} {
		s.Run(fmt.Sprintf("terminating %s warns about pods", kind), func() {
			create(terminatingSpec(storageResourceSpec(kind, s.releaseName, s.releaseNamespace)))

			localRes := defaultInstallableResource(s.releaseName, s.releaseNamespace)
			localRes.ResourceSpec = storageResourceSpec(kind, s.releaseName, s.releaseNamespace)

			_, output := build(localRes, common.DeployTypeRollback, true)

			s.Contains(output, fmt.Sprintf(`Resource "%s/test-storage`, kind))
			s.Contains(output, "is being deleted")
			s.Contains(output, "fail to schedule")
		})
	}

	s.Run("terminating outdated ConfigMap warns and is still updated", func() {
		create(terminatingSpec(defaultResourceSpec(s.releaseName, s.releaseNamespace)))

		resInfos, output := build(updatedInstallableResource(&s.Suite, s.releaseName, s.releaseNamespace), common.DeployTypeUpgrade, false)

		s.Contains(output, "is being deleted")
		s.Equal(plan.ResourceInstallTypeUpdate, resInfos[0].MustInstall)
		s.True(resInfos[0].MustTrackReadiness)
	})

	s.Run("absent resource does not warn", func() {
		resInfos, output := build(defaultInstallableResource(s.releaseName, s.releaseNamespace), common.DeployTypeUpgrade, false)

		s.NotContains(output, "is being deleted")
		s.Equal(plan.ResourceInstallTypeCreate, resInfos[0].MustInstall)
	})

	s.Run("terminating resource to be recreated does not warn", func() {
		create(terminatingSpec(defaultResourceSpec(s.releaseName, s.releaseNamespace)))

		localRes := defaultInstallableResource(s.releaseName, s.releaseNamespace)
		localRes.Recreate = true

		resInfos, output := build(localRes, common.DeployTypeUpgrade, false)

		s.NotContains(output, "is being deleted")
		s.Equal(plan.ResourceInstallTypeRecreate, resInfos[0].MustInstall)
	})
}

func (s *ResourceInfoSuite) TestBuildResourceInfos() {
	testCases := []buildResourceInfosTestCase{
		{
			expect: func(instResources []*resource.InstallableResource, delResources []*resource.DeletableResource) ([]*plan.InstallableResourceInfo, []*plan.DeletableResourceInfo) {
				return []*plan.InstallableResourceInfo{defaultInstallableResourceInfo(instResources[0])}, []*plan.DeletableResourceInfo{}
			},
			input: func() ([]*resource.InstallableResource, []*resource.DeletableResource, common.DeployType, bool) {
				return []*resource.InstallableResource{defaultInstallableResource(s.releaseName, s.releaseNamespace)}, []*resource.DeletableResource{}, common.DeployTypeInitial, false
			},
			name: `for installable resource`,
		},
		{
			expect: func(instResources []*resource.InstallableResource, delResources []*resource.DeletableResource) ([]*plan.InstallableResourceInfo, []*plan.DeletableResourceInfo) {
				info0 := defaultInstallableResourceInfo(instResources[0])
				info1 := defaultInstallableResourceInfo(instResources[1])
				info1.Iteration = 1

				return []*plan.InstallableResourceInfo{info0, info1}, []*plan.DeletableResourceInfo{}
			},
			input: func() ([]*resource.InstallableResource, []*resource.DeletableResource, common.DeployType, bool) {
				return []*resource.InstallableResource{defaultInstallableResource(s.releaseName, s.releaseNamespace), defaultInstallableResource(s.releaseName, s.releaseNamespace)}, []*resource.DeletableResource{}, common.DeployTypeInitial, false
			},
			name: `for duplicated installable resource`,
		},
		{
			expect: func(instResources []*resource.InstallableResource, delResources []*resource.DeletableResource) ([]*plan.InstallableResourceInfo, []*plan.DeletableResourceInfo) {
				return []*plan.InstallableResourceInfo{}, []*plan.DeletableResourceInfo{defaultDeletableResourceInfo(delResources[0], s.releaseName, s.releaseNamespace)}
			},
			input: func() ([]*resource.InstallableResource, []*resource.DeletableResource, common.DeployType, bool) {
				return []*resource.InstallableResource{}, []*resource.DeletableResource{defaultDeletableResource(s.releaseName, s.releaseNamespace)}, common.DeployTypeUninstall, false
			},
			name: `for deletable resource`,
			prepare: func() {
				_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
					DefaultNamespace: s.releaseNamespace,
				})
				s.Require().NoError(err)
			},
		},
	}

	for _, tc := range testCases {
		s.Run(tc.name, runBuildResourceInfosTest(tc, s))
	}
}

func (s *ResourceInfoSuite) TestBuildResourceInfosDiffPatches() {
	s.Run(`outdated resource yields update without a diff patch`, func() {
		_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
			DefaultNamespace: s.releaseNamespace,
		})
		s.Require().NoError(err)

		localRes := updatedInstallableResource(&s.Suite, s.releaseName, s.releaseNamespace)

		infos, err := plan.BuildResourceInfos(context.Background(), common.DeployTypeInitial, plan.TestResources(s.T(), common.DeployTypeInitial, s.releaseName, s.releaseNamespace, []*resource.InstallableResource{localRes}, nil), false, s.clientFactory, plan.BuildResourceInfosOptions{
			NetworkParallelism: 10,
		})
		s.Require().NoError(err)

		instResInfos := infos.Installable
		s.Require().Len(instResInfos, 1)
		s.Require().Equal(plan.ResourceInstallTypeUpdate, instResInfos[0].MustInstall)
	})

	s.Run(`matching diff patch cancels the drift`, func() {
		_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
			DefaultNamespace: s.releaseNamespace,
		})
		s.Require().NoError(err)

		localRes := updatedInstallableResource(&s.Suite, s.releaseName, s.releaseNamespace)

		diffPatches, err := spec.CompilePatches([]spec.Patch{{Patch: `del(.data.key2)`}})
		s.Require().NoError(err)

		infos, err := plan.BuildResourceInfos(context.Background(), common.DeployTypeInitial, plan.TestResources(s.T(), common.DeployTypeInitial, s.releaseName, s.releaseNamespace, []*resource.InstallableResource{localRes}, nil), false, s.clientFactory, plan.BuildResourceInfosOptions{
			NetworkParallelism: 10,
			DiffPatches:        diffPatches,
		})
		s.Require().NoError(err)

		instResInfos := infos.Installable
		s.Require().Len(instResInfos, 1)
		s.Require().Equal(plan.ResourceInstallTypeNone, instResInfos[0].MustInstall)
	})

	s.Run(`diff patch debug output names the diffed resource side`, func() {
		_, err := s.clientFactory.KubeClient().Create(context.Background(), defaultResourceSpec(s.releaseName, s.releaseNamespace), kube.KubeClientCreateOptions{
			DefaultNamespace: s.releaseNamespace,
		})
		s.Require().NoError(err)

		var output bytes.Buffer

		ctx := logboek.NewContext(context.Background(), logboek.NewLogger(&output, &output))
		previousLevel := log.Default.Level(ctx)
		log.Default.SetLevel(ctx, log.DebugLevel)
		s.T().Cleanup(func() { log.Default.SetLevel(ctx, previousLevel) })

		localRes := updatedInstallableResource(&s.Suite, s.releaseName, s.releaseNamespace)

		diffPatches, err := spec.CompilePatches([]spec.Patch{{Patch: `debug("diff marker") | del(.data.key2)`}})
		s.Require().NoError(err)

		infos, err := plan.BuildResourceInfos(ctx, common.DeployTypeInitial, plan.TestResources(s.T(), common.DeployTypeInitial, s.releaseName, s.releaseNamespace, []*resource.InstallableResource{localRes}, nil), false, s.clientFactory, plan.BuildResourceInfosOptions{
			NetworkParallelism: 10,
			DiffPatches:        diffPatches,
		})
		s.Require().NoError(err)

		instResInfos := infos.Installable
		s.Require().Len(instResInfos, 1)
		s.Require().Equal(plan.ResourceInstallTypeNone, instResInfos[0].MustInstall)

		s.Contains(output.String(), "Applying diff patch #1 to live version of resource \"ConfigMap/test-configmap\": diff marker\n")
		s.Contains(output.String(), "Applying diff patch #1 to dry-apply version of resource \"ConfigMap/test-configmap\": diff marker\n")
		s.NotContains(output.String(), `["DEBUG:",`)
	})
}

type buildInstallableResourceInfoTestCase struct {
	expect  func(*resource.InstallableResource) []*plan.InstallableResourceInfo
	input   func() (localRes *resource.InstallableResource, deployType common.DeployType, prevRelFailed bool)
	name    string
	prepare func()
	skip    bool
}

type buildDeletableResourceInfoTestCase struct {
	expect  func(*resource.DeletableResource) *plan.DeletableResourceInfo
	input   func() (localRes *resource.DeletableResource, deployType common.DeployType)
	name    string
	prepare func()
	skip    bool
}

type buildResourceInfosTestCase struct {
	expect  func([]*resource.InstallableResource, []*resource.DeletableResource) ([]*plan.InstallableResourceInfo, []*plan.DeletableResourceInfo)
	input   func() (instResources []*resource.InstallableResource, delResources []*resource.DeletableResource, deployType common.DeployType, prevRelFailed bool)
	name    string
	prepare func()
	skip    bool
}

func TestResourceSuites(t *testing.T) {
	suite.Run(t, new(ResourceInfoSuite))
}

func updatedInstallableResource(s *suite.Suite, releaseName, releaseNamespace string) *resource.InstallableResource {
	res := defaultInstallableResource(releaseName, releaseNamespace)
	res.ResourceSpec = updatedResourceSpec(s, releaseName, releaseNamespace)

	return res
}

func defaultDeletableResource(releaseName, releaseNamespace string) *resource.DeletableResource {
	return &resource.DeletableResource{
		ResourceMeta: defaultResourceSpec(releaseName, releaseNamespace).ResourceMeta,
		Ownership:    common.OwnershipRelease,
	}
}

func defaultDeletableResourceInfo(localRes *resource.DeletableResource, releaseName, releaseNamespace string) *plan.DeletableResourceInfo {
	return &plan.DeletableResourceInfo{
		ResourceMeta:     localRes.ResourceMeta,
		GetResult:        defaultResourceSpec(releaseName, releaseNamespace).Unstruct,
		LocalResource:    localRes,
		MustDelete:       true,
		MustTrackAbsence: true,
		Stage:            common.StageUninstall,
	}
}

func defaultInstallableResource(releaseName, releaseNamespace string) *resource.InstallableResource {
	return &resource.InstallableResource{
		ResourceSpec:                    defaultResourceSpec(releaseName, releaseNamespace),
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
	}
}

func storageDeletableResource(kind, releaseName, releaseNamespace string) *resource.DeletableResource {
	return &resource.DeletableResource{
		ResourceMeta: storageResourceSpec(kind, releaseName, releaseNamespace).ResourceMeta,
		Ownership:    common.OwnershipRelease,
	}
}

func updatedResourceSpec(s *suite.Suite, releaseName, releaseNamespace string) *spec.ResourceSpec {
	resSpec := defaultResourceSpec(releaseName, releaseNamespace)

	err := unstructured.SetNestedField(resSpec.Unstruct.UnstructuredContent(), "value2", "data", "key2")
	s.Require().NoError(err)

	return resSpec
}

func defaultInstallableResourceInfo(localRes *resource.InstallableResource) *plan.InstallableResourceInfo {
	return &plan.InstallableResourceInfo{
		ResourceMeta:       localRes.ResourceMeta,
		LocalResource:      localRes,
		MustInstall:        plan.ResourceInstallTypeCreate,
		MustTrackReadiness: true,
		FailMode:           localRes.FailMode,
		Stage:              common.StageInstall,
	}
}

func defaultResourceSpec(releaseName, releaseNamespace string) *spec.ResourceSpec {
	resSpec := spec.NewResourceSpec(&unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "ConfigMap",
			"metadata": map[string]interface{}{
				"name": "test-configmap",
				"annotations": map[string]interface{}{
					"meta.helm.sh/release-name":      releaseName,
					"meta.helm.sh/release-namespace": releaseNamespace,
				},
				"labels": map[string]interface{}{
					"app.kubernetes.io/managed-by": "Helm",
				},
			},
			"data": map[string]interface{}{
				"key": "value",
			},
		},
	}, releaseNamespace, spec.ResourceSpecOptions{})
	resSpec.Unstruct.SetNamespace(releaseNamespace)

	return resSpec
}

func runBuildDeletableResourceInfoTest(tc buildDeletableResourceInfoTestCase, s *ResourceInfoSuite) func() {
	return func() {
		if tc.skip {
			s.T().Skip()
		}

		if tc.prepare != nil {
			tc.prepare()
		}

		localRes, deployType := tc.input()

		resInfo, err := plan.BuildDeletableResourceInfo(context.Background(), localRes, deployType, s.releaseName, s.releaseNamespace, s.clientFactory)
		s.Require().NoError(err)

		expectResInfo := tc.expect(localRes)

		if !cmp.Equal(expectResInfo, resInfo, s.cmpOpts) {
			s.T().Fatalf("unexpected deletable resource info (-want +got):\n%s", cmp.Diff(expectResInfo, resInfo, s.cmpOpts...))
		}
	}
}

func runBuildInstallableResourceInfoTest(tc buildInstallableResourceInfoTestCase, s *ResourceInfoSuite) func() {
	return func() {
		if tc.skip {
			s.T().Skip()
		}

		if tc.prepare != nil {
			tc.prepare()
		}

		localRes, deployType, prevRelFailed := tc.input()

		resInfos, err := plan.BuildInstallableResourceInfo(context.Background(), localRes, deployType, s.releaseNamespace, prevRelFailed, true, s.clientFactory, plan.BuildResourceInfosOptions{}, nil, nil, nil)
		s.Require().NoError(err)

		expectResInfos := tc.expect(localRes)

		if !cmp.Equal(expectResInfos, resInfos, s.cmpOpts) {
			s.T().Fatalf("unexpected installable resource infos (-want +got):\n%s", cmp.Diff(expectResInfos, resInfos, s.cmpOpts...))
		}
	}
}

func runBuildResourceInfosTest(tc buildResourceInfosTestCase, s *ResourceInfoSuite) func() {
	return func() {
		if tc.skip {
			s.T().Skip()
		}

		if tc.prepare != nil {
			tc.prepare()
		}

		instResources, delResources, deployType, prevRelFailed := tc.input()

		infos, err := plan.BuildResourceInfos(context.Background(), deployType, plan.TestResources(s.T(), deployType, s.releaseName, s.releaseNamespace, instResources, delResources), prevRelFailed, s.clientFactory, plan.BuildResourceInfosOptions{
			NetworkParallelism: 10,
		})
		s.Require().NoError(err)

		instResInfos, delResInfos := infos.Installable, infos.Deletable

		expectInstResInfos, expectDelResInfos := tc.expect(instResources, delResources)

		if !cmp.Equal(expectInstResInfos, instResInfos, s.cmpOpts) {
			s.T().Fatalf("unexpected installable resource infos (-want +got):\n%s", cmp.Diff(expectInstResInfos, instResInfos, s.cmpOpts...))
		}

		if !cmp.Equal(expectDelResInfos, delResInfos, s.cmpOpts) {
			s.T().Fatalf("unexpected deletable resource infos (-want +got):\n%s", cmp.Diff(expectDelResInfos, delResInfos, s.cmpOpts...))
		}
	}
}

func storageResourceSpec(kind, releaseName, releaseNamespace string) *spec.ResourceSpec {
	resSpec := spec.NewResourceSpec(&unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "v1",
			"kind":       kind,
			"metadata": map[string]interface{}{
				"name": "test-storage",
				"annotations": map[string]interface{}{
					"meta.helm.sh/release-name":      releaseName,
					"meta.helm.sh/release-namespace": releaseNamespace,
				},
				"labels": map[string]interface{}{
					"app.kubernetes.io/managed-by": "Helm",
				},
			},
		},
	}, releaseNamespace, spec.ResourceSpecOptions{})

	if kind == "PersistentVolumeClaim" {
		resSpec.Unstruct.SetNamespace(releaseNamespace)
	}

	return resSpec
}
