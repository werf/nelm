package plan

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dominikbraun/graph"
	"github.com/samber/lo"
	"github.com/sourcegraph/conc/pool"

	"github.com/werf/kubedog/pkg/dyntracker"
	"github.com/werf/kubedog/pkg/dyntracker/logstore"
	"github.com/werf/kubedog/pkg/dyntracker/statestore"
	kdutil "github.com/werf/kubedog/pkg/dyntracker/util"
	"github.com/werf/kubedog/pkg/informer"
	"github.com/werf/nelm/v2/pkg/common"
	v2release "github.com/werf/nelm/v2/pkg/helm/intern/release/v2"
	helmreleasecommon "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release/v1"
	"github.com/werf/nelm/v2/pkg/kube"
	"github.com/werf/nelm/v2/pkg/log"
	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource/spec"
	"github.com/werf/nelm/v2/pkg/util"
)

type ExecutePlanOptions struct {
	common.TrackingOptions

	InstallableResourceInfos []*InstallableResourceInfo
	LegacyProgressReporter   *LegacyProgressReporter
	NetworkParallelism       int
}

// Executes the given plan. It doesn't care what kind of plan it is (install, upgrade, failure plan,
// etc.). All the differences between these plans must be figured out earlier, e.g. in BuildPlan.
// This generic design must be preserved. Keep it simple: if something can be done on earlier
// stages, do it there.
func ExecutePlan(parentCtx context.Context, releaseNamespace string, plan *Plan, taskStore *kdutil.Concurrent[*statestore.TaskStore], logStore *kdutil.Concurrent[*logstore.LogStore], informerFactory *kdutil.Concurrent[*informer.InformerFactory], history release.Historier, clientFactory kube.ClientFactorier, opts ExecutePlanOptions) error {
	ctx, ctxCancelFn := context.WithCancelCause(parentCtx)
	defer ctxCancelFn(fmt.Errorf("context canceled: plan execution finished"))

	opts.NetworkParallelism = lo.Max([]int{opts.NetworkParallelism, 1})

	if opts.LegacyProgressReporter != nil {
		opts.LegacyProgressReporter.StartPlan(plan, releaseNamespace, opts.InstallableResourceInfos, clientFactory.Mapper(), StartPlanOptions{})
	}

	workerPool := pool.New().WithContext(ctx).WithMaxGoroutines(opts.NetworkParallelism).WithCancelOnError().WithFirstError()
	completedOpsIDsCh := make(chan string, 100000)
	opsMap := lo.Must(plan.Graph.PredecessorMap())

	log.Default.Debug(ctx, "Start plan operations")

	for i := 0; len(opsMap) > 0; i++ {
		if i > 0 {
			if ctx.Err() != nil {
				log.Default.Debug(ctx, "Stop scheduling plan operations due to context canceled: %s", context.Cause(ctx))

				break
			}

			var gotCompletedOpID bool
			for len(completedOpsIDsCh) > 0 {
				completedOpID := <-completedOpsIDsCh
				gotCompletedOpID = true

				for _, edgeMap := range opsMap {
					delete(edgeMap, completedOpID)
				}
			}

			if !gotCompletedOpID {
				time.Sleep(100 * time.Millisecond)
				continue
			}
		}

		executableOpsIDs := findExecutableOpsIDs(opsMap)
		for _, opID := range executableOpsIDs {
			delete(opsMap, opID)
			execOperation(opID, releaseNamespace, completedOpsIDsCh, workerPool, plan, taskStore, logStore, informerFactory, history, clientFactory, ctxCancelFn, opts.TrackReadinessTimeout, opts.TrackCreationTimeout, opts.TrackDeletionTimeout, opts.NoPodLogs, opts.LegacyProgressReporter)
		}
	}

	log.Default.Debug(ctx, "Wait for all plan operations to complete")

	if err := workerPool.Wait(); err != nil {
		return fmt.Errorf("wait for operations completion: %w", err)
	}

	if ctx.Err() != nil {
		return fmt.Errorf("execution canceled: %w", context.Cause(ctx))
	}

	return nil
}

