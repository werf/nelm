package action

import (
	"context"
	"fmt"
	"os"
	"sort"
	"sync/atomic"
	"time"

	"github.com/gookit/color"
	"github.com/samber/lo"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/werf/kubedog/pkg/dyntracker/logstore"
	"github.com/werf/kubedog/pkg/dyntracker/statestore"
	kdutil "github.com/werf/kubedog/pkg/dyntracker/util"
	"github.com/werf/nelm/v2/pkg/common"
	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/kube"
	"github.com/werf/nelm/v2/pkg/log"
	"github.com/werf/nelm/v2/pkg/plan"
	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource"
	"github.com/werf/nelm/v2/pkg/resource/spec"
	"github.com/werf/nelm/v2/pkg/track"
	"github.com/werf/nelm/v2/pkg/util"
)

const DefaultReleaseRollbackLogLevel = log.InfoLevel

type ReleaseRollbackOptions struct {
	common.KubeConnectionOptions
	common.ResourceValidationOptions
	common.TrackingOptions

	// DefaultDeletePropagation sets the deletion propagation policy for resource deletions.
	DefaultDeletePropagation string
	// DefaultPatchesDisable, when true, ignores chart-shipped patches.yaml files
	// (from the top-level chart and subcharts of the rolled-back revision).
	DefaultPatchesDisable bool
	// ExtraRuntimeAnnotations are additional annotations to add to resources at runtime during rollback.
	// These are added during resource creation/update but not stored in the release.
	ExtraRuntimeAnnotations map[string]string
	// ExtraRuntimeLabels are additional labels to add to resources at runtime during rollback.
	// These are added during resource creation/update but not stored in the release.
	ExtraRuntimeLabels map[string]string
	// ForceAdoption, when true, allows adopting resources that belong to a different Helm release.
	// WARNING: This can lead to conflicts if resources are managed by multiple releases.
	ForceAdoption bool
	// LegacyNoReleaseLock, when true, disables acquiring the werf-synchronization release lock in the cluster.
	LegacyNoReleaseLock bool
	// LegacyPatches are patch rules supplied programmatically, applied after
	// chart-shipped and PatchesFiles rules. Rules are UNSCOPED: use Match.Charts to
	// constrain a rule to a (sub)chart, which matches chart path segments and so does not
	// reach nested sub-subcharts unless they are listed too. Nothing is rendered during a rollback,
	// so only diff patches (drift detection) have an effect here.
	LegacyPatches spec.Patches
	// NetworkParallelism limits the number of concurrent network-related operations (API calls, resource fetches).
	// Defaults to DefaultNetworkParallelism if not set or <= 0.
	NetworkParallelism int
	// NoRemoveManualChanges, when true, preserves fields manually added to resources in the cluster
	// that are not present in the chart manifests. By default, such fields are removed during rollback.
	NoRemoveManualChanges bool
	// NoShowNotes, when true, suppresses printing of NOTES.txt after successful rollback.
	// NOTES.txt typically contains usage instructions and next steps.
	NoShowNotes bool
	// PatchesFiles are paths to additional patches files applied on top of
	// chart-shipped ones during the rollback plan. Nothing is rendered during a
	// rollback, so only diff patches (drift detection) have an effect here.
	PatchesFiles []string
	// ReleaseHistoryLimit sets the maximum number of release revisions to keep in storage.
	// When exceeded, the oldest revisions are deleted. Defaults to DefaultReleaseHistoryLimit if not set or <= 0.
	// Note: Only release metadata is deleted; actual Kubernetes resources are not affected.
	ReleaseHistoryLimit int
	// ReleaseInfoAnnotations are custom annotations to add to the new rollback release metadata (stored in Secret/ConfigMap).
	// These do not affect resources but can be used for tagging releases.
	ReleaseInfoAnnotations map[string]string
	// ReleaseLabels are labels to add to the new rollback release storage object (Secret/ConfigMap).
	// Used for filtering and organizing releases in storage.
	ReleaseLabels map[string]string
	// ReleaseStorageDriver specifies how release metadata is stored in Kubernetes.
	// Valid values: "secret" (default), "configmap", "sql".
	// Defaults to "secret" if not specified or set to "default".
	ReleaseStorageDriver string
	// ReleaseStorageSQLConnection is the SQL connection string when using SQL storage driver.
	// Only used when ReleaseStorageDriver is "sql".
	ReleaseStorageSQLConnection string
	// Revision specifies which release revision to roll back to.
	// If 0, rolls back to the previous deployed revision.
	Revision int
	// RollbackGraphPath, if specified, saves the Graphviz representation of the rollback plan to this file path.
	// Useful for debugging and visualizing the dependency graph of resource operations.
	RollbackGraphPath string
	// RollbackReportPath, if specified, saves a JSON report of the rollback results to this file path.
	// The report includes lists of completed, canceled, and failed operations.
	RollbackReportPath string
	// TempDirPath is the directory for temporary files during the operation.
	// A temporary directory is created automatically if not specified.
	TempDirPath string
	// Timeout is the maximum duration of the rollback. If the rollback fails, is canceled or times
	// out, the failure plan gets the same duration again.
	// If 0, no timeout is applied and the operation runs until completion or error.
	Timeout time.Duration
}

