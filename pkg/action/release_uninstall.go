package action

import (
	"context"
	stderrors "errors"
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/gookit/color"
	"github.com/samber/lo"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/werf/kubedog/pkg/dyntracker"
	"github.com/werf/kubedog/pkg/dyntracker/logstore"
	"github.com/werf/kubedog/pkg/dyntracker/statestore"
	kdutil "github.com/werf/kubedog/pkg/dyntracker/util"
	"github.com/werf/nelm/v2/pkg/common"
	helmchart "github.com/werf/nelm/v2/pkg/helm/pkg/chart"
	helmrel "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/kube"
	"github.com/werf/nelm/v2/pkg/legacy/progrep"
	"github.com/werf/nelm/v2/pkg/log"
	"github.com/werf/nelm/v2/pkg/plan"
	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource"
	"github.com/werf/nelm/v2/pkg/resource/spec"
	"github.com/werf/nelm/v2/pkg/track"
	"github.com/werf/nelm/v2/pkg/util"
)

const DefaultReleaseUninstallLogLevel = log.InfoLevel

type ReleaseUninstallOptions struct {
	common.KubeConnectionOptions
	common.TrackingOptions

	// DefaultDeletePropagation sets the deletion propagation policy for resource deletions.
	DefaultDeletePropagation string
	// DefaultPatchesDisable, when true, ignores chart-shipped patches.yaml files
	// (from the top-level chart and subcharts of the uninstalled release). Diff
	// patches only affect drift detection of surviving pre-delete hooks.
	DefaultPatchesDisable bool
	// DeleteReleaseNamespace, when true, deletes the release namespace after uninstalling the release.
	// WARNING: This will delete the entire namespace including resources not managed by this release.
	DeleteReleaseNamespace bool
	// LegacyNoReleaseLock, when true, disables acquiring the werf-synchronization release lock in the cluster.
	LegacyNoReleaseLock bool
	// LegacyPatches are patch rules supplied programmatically, applied after
	// chart-shipped and PatchesFiles rules. Rules are UNSCOPED: use Match.Charts to
	// constrain a rule to a (sub)chart, which matches chart path segments and so does not
	// reach nested sub-subcharts unless they are listed too. Nothing is rendered during an uninstall,
	// so only diff patches (drift detection) have an effect here.
	LegacyPatches spec.Patches
	// LegacyProgressReportCh, when non-nil, receives ProgressReport snapshots during deployment.
	// Must be a buffered channel with capacity >= 1. Intermediate reports may be dropped if the
	// consumer is slow; checkpoints and the final report use blocking sends, interruptible by
	// cancellation. ReleaseUninstall closes the channel when it returns, on every path.
	// See docs/progress-report.md.
	LegacyProgressReportCh chan<- progrep.ProgressReport
	// LegacyProgressReportPhases enables preparation and namespace deletion details. Reports may
	// arrive before the plan is built, with no operations. Requires LegacyProgressReportCh to receive them.
	LegacyProgressReportPhases bool
	// NetworkParallelism limits the number of concurrent network-related operations (API calls, resource fetches).
	// Defaults to DefaultNetworkParallelism if not set or <= 0.
	NetworkParallelism int
	// NoRemoveManualChanges, when true, preserves fields manually added to resources in the cluster
	// that are not present in the chart manifests. By default, such fields are removed during deletion.
	NoRemoveManualChanges bool
	// PatchesFiles are paths to additional patches files applied on top of
	// chart-shipped ones during the uninstall plan. Nothing is rendered during an
	// uninstall, so only diff patches (drift detection) have an effect here.
	PatchesFiles []string
	// ReleaseHistoryLimit sets the maximum number of release revisions to keep in storage.
	// Defaults to DefaultReleaseHistoryLimit if not set or <= 0.
	// After uninstall, only the uninstall record itself is kept.
	ReleaseHistoryLimit int
	// ReleaseStorageDriver specifies how release metadata is stored in Kubernetes.
	// Valid values: "secret" (default), "configmap", "sql".
	// Defaults to "secret" if not specified or set to "default".
	ReleaseStorageDriver string
	// ReleaseStorageSQLConnection is the SQL connection string when using SQL storage driver.
	// Only used when ReleaseStorageDriver is "sql".
	ReleaseStorageSQLConnection string
	// TempDirPath is the directory for temporary files during the operation.
	// A temporary directory is created automatically if not specified.
	TempDirPath string
	// Timeout is the maximum duration for the entire uninstall operation.
	// If 0, no timeout is applied and the operation runs until completion or error.
	Timeout time.Duration
	// UninstallGraphPath, if specified, saves the Graphviz representation of the uninstall plan to this file path.
	// Useful for debugging and visualizing the dependency graph of resource deletion operations.
	UninstallGraphPath string
	// UninstallReportPath, if specified, saves a JSON report of the uninstallation results to this file path.
	// The report includes lists of completed, canceled, and failed operations.
	UninstallReportPath string
}