func execOperation(opID, releaseNamespace string, completedOpsIDsCh chan string, workerPool *pool.ContextPool, plan *Plan, taskStore *kdutil.Concurrent[*statestore.TaskStore], logStore *kdutil.Concurrent[*logstore.LogStore], informerFactory *kdutil.Concurrent[*informer.InformerFactory], history release.Historier, clientFactory kube.ClientFactorier, ctxCancelFn context.CancelCauseFunc, readinessTimeout, presenceTimeout, absenceTimeout time.Duration, noPodLogs bool, reporter *LegacyProgressReporter) {
	workerPool.Go(func(ctx context.Context) error {
		var err error
		defer func() {
			if err != nil {
				ctxCancelFn(fmt.Errorf("context canceled: %w", err))
			}
		}()

		op := lo.Must(plan.Operation(opID))
		reportOperationStatus(op, OperationStatusPending, reporter)

		log.Default.Debug(ctx, util.Capitalize(op.IDHuman()))

		if err = execOp(ctx, op, releaseNamespace, taskStore, logStore, informerFactory, history, clientFactory, readinessTimeout, presenceTimeout, absenceTimeout, noPodLogs); err != nil {
			reportOperationStatus(op, OperationStatusFailed, reporter)

			return fmt.Errorf("execute operation: %w", err)
		}

		reportOperationStatus(op, OperationStatusCompleted, reporter)

		completedOpsIDsCh <- opID

		return nil
	})
}

func execOp(ctx context.Context, op *Operation, releaseNamespace string, taskStore *kdutil.Concurrent[*statestore.TaskStore], logStore *kdutil.Concurrent[*logstore.LogStore], informerFactory *kdutil.Concurrent[*informer.InformerFactory], history release.Historier, clientFactory kube.ClientFactorier, readinessTimeout, presenceTimeout, absenceTimeout time.Duration, noPodLogs bool) error {
	switch op.Type {
	case OperationTypeCreate:
		return execOpCreate(ctx, op, releaseNamespace, clientFactory)
	case OperationTypeRecreate:
		return execOpRecreate(ctx, op, releaseNamespace, taskStore, informerFactory, absenceTimeout, clientFactory)
	case OperationTypeUpdate:
		return execOpUpdate(ctx, op, releaseNamespace, clientFactory)
	case OperationTypeApply:
		return execOpApply(ctx, op, releaseNamespace, clientFactory)
	case OperationTypeDelete:
		return execOpDelete(ctx, op, releaseNamespace, clientFactory)
	case OperationTypeTrackReadiness:
		return execOpTrackReadiness(ctx, op, releaseNamespace, taskStore, logStore, informerFactory, readinessTimeout, noPodLogs, clientFactory)
	case OperationTypeTrackPresence:
		return execOpTrackPresence(ctx, op, releaseNamespace, taskStore, informerFactory, presenceTimeout, clientFactory)
	case OperationTypeTrackAbsence:
		return execOpTrackAbsence(ctx, op, releaseNamespace, taskStore, informerFactory, absenceTimeout, clientFactory)
	case OperationTypeCreateRelease:
		return execOpCreateRelease(ctx, op, history)
	case OperationTypeUpdateRelease:
		return execOpUpdateRelease(ctx, op, history)
	case OperationTypeDeleteRelease:
		return execOpDeleteRelease(ctx, op, history)
	case OperationTypeNoop:
	default:
		panic("unexpected operation type")
	}

	return nil
}