// Rolls back the Helm release to the specified revision.
func ReleaseRollback(ctx context.Context, releaseName, releaseNamespace string, opts ReleaseRollbackOptions) error {
	ctx, ctxCancelFn := context.WithCancelCause(ctx)

	if opts.Timeout == 0 {
		return releaseRollback(ctx, ctxCancelFn, context.WithoutCancel(ctx), &atomic.Bool{}, releaseName, releaseNamespace, opts)
	}

	ctx, _ = context.WithTimeoutCause(ctx, opts.Timeout, fmt.Errorf("context timed out: action timed out after %s", opts.Timeout.String()))
	defer ctxCancelFn(fmt.Errorf("context canceled: action finished"))

	// The failure plan outlives the timeout, but not this function.
	detachedCtx, detachedCtxCancelFn := context.WithCancelCause(context.WithoutCancel(ctx))
	defer detachedCtxCancelFn(fmt.Errorf("context canceled: action finished"))

	executingPlan := &atomic.Bool{}

	actionCh := make(chan error, 1)
	go func() {
		actionCh <- releaseRollback(ctx, ctxCancelFn, detachedCtx, executingPlan, releaseName, releaseNamespace, opts)
	}()

	select {
	case err := <-actionCh:
		return err
	case <-ctx.Done():
	}

	// A canceled plan execution is followed by the failure plan, which has a timeout of its own.
	if !executingPlan.Load() {
		return context.Cause(ctx)
	}

	select {
	case err := <-actionCh:
		return err
	case <-time.After(opts.Timeout + failureHandlingTimeoutGrace):
		return context.Cause(ctx)
	}
}