// Uninstall the Helm release along with its resources from the cluster.
func ReleaseUninstall(ctx context.Context, releaseName, releaseNamespace string, opts ReleaseUninstallOptions) error {
	ctx, ctxCancelFn := context.WithCancelCause(ctx)

	var reporter *plan.LegacyProgressReporter

	if opts.LegacyProgressReportCh != nil {
		reporter = plan.NewLegacyProgressReporter(opts.LegacyProgressReportCh)
	}

	defer func() {
		ctxCancelFn(fmt.Errorf("context canceled: action finished"))

		if reporter != nil {
			reporter.Close(ctx)
		}
	}()

	if opts.Timeout == 0 {
		return releaseUninstall(ctx, ctxCancelFn, releaseName, releaseNamespace, opts, reporter)
	}

	ctx, _ = context.WithTimeoutCause(ctx, opts.Timeout, fmt.Errorf("context timed out: action timed out after %s", opts.Timeout.String()))

	actionCh := make(chan error, 1)
	go func() {
		actionCh <- releaseUninstall(ctx, ctxCancelFn, releaseName, releaseNamespace, opts, reporter)
	}()

	for {
		select {
		case err := <-actionCh:
			return err
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	}
}

func releaseUninstall(ctx context.Context, ctxCancelFn context.CancelCauseFunc, releaseName, releaseNamespace string, opts ReleaseUninstallOptions, reporter *plan.LegacyProgressReporter) error {
	var phaseReporter *plan.LegacyProgressReporter
	if reporter != nil {
		defer reporter.Stop(ctx)

		if opts.LegacyProgressReportPhases {
			phaseReporter = reporter
			phaseReporter.ReportPhase(ctx, progrep.PhaseKindInitializing, plan.ReportPhaseOptions{})
		}
	}

	currentDir, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("get current working directory: %w", err)
	}

	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("get home directory: %w", err)
	}

	opts, err = applyReleaseUninstallOptionsDefaults(opts, currentDir, homeDir)
	if err != nil {
		return fmt.Errorf("build  release uninstall options: %w", err)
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

	nsMeta := spec.NewResourceMeta(releaseNamespace, "", releaseNamespace, "", schema.GroupVersionKind{Version: "v1", Kind: "Namespace"}, nil, nil)

	if exists, err := isReleaseNamespaceExist(ctx, clientFactory, nsMeta); err != nil {
		return fmt.Errorf("check release namespace existence: %w", err)
	} else if !exists {
		log.Default.Info(ctx, color.Style{color.Bold, color.Green}.Render(fmt.Sprintf("Skipped release %q uninstall: no release namespace %q found", releaseName, releaseNamespace)))

		return nil
	}

	watchErrCh := make(chan error, 1)
	informerFactory := newInformerFactory(ctx, watchErrCh, clientFactory.Dynamic())

	go func() {
		for {
			select {
			case err := <-watchErrCh:
				if err != nil {
					ctxCancelFn(fmt.Errorf("context canceled: watch error: %w", err))
				}
			case <-ctx.Done():
				return
			}
		}
	}()

	if err := func() error {
		log.Default.Info(ctx, color.Style{color.Bold, color.Green}.Render("Delete release")+" %q (namespace: %q)", releaseName, releaseNamespace)

		if lockEnabled {
			if lock, err := lockManager.LockRelease(ctx, releaseName); err != nil {
				return fmt.Errorf("lock release: %w", err)
			} else {
				defer func() {
					_ = lockManager.Unlock(lock)
				}()
			}
		}

		log.Default.Debug(ctx, "Build release history")

		if _, err := releaseStorage.RecoverRelease(ctx, releaseName, release.RecoverReleaseOptions{Deleting: true}); err != nil {
			return fmt.Errorf("recover release storage: %w", err)
		}

		history, err := release.BuildHistory(ctx, releaseName, releaseStorage)
		if err != nil {
			return fmt.Errorf("build release history: %w", err)
		}

		revisions := history.Revisions()
		if len(revisions) == 0 {
			log.Default.Info(ctx, color.Style{color.Bold, color.Green}.Render(fmt.Sprintf("Skipped release %q (namespace: %q) uninstall: no release found", releaseName, releaseNamespace)))

			return nil
		}

		lastRevision, _ := lo.Last(revisions)

		prevRelease, projection, publishedFound, err := loadUninstallRevision(ctx, history, revisions)
		if err != nil {
			if stderrors.Is(err, release.ErrReleaseUndecodable) {
				return fmt.Errorf("get last release: %w; the resources of this revision cannot be determined, so nothing was deleted — remove the storage object of revision %d by hand and rerun", err, lastRevision.Version)
			}

			return fmt.Errorf("get last release: %w", err)
		}

		if !publishedFound {
			for _, revision := range revisions {
				if err := history.DeleteRelease(ctx, releaseName, revision.Version); err != nil {
					return fmt.Errorf("delete unpublished revision: %w", err)
				}
			}

			return nil
		}

		previousRevision := release.Revision{}
		if projection != nil {
			previousRevision = projection.Revision
		} else {
			previousRevision = release.NewRevisionFromAccessor(prevRelease)
		}

		var prevDeployedRelease helmrel.Accessor
		if lastDeployedRevision, found := lo.Last(release.DeployedRevisions(revisions)); found && !lastDeployedRevision.Multipart && lastDeployedRevision.Version != previousRevision.Version {
			if prevDeployedRelease, err = history.Release(ctx, lastDeployedRevision.Version); err != nil {
				return fmt.Errorf("get last deployed release: %w", err)
			}
		}

		prevReleaseFailed := previousRevision.Status == helmreleasestatus.StatusFailed.String()
		deployType := common.DeployTypeUninstall

		log.Default.Debug(ctx, "Convert previous release to resource specs")

		var prevRelResSpecs []*spec.ResourceSpec
		if projection != nil {
			prevRelResSpecs, err = revisionDataResourceSpecs(ctx, projection, releaseNamespace)
		} else {
			prevRelResSpecs, err = release.ReleaseToResourceSpecs(ctx, prevRelease, releaseNamespace)
		}

		if err != nil {
			return fmt.Errorf("convert previous release to resource specs: %w", err)
		}

		log.Default.Debug(ctx, "Build last deployed only resource specs")

		var lastDeployedOnlyResSpecs []*spec.ResourceSpec
		if prevDeployedRelease != nil {
			if projection != nil {
				lastDeployedOnlyResSpecs, err = release.ReleaseToResourceSpecs(ctx, prevDeployedRelease, releaseNamespace)
			} else {
				lastDeployedOnlyResSpecs, err = buildLastDeployedOnlyResSpecs(ctx, prevRelease, prevRelResSpecs, prevDeployedRelease, releaseNamespace)
			}
		}

		if err != nil {
			return fmt.Errorf("build last deployed only resource specs: %w", err)
		}

		patchers := []spec.ResourcePatcher{
			spec.NewReleaseMetadataPatcher(releaseName, releaseNamespace),
		}

		if opts.LegacyHelmCompatibleTracking {
			patchers = append(patchers, spec.NewLegacyOnlyTrackJobsPatcher())
		}

		log.Default.Debug(ctx, "Build resources")

		lastDeployedOnlyResSpecs, err = buildMultipartDeleteOnlyResSpecs(ctx, history, releaseNamespace, prevRelResSpecs, lastDeployedOnlyResSpecs)
		if err != nil {
			return fmt.Errorf("build multipart cleanup resources: %w", err)
		}

		instResources, delResources, err := resource.BuildResources(ctx, deployType, releaseNamespace, prevRelResSpecs, nil, patchers, resource.BuildResourcesOptions{
			DefaultDeletePropagation: metav1.DeletionPropagation(opts.DefaultDeletePropagation),
			DeleteOnlyResSpecs:       lastDeployedOnlyResSpecs,
			NoPodLogs:                opts.NoPodLogs,
		})
		if err != nil {
			return fmt.Errorf("build resources: %w", err)
		}

		log.Default.Debug(ctx, "Build resource infos")

		var patches spec.CompiledPatches
		if projection != nil {
			patches, err = resolveSavedDiffPatches(ctx, projection.Resources, opts.DefaultPatchesDisable, opts.PatchesFiles, opts.LegacyPatches)
		} else {
			uninstallChart, accessErr := helmchart.NewAccessor(prevRelease.Chart())
			if accessErr != nil {
				return fmt.Errorf("access chart of previous release: %w", accessErr)
			}

			patches, err = resolveDiffPatches(uninstallChart, opts.DefaultPatchesDisable, opts.PatchesFiles, opts.LegacyPatches)
		}

		if err != nil {
			return fmt.Errorf("resolve patches: %w", err)
		}

		var onResourceAnalyzed func(context.Context)
		if phaseReporter != nil {
			phaseReporter.ReportPhase(ctx, progrep.PhaseKindAnalyzing, plan.ReportPhaseOptions{
				AnalyzeDetails: &progrep.AnalyzeDetails{Total: len(instResources) + len(delResources)},
			})
			onResourceAnalyzed = phaseReporter.ReportAnalyzedResource
		}

		instResInfos, delResInfos, err := plan.BuildResourceInfos(ctx, deployType, releaseName, releaseNamespace, instResources, delResources, prevReleaseFailed, clientFactory, plan.BuildResourceInfosOptions{
			OnResourceAnalyzed:                 onResourceAnalyzed,
			DiffPatches:                        patches.Diff,
			NetworkParallelism:                 opts.NetworkParallelism,
			NoRemoveManualChanges:              opts.NoRemoveManualChanges,
			LastDeployedOrLastRelResourceSpecs: prevRelResSpecs,
		})
		if err != nil {
			return fmt.Errorf("build resource infos: %w", err)
		}

		if phaseReporter != nil {
			phaseReporter.ReportCheckpoint(ctx)
			phaseReporter.ReportPhase(ctx, progrep.PhaseKindPlanning, plan.ReportPhaseOptions{})
		}

		log.Default.Debug(ctx, "Build release infos")

		var relInfos []*plan.ReleaseInfo
		if projection != nil {
			for _, revision := range revisions {
				relInfos = append(relInfos, &plan.ReleaseInfo{Revision: revision, Must: plan.ReleaseTypeDelete})
			}
		} else {
			relInfos, err = plan.BuildUninstallReleaseInfos(ctx, lo.Filter(revisions, func(rev release.Revision, _ int) bool { return rev.Version <= previousRevision.Version }), prevRelease)
			if err != nil {
				return fmt.Errorf("build release infos: %w", err)
			}
		}

		log.Default.Debug(ctx, "Build delete plan")

		deletePlan, err := plan.BuildPlan(ctx, instResInfos, delResInfos, relInfos, releaseNamespace, plan.BuildPlanOptions{
			NoFinalTracking: opts.NoFinalTracking,
		})
		if err != nil {
			handleBuildPlanErr(ctx, deletePlan, err, opts.UninstallGraphPath, opts.TempDirPath, "release-uninstall-graph.dot")

			return fmt.Errorf("%w: delete: %w", ErrBuildPlan, err)
		}

		if opts.UninstallGraphPath != "" {
			if err := savePlanAsDot(deletePlan, opts.UninstallGraphPath); err != nil {
				return fmt.Errorf("save release delete graph: %w", err)
			}
		}

		if projection != nil {
			now := time.Now()
			projection.State.Status = helmreleasestatus.StatusUninstalling

			projection.State.FirstDeployed, projection.State.LastDeployed = now, now
			if err := releaseStorage.UpdateRevisionState(context.WithoutCancel(ctx), previousRevision, projection.State); err != nil {
				return fmt.Errorf("mark multipart release uninstalling: %w", err)
			}
		}

		taskStore := kdutil.NewConcurrent(statestore.NewTaskStore())
		logStore := kdutil.NewConcurrent(logstore.NewLogStore())

		log.Default.Debug(ctx, "Start tracking")

		var progressPrinter *track.ProgressTablesPrinter
		if !opts.NoProgressTablePrint {
			progressPrinter = track.NewProgressTablesPrinter(taskStore, logStore, track.ProgressTablesPrinterOptions{
				DefaultNamespace: releaseNamespace,
			})
			progressPrinter.Start(ctx, opts.ProgressTablePrintInterval)
		}

		criticalErrs := &util.MultiError{}
		nonCriticalErrs := &util.MultiError{}

		if phaseReporter != nil {
			phaseReporter.ReportPhase(ctx, progrep.PhaseKindExecuting, plan.ReportPhaseOptions{})
		}

		log.Default.Debug(ctx, "Execute release delete plan")

		executePlanErr := plan.ExecutePlan(ctx, releaseNamespace, deletePlan, taskStore, logStore, informerFactory, history, clientFactory, plan.ExecutePlanOptions{
			LegacyProgressReporter: reporter,
			TrackingOptions:        opts.TrackingOptions,
			NetworkParallelism:     opts.NetworkParallelism,
		})
		if executePlanErr != nil {
			criticalErrs.Add(fmt.Errorf("execute release delete plan: %w", executePlanErr))
		}

		resourceOps := lo.Filter(deletePlan.Operations(), func(op *plan.Operation, _ int) bool {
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
			runFailurePlanResult, nonCritErrs, critErrs := runFailurePlan(ctx, releaseNamespace, deletePlan, instResInfos, relInfos, taskStore, logStore, informerFactory, history, clientFactory, runFailureInstallPlanOptions{
				LegacyProgressReporter: reporter,
				TrackingOptions:        opts.TrackingOptions,
				NetworkParallelism:     opts.NetworkParallelism,
			})

			if projection != nil {
				now := time.Now()
				projection.State.Status = helmreleasestatus.StatusFailed

				projection.State.FirstDeployed, projection.State.LastDeployed = now, now
				if err := releaseStorage.UpdateRevisionState(context.WithoutCancel(ctx), previousRevision, projection.State); err != nil && !stderrors.Is(err, release.ErrReleaseNotFound) {
					nonCriticalErrs.Add(fmt.Errorf("mark multipart uninstall failed: %w", err))
				}
			}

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

		if reporter != nil {
			reporter.ReportCheckpoint(ctx)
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
			Revision:            previousRevision.Version,
			Status:              helmreleasestatus.StatusUninstalled,
			CompletedOperations: reportCompletedOps,
			CanceledOperations:  reportCanceledOps,
			FailedOperations:    reportFailedOps,
		}

		printReport(ctx, report)

		if opts.UninstallReportPath != "" {
			if err := saveReport(opts.UninstallReportPath, report); err != nil {
				nonCriticalErrs.Add(fmt.Errorf("save release delete report: %w", err))
			}
		}

		if criticalErrs.HasErrors() {
			allErrs := &util.MultiError{}
			allErrs.Add(criticalErrs, nonCriticalErrs)

			return fmt.Errorf("uninstall failed for release %q (namespace: %q): %w", releaseName, releaseNamespace, allErrs)
		}

		for _, revision := range revisions {
			if projection == nil && revision.Version > previousRevision.Version {
				if err := history.DeleteRelease(ctx, releaseName, revision.Version); err != nil {
					nonCriticalErrs.Add(err)
				}
			}
		}

		if nonCriticalErrs.HasErrors() {
			return fmt.Errorf("uninstall succeeded for release %q (namespace: %q), but non-critical errors encountered: %w", releaseName, releaseNamespace, nonCriticalErrs)
		} else {
			log.Default.Info(ctx, color.Style{color.Bold, color.Green}.Render(fmt.Sprintf("Uninstalled release %q (namespace: %q)", releaseName, releaseNamespace)))

			return nil
		}
	}(); err != nil {
		return err
	}

	if opts.DeleteReleaseNamespace {
		log.Default.Info(ctx, color.Style{color.Bold, color.Green}.Render(fmt.Sprintf("Delete release namespace %q", nsMeta.Name)))

		namespaceDeleteDetails := &progrep.NamespaceDeleteDetails{
			Name:               nsMeta.Name,
			DeleteStatus:       progrep.OperationStatusProgressing,
			TrackAbsenceStatus: progrep.OperationStatusPending,
		}
		if phaseReporter != nil {
			phaseReporter.ReportPhase(ctx, progrep.PhaseKindDeletingNamespace, plan.ReportPhaseOptions{
				NamespaceDeleteDetails: namespaceDeleteDetails,
			})
		}

		if err := clientFactory.KubeClient().Delete(ctx, nsMeta, kube.KubeClientDeleteOptions{
			PropagationPolicy: metav1.DeletePropagationForeground,
		}); err != nil {
			namespaceDeleteDetails.DeleteStatus = progrep.OperationStatusFailed

			namespaceDeleteDetails.TrackAbsenceStatus = progrep.OperationStatusCanceled
			if phaseReporter != nil {
				phaseReporter.ReportPhase(ctx, progrep.PhaseKindDeletingNamespace, plan.ReportPhaseOptions{
					NamespaceDeleteDetails: namespaceDeleteDetails,
				})
			}

			return fmt.Errorf("delete release namespace: %w", err)
		}

		namespaceDeleteDetails.DeleteStatus = progrep.OperationStatusCompleted

		namespaceDeleteDetails.TrackAbsenceStatus = progrep.OperationStatusProgressing
		if phaseReporter != nil {
			phaseReporter.ReportPhase(ctx, progrep.PhaseKindDeletingNamespace, plan.ReportPhaseOptions{
				NamespaceDeleteDetails: namespaceDeleteDetails,
			})
		}

		taskState := kdutil.NewConcurrent(
			statestore.NewAbsenceTaskState(nsMeta.Name, "", nsMeta.GroupVersionKind, statestore.AbsenceTaskStateOptions{}),
		)

		tracker := dyntracker.NewDynamicAbsenceTracker(taskState, informerFactory, clientFactory.Dynamic(), clientFactory.Mapper(), dyntracker.DynamicAbsenceTrackerOptions{
			Timeout:                    opts.TrackDeletionTimeout,
			CaseInsensitiveGVKMatching: true,
		})

		if err := tracker.Track(ctx); err != nil {
			namespaceDeleteDetails.TrackAbsenceStatus = progrep.OperationStatusFailed
			if phaseReporter != nil {
				phaseReporter.ReportPhase(ctx, progrep.PhaseKindDeletingNamespace, plan.ReportPhaseOptions{
					NamespaceDeleteDetails: namespaceDeleteDetails,
				})
			}

			return fmt.Errorf("track release namespace absence: %w", err)
		}

		namespaceDeleteDetails.TrackAbsenceStatus = progrep.OperationStatusCompleted
		if phaseReporter != nil {
			phaseReporter.ReportPhase(ctx, progrep.PhaseKindDeletingNamespace, plan.ReportPhaseOptions{
				NamespaceDeleteDetails: namespaceDeleteDetails,
			})
		}

		log.Default.Info(ctx, color.Style{color.Bold, color.Green}.Render(fmt.Sprintf("Deleted release namespace %q", nsMeta.Name)))
	}

	return nil
}

func applyReleaseUninstallOptionsDefaults(opts ReleaseUninstallOptions, currentDir, homeDir string) (ReleaseUninstallOptions, error) {
	var err error
	if opts.TempDirPath == "" {
		opts.TempDirPath, err = os.MkdirTemp("", "")
		if err != nil {
			return ReleaseUninstallOptions{}, fmt.Errorf("create temp dir: %w", err)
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
		return ReleaseUninstallOptions{}, fmt.Errorf("memory release storage driver is not supported")
	}

	if opts.DefaultDeletePropagation == "" {
		opts.DefaultDeletePropagation = string(common.DefaultDeletePropagation)
	}

	return opts, nil
}

func isReleaseNamespaceExist(ctx context.Context, clientFactory *kube.ClientFactory, nsMeta *spec.ResourceMeta) (bool, error) {
	if _, err := clientFactory.KubeClient().Get(ctx, nsMeta, kube.KubeClientGetOptions{
		TryCache: true,
	}); err != nil {
		if kube.IsNotFoundErr(err) {
			return false, nil
		} else {
			return false, fmt.Errorf("get release namespace: %w", err)
		}
	}

	return true, nil
}