func execOpRecreate(ctx context.Context, op *Operation, releaseNamespace string, taskStore *kdutil.Concurrent[*statestore.TaskStore], informerFactory *kdutil.Concurrent[*informer.InformerFactory], absenceTimeout time.Duration, clientFactory kube.ClientFactorier) error {
	opConfig := op.Config.(*OperationConfigRecreate)

	if err := clientFactory.KubeClient().Delete(ctx, opConfig.ResourceSpec.ResourceMeta, kube.KubeClientDeleteOptions{
		DefaultNamespace:  releaseNamespace,
		PropagationPolicy: opConfig.DeletePropagation,
	}); err != nil {
		return fmt.Errorf("delete resource: %w", err)
	}

	namespace, err := getNamespace(ctx, opConfig.ResourceSpec.ResourceMeta, releaseNamespace, clientFactory)
	if err != nil {
		return fmt.Errorf("determine resource namespace: %w", err)
	}

	taskState := kdutil.NewConcurrent(
		statestore.NewAbsenceTaskState(opConfig.ResourceSpec.Name, namespace, opConfig.ResourceSpec.GroupVersionKind, statestore.AbsenceTaskStateOptions{}),
	)

	taskStore.RWTransaction(func(ts *statestore.TaskStore) {
		ts.AddAbsenceTaskState(taskState)
	})

	tracker := dyntracker.NewDynamicAbsenceTracker(taskState, informerFactory, clientFactory.Dynamic(), clientFactory.Mapper(), dyntracker.DynamicAbsenceTrackerOptions{
		Timeout:                    absenceTimeout,
		CaseInsensitiveGVKMatching: true,
	})

	if err := tracker.Track(ctx); err != nil {
		return fmt.Errorf("track resource absence: %w", err)
	}

	if _, err := clientFactory.KubeClient().Create(ctx, opConfig.ResourceSpec, kube.KubeClientCreateOptions{
		DefaultNamespace:    releaseNamespace,
		ForceReplicas:       opConfig.ForceReplicas,
		RetryOnWebhookError: true,
	}); err != nil {
		return fmt.Errorf("create resource: %w", err)
	}

	return nil
}

func execOpTrackAbsence(ctx context.Context, op *Operation, releaseNamespace string, taskStore *kdutil.Concurrent[*statestore.TaskStore], informerFactory *kdutil.Concurrent[*informer.InformerFactory], timeout time.Duration, clientFactory kube.ClientFactorier) error {
	opConfig := op.Config.(*OperationConfigTrackAbsence)

	namespace, err := getNamespace(ctx, opConfig.ResourceMeta, releaseNamespace, clientFactory)
	if err != nil {
		return fmt.Errorf("determine resource namespace: %w", err)
	}

	taskState := kdutil.NewConcurrent(
		statestore.NewAbsenceTaskState(opConfig.ResourceMeta.Name, namespace, opConfig.ResourceMeta.GroupVersionKind, statestore.AbsenceTaskStateOptions{}),
	)

	taskStore.RWTransaction(func(ts *statestore.TaskStore) {
		ts.AddAbsenceTaskState(taskState)
	})

	tracker := dyntracker.NewDynamicAbsenceTracker(taskState, informerFactory, clientFactory.Dynamic(), clientFactory.Mapper(), dyntracker.DynamicAbsenceTrackerOptions{
		Timeout:                    timeout,
		CaseInsensitiveGVKMatching: true,
	})

	if err := tracker.Track(ctx); err != nil {
		return fmt.Errorf("track resource absence: %w", err)
	}

	return nil
}

func execOpTrackPresence(ctx context.Context, op *Operation, releaseNamespace string, taskStore *kdutil.Concurrent[*statestore.TaskStore], informerFactory *kdutil.Concurrent[*informer.InformerFactory], timeout time.Duration, clientFactory kube.ClientFactorier) error {
	opConfig := op.Config.(*OperationConfigTrackPresence)

	namespace, err := getNamespace(ctx, opConfig.ResourceMeta, releaseNamespace, clientFactory)
	if err != nil {
		return fmt.Errorf("determine resource namespace: %w", err)
	}

	taskState := kdutil.NewConcurrent(
		statestore.NewPresenceTaskState(opConfig.ResourceMeta.Name, namespace, opConfig.ResourceMeta.GroupVersionKind, statestore.PresenceTaskStateOptions{}),
	)

	taskStore.RWTransaction(func(ts *statestore.TaskStore) {
		ts.AddPresenceTaskState(taskState)
	})

	tracker := dyntracker.NewDynamicPresenceTracker(taskState, informerFactory, clientFactory.Dynamic(), clientFactory.Mapper(), dyntracker.DynamicPresenceTrackerOptions{
		Timeout:                    timeout,
		CaseInsensitiveGVKMatching: true,
	})

	if err := tracker.Track(ctx); err != nil {
		return fmt.Errorf("track resource presence: %w", err)
	}

	return nil
}