func releaseRollback(ctx context.Context, ctxCancelFn context.CancelCauseFunc, detachedCtx context.Context, executingPlan *atomic.Bool, releaseName, releaseNamespace string, opts ReleaseRollbackOptions) error {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("get home directory: %w", err)
	}

	opts, err = applyReleaseRollbackOptionsDefaults(opts, homeDir)
	if err != nil {
		return fmt.Errorf("build release rollback options: %w", err)
	}

	kubeConfig, err := kube.NewKubeConfig(ctx, kube.KubeConfigOptions{
		KubeConnectionOptions: opts.KubeConnectionOptions,
		KubeContextNamespace:  releaseNamespace, // TODO: unset it everywhere
	})
	if err != nil {
		return fmt.Errorf("construct kube config: %w", err)
	}

	clientFactory, err := kube.NewClientFactory(ctx, kubeConfig)
	if err != nil {
		return fmt.Errorf("construct kube client factory: %w", err)
	}

	releaseStorage, err := release.NewReleaseStorage(ctx, releaseNamespace, opts.ReleaseStorageDriver, clientFactory, release.ReleaseStorageOptions{
		HistoryLimit:  opts.ReleaseHistoryLimit,
		SQLConnection: opts.ReleaseStorageSQLConnection,
	})
	if err != nil {
		return fmt.Errorf("construct release storage: %w", err)
	}

	lockManager, lockEnabled, err := newReleaseLockManager(ctx, releaseNamespace, clientFactory, opts.LegacyNoReleaseLock)
	if err != nil {
		return err
	}

	log.FromContext(ctx).Info(ctx, color.Style{color.Bold, color.Green}.Render("Start rollback of release")+" %q (namespace: %q)", releaseName, releaseNamespace)

	if lockEnabled {
		if lock, err := lockManager.LockRelease(ctx, releaseName); err != nil {
			return fmt.Errorf("lock release: %w", err)
		} else {
			defer func() {
				_ = lockManager.Unlock(lock)
			}()
		}
	}

	log.FromContext(ctx).Debug(ctx, "Build release history")

	history, err := release.BuildHistory(ctx, releaseName, releaseStorage, release.BuildHistoryOptions{})
	if err != nil {
		return fmt.Errorf("build release history: %w", err)
	}

	prevRelease, prevDeployedRelease, err := selectLastReleases(ctx, history)
	if err != nil {
		return fmt.Errorf("select last releases: %w", err)
	}

	if prevRelease == nil {
		return fmt.Errorf("not found release %q (namespace: %q)", releaseName, releaseNamespace)
	}

	target, err := history.RollbackRevision(ctx, opts.Revision)
	if err != nil {
		return fmt.Errorf("select rollback revision: %w", err)
	}

	rollbackTarget, found := lo.Find([]*release.Release{prevRelease, prevDeployedRelease}, func(rel *release.Release) bool {
		return rel != nil && rel.Version() == target.Version
	})
	if !found {
		rollbackTarget = release.NewReleaseFromRevision(ctx, target, history)
	}

	// The rollback needs the whole target revision: its chart, configuration and notes make the new
	// revision.
	if err := rollbackTarget.LoadFull(ctx); err != nil {
		return fmt.Errorf("load release revision to rollback to: %w", err)
	}

	newRevision := prevRelease.Version() + 1
	prevReleaseFailed := prevRelease.Status() == helmreleasestatus.StatusFailed

	deployType := common.DeployTypeRollback

	log.FromContext(ctx).Debug(ctx, "Convert release to resource specs")

	rollbackReleaseResSpecs, err := rollbackTarget.ResourceSpecs(ctx)
	if err != nil {
		return fmt.Errorf("convert release to rollback to resource specs: %w", err)
	}

	log.FromContext(ctx).Debug(ctx, "Build transformed resource specs")

	transformedResSpecs, err := spec.BuildTransformedResourceSpecs(ctx, releaseNamespace, rollbackReleaseResSpecs, []spec.ResourceTransformer{
		spec.NewResourceListsTransformer(),
	})
	if err != nil {
		return fmt.Errorf("build transformed resource specs: %w", err)
	}

	log.FromContext(ctx).Debug(ctx, "Build releasable resource specs")

	patchers := []spec.ResourcePatcher{
		spec.NewSecretStringDataPatcher(),
	}

	if opts.LegacyHelmCompatibleTracking {
		patchers = append(patchers, spec.NewLegacyOnlyTrackJobsPatcher())
	}

	releasableResSpecs, err := spec.BuildPatchedResourceSpecs(ctx, releaseNamespace, transformedResSpecs, patchers)
	if err != nil {
		return fmt.Errorf("build releasable resource specs: %w", err)
	}

	chartAccessor, err := rollbackTarget.Chart(ctx)
	if err != nil {
		return fmt.Errorf("get chart of release to rollback to: %w", err)
	}

	config, err := rollbackTarget.Config(ctx)
	if err != nil {
		return fmt.Errorf("get config of release to rollback to: %w", err)
	}

	labels, err := rollbackTarget.Labels(ctx)
	if err != nil {
		return fmt.Errorf("get labels of release to rollback to: %w", err)
	}

	notes, err := rollbackTarget.Notes(ctx)
	if err != nil {
		return fmt.Errorf("get notes of release to rollback to: %w", err)
	}

	newRelease, err := release.NewRelease(releaseName, releaseNamespace, newRevision, deployType, releasableResSpecs, chartAccessor, config, release.ReleaseOptions{
		InfoAnnotations: opts.ReleaseInfoAnnotations,
		Labels:          lo.Assign(labels, opts.ReleaseLabels),
		Notes:           notes,
	})
	if err != nil {
		return fmt.Errorf("construct new release: %w", err)
	}

	log.FromContext(ctx).Debug(ctx, "Convert previous release to resource specs")

	prevRelResSpecs, err := prevRelease.ResourceSpecs(ctx)
	if err != nil {
		return fmt.Errorf("convert previous release to resource specs: %w", err)
	}

	log.FromContext(ctx).Debug(ctx, "Build last deployed only resource specs")

	lastDeployedOnlyResSpecs, err := buildLastDeployedOnlyResSpecs(ctx, prevRelease, prevRelResSpecs, prevDeployedRelease)
	if err != nil {
		return fmt.Errorf("build last deployed only resource specs: %w", err)
	}

	log.FromContext(ctx).Debug(ctx, "Convert new release to resource specs")

	newRelResSpecs, err := newRelease.ResourceSpecs(ctx)
	if err != nil {
		return fmt.Errorf("convert new release to resource specs: %w", err)
	}

	log.FromContext(ctx).Debug(ctx, "Build resources")

	resources, err := resource.BuildResources(ctx, deployType, newRelease, prevRelResSpecs, newRelResSpecs, []spec.ResourcePatcher{
		spec.NewReleaseMetadataPatcher(releaseName, releaseNamespace),
		spec.NewExtraMetadataPatcher(opts.ExtraRuntimeAnnotations, opts.ExtraRuntimeLabels),
	}, resource.BuildResourcesOptions{
		DefaultDeletePropagation: metav1.DeletionPropagation(opts.DefaultDeletePropagation),
		DeleteOnlyResSpecs:       lastDeployedOnlyResSpecs,
		NoPodLogs:                opts.NoPodLogs,
		RuntimeLabels:            opts.ExtraRuntimeLabels,
		RuntimeAnnotations:       opts.ExtraRuntimeAnnotations,
	})
	if err != nil {
		return fmt.Errorf("build resources: %w", err)
	}

	log.FromContext(ctx).Debug(ctx, "Locally validate resources")

	if err := resource.ValidateLocal(ctx, resources, opts.ResourceValidationOptions); err != nil {
		return fmt.Errorf("locally validate resources: %w", err)
	}

	log.FromContext(ctx).Debug(ctx, "Build resource infos")

	lastDeployedOrLastRelease := lo.Ternary(prevDeployedRelease != nil, prevDeployedRelease, prevRelease)

	var lastDeployedOrLastRelResSpecs []*spec.ResourceSpec
	if lastDeployedOrLastRelease != nil {
		lastDeployedOrLastRelResSpecs, err = lastDeployedOrLastRelease.ResourceSpecs(ctx)
		if err != nil {
			return fmt.Errorf("convert last deployed or last release to resource specs: %w", err)
		}
	}

	patches, err := resolveDiffPatches(chartAccessor, opts.DefaultPatchesDisable, opts.PatchesFiles, opts.LegacyPatches)
	if err != nil {
		return fmt.Errorf("resolve patches: %w", err)
	}

	resInfos, err := plan.BuildResourceInfos(ctx, deployType, resources, prevReleaseFailed, clientFactory, plan.BuildResourceInfosOptions{
		DiffPatches:                        patches.Diff,
		NetworkParallelism:                 opts.NetworkParallelism,
		NoRemoveManualChanges:              opts.NoRemoveManualChanges,
		LastDeployedOrLastRelResourceSpecs: lastDeployedOrLastRelResSpecs,
	})
	if err != nil {
		return fmt.Errorf("build resource infos: %w", err)
	}

	log.FromContext(ctx).Debug(ctx, "Remotely validate resources")

	if err := plan.ValidateRemote(resInfos, opts.ForceAdoption); err != nil {
		return fmt.Errorf("remotely validate resources: %w", err)
	}

	log.FromContext(ctx).Debug(ctx, "Build release infos")

	prevDeployedReleases, err := loadDeployedAndPendingReleases(ctx, history, []*release.Release{prevRelease, prevDeployedRelease, rollbackTarget}, previousReleaseOptions{})
	if err != nil {
		return fmt.Errorf("load deployed and pending releases: %w", err)
	}

	relInfos, err := plan.BuildReleaseInfos(ctx, deployType, prevDeployedReleases, newRelease)
	if err != nil {
		return fmt.Errorf("build release infos: %w", err)
	}

	log.FromContext(ctx).Debug(ctx, "Build install plan")

	resInfos.Releases = relInfos

	installPlan, err := plan.BuildPlan(ctx, resInfos, plan.BuildPlanOptions{
		NoFinalTracking: opts.NoFinalTracking,
	})
	if err != nil {
		handleBuildPlanErr(ctx, installPlan, err, opts.RollbackGraphPath, opts.TempDirPath, "release-rollback-graph.dot")

		return fmt.Errorf("%w: install: %w", ErrBuildPlan, err)
	}

	instResInfos := resInfos.Installable

	if opts.RollbackGraphPath != "" {
		if err := savePlanAsDot(installPlan, opts.RollbackGraphPath); err != nil {
			return fmt.Errorf("save release install graph: %w", err)
		}
	}

	result, err := release.IsReleaseUpToDate(ctx, prevRelease, newRelease)
	if err != nil {
		return fmt.Errorf("check if release is up to date: %w", err)
	}

	releaseIsUpToDate := result.UpToDate

	installPlanIsUseless := !plan.PlanTriggersRelease(installPlan)

	if releaseIsUpToDate && installPlanIsUseless {
		if opts.RollbackReportPath != "" {
			if err := saveReport(opts.RollbackReportPath, &ReleaseReportV3{
				APIVersion: "v3",
				Release:    releaseName,
				Namespace:  releaseNamespace,
				Revision:   newRelease.Version(),
				Status:     helmreleasestatus.Status("skipped"),
			}); err != nil {
				return fmt.Errorf("save release install report: %w", err)
			}
		}

		if !opts.NoShowNotes {
			notes, err := newRelease.Notes(ctx)
			if err != nil {
				return fmt.Errorf("get release notes: %w", err)
			}

			printNotes(ctx, notes)
		}

		log.FromContext(ctx).Info(ctx, color.Style{color.Bold, color.Green}.Render(fmt.Sprintf("Skipped rollback of release %q (namespace: %q): cluster resources already as desired", releaseName, releaseNamespace)))

		return nil
	}

	taskStore := kdutil.NewConcurrent(statestore.NewTaskStore())
	logStore := kdutil.NewConcurrent(logstore.NewLogStore())

	// Set before the check: if the timeout wrapper has already given up, this check sees it.
	executingPlan.Store(true)

	if ctx.Err() != nil {
		return fmt.Errorf("execute release install plan: %w", context.Cause(ctx))
	}

	trackingCtx, trackingCtxCancelFn := context.WithCancelCause(detachedCtx)
	defer trackingCtxCancelFn(fmt.Errorf("context canceled: action finished"))

	watchErrCh := make(chan error, 1)
	informerFactory := newInformerFactory(trackingCtx, watchErrCh, clientFactory.Dynamic())

	log.FromContext(ctx).Debug(ctx, "Start tracking")

	go func() {
		for {
			select {
			case err := <-watchErrCh:
				if err != nil {
					err = fmt.Errorf("context canceled: watch error: %w", err)
					ctxCancelFn(err)
					trackingCtxCancelFn(err)
				}
			case <-trackingCtx.Done():
				return
			}
		}
	}()

	var progressPrinter *track.ProgressTablesPrinter
	if !opts.NoProgressTablePrint {
		progressPrinter = track.NewProgressTablesPrinter(taskStore, logStore, track.ProgressTablesPrinterOptions{
			DefaultNamespace: releaseNamespace,
		})
		progressPrinter.Start(trackingCtx, opts.ProgressTablePrintInterval)
	}

	criticalErrs := &util.MultiError{}
	nonCriticalErrs := &util.MultiError{}

	log.FromContext(ctx).Debug(ctx, "Execute release install plan")

	executePlanErr := plan.ExecutePlan(ctx, releaseNamespace, installPlan, taskStore, logStore, informerFactory, history, clientFactory, plan.ExecutePlanOptions{
		TrackingOptions:          opts.TrackingOptions,
		NetworkParallelism:       opts.NetworkParallelism,
		InstallableResourceInfos: instResInfos,
	})
	if executePlanErr != nil {
		criticalErrs.Add(fmt.Errorf("execute release install plan: %w", executePlanErr))
	}

	resourceOps := lo.Filter(installPlan.Operations(), func(op *plan.Operation, _ int) bool {
		return op.Category == plan.OperationCategoryResource
	})

	completedResourceOps := lo.Filter(resourceOps, func(op *plan.Operation, _ int) bool {
		return op.Status == plan.OperationStatusCompleted
	})

	canceledResourceOps := lo.Filter(resourceOps, func(op *plan.Operation, _ int) bool {
		return op.Status == plan.OperationStatusPending || op.Status == plan.OperationStatusUnknown
	})

	failedResourceOps := lo.Filter(resourceOps, func(op *plan.Operation, _ int) bool {
		return op.Status == plan.OperationStatusFailed
	})

	if executePlanErr != nil {
		failureCtx, failureCtxCancelFn := newFailureContext(trackingCtx, opts.Timeout)
		defer failureCtxCancelFn()

		runFailurePlanResult, nonCritErrs, critErrs := runFailurePlan(failureCtx, releaseNamespace, installPlan, resInfos, taskStore, logStore, informerFactory, history, clientFactory, runFailureInstallPlanOptions{
			TrackingOptions:    opts.TrackingOptions,
			NetworkParallelism: opts.NetworkParallelism,
		})

		criticalErrs.Add(critErrs)
		nonCriticalErrs.Add(nonCritErrs)

		if runFailurePlanResult != nil {
			completedResourceOps = append(completedResourceOps, runFailurePlanResult.CompletedResourceOps...)
			canceledResourceOps = append(canceledResourceOps, runFailurePlanResult.CanceledResourceOps...)
			failedResourceOps = append(failedResourceOps, runFailurePlanResult.FailedResourceOps...)
		}
	}

	if !opts.NoProgressTablePrint {
		progressPrinter.Stop()
		progressPrinter.Wait()
	}

	reportCompletedOps := lo.Map(completedResourceOps, func(op *plan.Operation, _ int) string {
		return op.IDHuman()
	})

	reportCanceledOps := lo.Map(canceledResourceOps, func(op *plan.Operation, _ int) string {
		return op.IDHuman()
	})

	reportFailedOps := lo.Map(failedResourceOps, func(op *plan.Operation, _ int) string {
		return op.IDHuman()
	})

	sort.Strings(reportCompletedOps)
	sort.Strings(reportCanceledOps)
	sort.Strings(reportFailedOps)

	report := &ReleaseReportV3{
		APIVersion:          "v3",
		Release:             releaseName,
		Namespace:           releaseNamespace,
		Revision:            newRelease.Version(),
		Status:              helmreleasestatus.StatusDeployed,
		CompletedOperations: reportCompletedOps,
		CanceledOperations:  reportCanceledOps,
		FailedOperations:    reportFailedOps,
	}

	printReport(ctx, report)

	executingPlan.Store(false)

	if opts.RollbackReportPath != "" {
		if err := saveReport(opts.RollbackReportPath, report); err != nil {
			nonCriticalErrs.Add(fmt.Errorf("save release install report: %w", err))
		}
	}

	if !criticalErrs.HasErrors() && !opts.NoShowNotes {
		notes, err := newRelease.Notes(ctx)
		if err != nil {
			nonCriticalErrs.Add(fmt.Errorf("get release notes: %w", err))
		} else {
			printNotes(ctx, notes)
		}
	}

	if criticalErrs.HasErrors() {
		allErrs := &util.MultiError{}
		allErrs.Add(criticalErrs, nonCriticalErrs)

		return fmt.Errorf("failed rollback of release %q (namespace: %q): %w", releaseName, releaseNamespace, allErrs)
	}

	if nonCriticalErrs.HasErrors() {
		return fmt.Errorf("succeeded rollback of release %q (namespace: %q), but non-critical errors encountered: %w", releaseName, releaseNamespace, nonCriticalErrs)
	} else {
		log.FromContext(ctx).Info(ctx, color.Style{color.Bold, color.Green}.Render(fmt.Sprintf("Succeeded rollback of release %q (namespace: %q)", releaseName, releaseNamespace)))

		return nil
	}
}