func execOpTrackReadiness(ctx context.Context, op *Operation, releaseNamespace string, taskStore *kdutil.Concurrent[*statestore.TaskStore], logStore *kdutil.Concurrent[*logstore.LogStore], informerFactory *kdutil.Concurrent[*informer.InformerFactory], timeout time.Duration, noPodLogs bool, clientFactory kube.ClientFactorier) error {
	opConfig := op.Config.(*OperationConfigTrackReadiness)

	namespace, err := getNamespace(ctx, opConfig.ResourceMeta, releaseNamespace, clientFactory)
	if err != nil {
		return fmt.Errorf("determine resource namespace: %w", err)
	}

	taskState := kdutil.NewConcurrent(
		statestore.NewReadinessTaskState(opConfig.ResourceMeta.Name, namespace, opConfig.ResourceMeta.GroupVersionKind, statestore.ReadinessTaskStateOptions{
			FailMode:                opConfig.FailMode,
			TotalAllowFailuresCount: opConfig.FailuresAllowed,
		}),
	)

	taskStore.RWTransaction(func(ts *statestore.TaskStore) {
		ts.AddReadinessTaskState(taskState)
	})

	tracker, err := dyntracker.NewDynamicReadinessTracker(ctx, taskState, logStore, informerFactory, clientFactory.Static(), clientFactory.Dynamic(), clientFactory.Discovery(), clientFactory.Mapper(), readinessTrackerOptions(opConfig, timeout, noPodLogs))
	if err != nil {
		return fmt.Errorf("construct dynamic readiness tracker: %w", err)
	}

	if err := tracker.Track(ctx); err != nil {
		return fmt.Errorf("track resource readiness: %w", err)
	}

	return nil
}

func execOpApply(ctx context.Context, op *Operation, releaseNamespace string, clientFactory kube.ClientFactorier) error {
	opConfig := op.Config.(*OperationConfigApply)

	if _, err := clientFactory.KubeClient().Apply(ctx, opConfig.ResourceSpec, kube.KubeClientApplyOptions{
		DefaultNamespace:    releaseNamespace,
		RetryOnWebhookError: true,
	}); err != nil {
		return fmt.Errorf("apply resource: %w", err)
	}

	return nil
}

func execOpCreate(ctx context.Context, op *Operation, releaseNamespace string, clientFactory kube.ClientFactorier) error {
	opConfig := op.Config.(*OperationConfigCreate)

	if _, err := clientFactory.KubeClient().Create(ctx, opConfig.ResourceSpec, kube.KubeClientCreateOptions{
		DefaultNamespace:    releaseNamespace,
		ForceReplicas:       opConfig.ForceReplicas,
		RetryOnWebhookError: true,
	}); err != nil {
		return fmt.Errorf("create resource: %w", err)
	}

	return nil
}

func execOpCreateRelease(ctx context.Context, op *Operation, history release.Historier) error {
	opConfig := op.Config.(*OperationConfigCreateRelease)

	if err := history.CreateRelease(ctx, opConfig.Release.Accessor); err != nil {
		return fmt.Errorf("create release: %w", err)
	}

	return nil
}

func execOpDelete(ctx context.Context, op *Operation, releaseNamespace string, clientFactory kube.ClientFactorier) error {
	opConfig := op.Config.(*OperationConfigDelete)

	if err := clientFactory.KubeClient().Delete(ctx, opConfig.ResourceMeta, kube.KubeClientDeleteOptions{
		DefaultNamespace:  releaseNamespace,
		PropagationPolicy: opConfig.DeletePropagation,
	}); err != nil {
		return fmt.Errorf("delete resource: %w", err)
	}

	return nil
}

func execOpDeleteRelease(ctx context.Context, op *Operation, history release.Historier) error {
	opConfig := op.Config.(*OperationConfigDeleteRelease)

	if err := history.DeleteRelease(ctx, opConfig.ReleaseName, opConfig.ReleaseRevision); err != nil {
		return fmt.Errorf("delete release: %w", err)
	}

	return nil
}

func execOpUpdate(ctx context.Context, op *Operation, releaseNamespace string, clientFactory kube.ClientFactorier) error {
	opConfig := op.Config.(*OperationConfigUpdate)

	if _, err := clientFactory.KubeClient().Apply(ctx, opConfig.ResourceSpec, kube.KubeClientApplyOptions{
		DefaultNamespace:    releaseNamespace,
		RetryOnWebhookError: true,
	}); err != nil {
		return fmt.Errorf("apply resource: %w", err)
	}

	return nil
}