func applyReleaseRollbackOptionsDefaults(opts ReleaseRollbackOptions, homeDir string) (ReleaseRollbackOptions, error) {
	var err error
	if opts.TempDirPath == "" {
		opts.TempDirPath, err = os.MkdirTemp("", "")
		if err != nil {
			return ReleaseRollbackOptions{}, fmt.Errorf("create temp dir: %w", err)
		}
	}

	opts.KubeConnectionOptions.ApplyDefaults(homeDir)
	opts.TrackingOptions.ApplyDefaults()

	if opts.NetworkParallelism <= 0 {
		opts.NetworkParallelism = common.DefaultNetworkParallelism
	}

	if opts.ProgressTablePrintInterval <= 0 {
		opts.ProgressTablePrintInterval = common.DefaultProgressPrintInterval
	}

	if opts.ReleaseHistoryLimit <= 0 {
		opts.ReleaseHistoryLimit = common.DefaultReleaseHistoryLimit
	}

	switch opts.ReleaseStorageDriver {
	case common.ReleaseStorageDriverDefault:
		opts.ReleaseStorageDriver = common.ReleaseStorageDriverSecrets
	case common.ReleaseStorageDriverMemory:
		return ReleaseRollbackOptions{}, fmt.Errorf("memory release storage driver is not supported")
	}

	if opts.DefaultDeletePropagation == "" {
		opts.DefaultDeletePropagation = string(common.DefaultDeletePropagation)
	}

	return opts, nil
}