func execOpUpdateRelease(ctx context.Context, op *Operation, history release.Historier) error {
	opConfig := op.Config.(*OperationConfigUpdateRelease)

	opts := release.UpdateReleaseStateOptions{KeepDeployedTimestamps: opConfig.KeepDeployedTimestamps}

	var state release.RevisionState
	if opConfig.State != nil {
		state = *opConfig.State
	} else {
		if opConfig.Release == nil || opConfig.Release.Accessor == nil {
			return errors.New("release or state is required for release update")
		}

		var info *helmrelease.Info
		switch r := opConfig.Release.Accessor.Releaser().(type) {
		case *helmrelease.Release:
			info = r.Info
		case *v2release.Release:
			info = (*helmrelease.Info)(r.Info)
		}

		if info == nil {
			return errors.New("release info is required for release update")
		}

		state = release.RevisionState{Status: info.Status, FirstDeployed: info.FirstDeployed, LastDeployed: info.LastDeployed, Deleted: info.Deleted, Description: info.Description}
	}

	opts.Lifecycle = &release.ReleaseLifecycle{FirstDeployed: state.FirstDeployed, LastDeployed: state.LastDeployed, Deleted: state.Deleted, Description: state.Description}
	if opConfig.Release != nil {
		opts.FullRelease = opConfig.Release.Accessor
	}

	namespace, name, version := updateReleaseIdentity(opConfig)

	revision := release.Revision{Name: name, Namespace: namespace, Version: version}
	if err := history.UpdateReleaseState(ctx, revision, state.Status, opts); err != nil {
		if (opConfig.IgnoreNotFound || state.Status == helmreleasecommon.StatusSuperseded) && errors.Is(err, release.ErrReleaseNotFound) {
			return nil
		}

		return fmt.Errorf("update release: %w", err)
	}

	return nil
}

func findExecutableOpsIDs(opsMap map[string]map[string]graph.Edge[string]) []string {
	var executableOpsIDs []string
	for opID, edgeMap := range opsMap {
		if len(edgeMap) == 0 {
			executableOpsIDs = append(executableOpsIDs, opID)
		}
	}

	return executableOpsIDs
}

func getNamespace(ctx context.Context, resMeta *spec.ResourceMeta, releaseNamespace string, clientFactory kube.ClientFactorier) (string, error) {
	gvk := kdutil.LowercaseGVK(resMeta.GroupVersionKind)

	var (
		namespace  string
		namespaced bool
	)

	if err := clientFactory.KubeClient().ResetAndRetryOnUnknownGVR(ctx, func() error {
		var err error

		namespaced, err = clientFactory.KubeClient().Namespaced(ctx, gvk)
		if err != nil {
			return fmt.Errorf("check resource scope: %w", err)
		}

		return nil
	}); err != nil {
		return "", fmt.Errorf("check if resource is namespaced: %w", err)
	} else if namespaced {
		if resMeta.Namespace != "" {
			namespace = resMeta.Namespace
		} else {
			namespace = releaseNamespace
		}
	}

	return namespace, nil
}

func readinessTrackerOptions(opConfig *OperationConfigTrackReadiness, timeout time.Duration, noPodLogs bool) dyntracker.DynamicReadinessTrackerOptions {
	return dyntracker.DynamicReadinessTrackerOptions{
		Timeout:                                  timeout,
		NoActivityTimeout:                        opConfig.NoActivityTimeout,
		IgnoreReadinessProbeFailsByContainerName: opConfig.IgnoreReadinessProbeFailsByContainerName,
		CaseInsensitiveGVKMatching:               true,
		SaveLogsOnlyForNumberOfReplicas:          opConfig.SaveLogsOnlyForNumberOfReplicas,
		SaveLogsOnlyForContainers:                opConfig.SaveLogsOnlyForContainers,
		SaveLogsByRegex:                          opConfig.SaveLogsByRegex,
		SaveLogsByRegexForContainers:             opConfig.SaveLogsByRegexForContainers,
		IgnoreLogs:                               opConfig.IgnoreLogs || noPodLogs,
		IgnoreLogsForContainers:                  opConfig.IgnoreLogsForContainers,
		IgnoreLogsByRegex:                        opConfig.IgnoreLogsByRegex,
		IgnoreLogsByRegexForContainers:           opConfig.IgnoreLogsByRegexForContainers,
		SaveEvents:                               opConfig.SaveEvents,
	}
}
