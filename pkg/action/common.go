package action

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/quick"
	"github.com/alecthomas/chroma/v2/styles"
	"github.com/gookit/color"
	"github.com/samber/lo"
	"github.com/xo/terminfo"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"

	"github.com/werf/kubedog/pkg/dyntracker/logstore"
	"github.com/werf/kubedog/pkg/dyntracker/statestore"
	kdutil "github.com/werf/kubedog/pkg/dyntracker/util"
	"github.com/werf/kubedog/pkg/informer"
	"github.com/werf/nelm/v2/pkg/common"
	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/kube"
	"github.com/werf/nelm/v2/pkg/lock"
	"github.com/werf/nelm/v2/pkg/log"
	"github.com/werf/nelm/v2/pkg/plan"
	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource/spec"
	"github.com/werf/nelm/v2/pkg/util"
)

func init() {
	style := lo.Must(chroma.NewXMLStyle(strings.NewReader(syntaxHighlightTheme)))
	styles.Register(style)
}

const (
	// Lets the failure handling hit its own timeout and report it before the action gives up waiting
	// for it.
	failureHandlingTimeoutGrace = 10 * time.Second
	syntaxHighlightThemeName    = "solarized-dark-customized"
)

var (
	_ revisionLoader = (*release.History)(nil)

	syntaxHighlightTheme = fmt.Sprintf(`
<style name=%q>
  <entry type="Other" style="#9c4c2a"/>
  <entry type="Keyword" style="#719e07"/>
  <entry type="KeywordConstant" style="#9c4c2a"/>
  <entry type="KeywordDeclaration" style="#3f7541"/>
  <entry type="KeywordReserved" style="#3f7541"/>
  <entry type="KeywordType" style="#a14240"/>
  <entry type="NameBuiltin" style="#b58900"/>
  <entry type="NameBuiltinPseudo" style="#018727"/>
  <entry type="NameClass" style="#3f7541"/>
  <entry type="NameConstant" style="#9c4c2a"/>
  <entry type="NameDecorator" style="#3f7541"/>
  <entry type="NameEntity" style="#9c4c2a"/>
  <entry type="NameException" style="#9c4c2a"/>
  <entry type="NameFunction" style="#3f7541"/>
  <entry type="NameTag" style="#3f7541"/>
  <entry type="NameVariable" style="#3f7541"/>
  <entry type="LiteralStringBacktick" style="#586e75"/>
  <entry type="LiteralStringChar" style="#328a82"/>
  <entry type="LiteralStringEscape" style="#9c4c2a"/>
  <entry type="LiteralStringRegex" style="#a14240"/>
  <entry type="LiteralNumber" style="#328a82"/>
  <entry type="Operator" style="#719e07"/>
  <entry type="Comment" style="#586e75"/>
  <entry type="CommentSpecial" style="#719e07"/>
  <entry type="CommentPreproc" style="#719e07"/>
  <entry type="GenericDeleted" style="#a14240"/>
  <entry type="GenericEmph" style="italic"/>
  <entry type="GenericError" style="bold #a14240"/>
  <entry type="GenericHeading" style="#9c4c2a"/>
  <entry type="GenericInserted" style="#719e07"/>
  <entry type="GenericStrong" style="bold"/>
  <entry type="GenericSubheading" style="#3f7541"/>
</style>
`, syntaxHighlightThemeName)
)

type revisionLoader interface {
	release.RevisionLoader

	Revisions(ctx context.Context) ([]release.Metadata, error)
}

type ReleaseReportV3 struct {
	APIVersion          string                   `json:"apiVersion,omitempty"`
	Release             string                   `json:"release,omitempty"`
	Namespace           string                   `json:"namespace,omitempty"`
	Revision            int                      `json:"revision,omitempty"`
	Status              helmreleasestatus.Status `json:"status,omitempty"`
	CompletedOperations []string                 `json:"completedOperations,omitempty"`
	CanceledOperations  []string                 `json:"canceledOperations,omitempty"`
	FailedOperations    []string                 `json:"failedOperations,omitempty"`
}

type runFailureInstallPlanOptions struct {
	common.TrackingOptions

	LegacyProgressReporter *plan.LegacyProgressReporter
	NetworkParallelism     int
}

type runFailurePlanResult struct {
	CanceledResourceOps  []*plan.Operation
	CompletedResourceOps []*plan.Operation
	FailedResourceOps    []*plan.Operation
}

type previousReleaseOptions struct {
	skipPruned bool
}

func handleBuildPlanErr(ctx context.Context, installPlan *plan.Plan, planErr error, installGraphPath, tempDirPath, fallbackGraphFilename string) {
	var graphPath string
	if installGraphPath != "" {
		graphPath = installGraphPath
	} else {
		graphPath = filepath.Join(tempDirPath, fallbackGraphFilename)
	}

	if err := savePlanAsDot(installPlan, graphPath); err != nil {
		log.FromContext(ctx).Error(ctx, "Error: save plan graph: %s", err)

		return
	}

	log.FromContext(ctx).Warn(ctx, "Plan graph saved to %q for debugging", graphPath)
}

// The steps canceled by the loss of the release lock report only a canceled context.
func withLockLoss(detachedCtx context.Context, err error) error {
	if err == nil || !isReleaseLockLost(detachedCtx) || stderrors.Is(err, lock.ErrReleaseLockLost) {
		return err
	}

	return fmt.Errorf("%w: %w", lock.ErrReleaseLockLost, err)
}

// The deletions planned by a pending or failed revision after the last deployed one might never
// have run, so the resources of the last deployed revision that the last revision does not have
// must be deleted too.
func buildLastDeployedOnlyResSpecs(ctx context.Context, lastRelease *release.Release, lastRelResSpecs []*spec.ResourceSpec, lastDeployedRelease *release.Release) ([]*spec.ResourceSpec, error) {
	if lastDeployedRelease == nil || lastDeployedRelease.Version() == lastRelease.Version() {
		return nil, nil
	}

	lastDeployedResSpecs, err := lastDeployedRelease.ResourceSpecs(ctx)
	if err != nil {
		return nil, fmt.Errorf("convert last deployed release to resource specs: %w", err)
	}

	lastRelResIDs := lo.SliceToMap(lastRelResSpecs, func(resSpec *spec.ResourceSpec) (string, struct{}) {
		return resSpec.ID(), struct{}{}
	})

	return lo.Filter(lastDeployedResSpecs, func(resSpec *spec.ResourceSpec, _ int) bool {
		return !lo.HasKey(lastRelResIDs, resSpec.ID())
	}), nil
}

// Losing the lease of the release lock cancels both the action and its failure handling.
func cancelOnLockLoss(ctxCancelFn, detachedCtxCancelFn context.CancelCauseFunc) context.CancelCauseFunc {
	return func(cause error) {
		// The detached context goes first: an action that stops on ctx must find it canceled already.
		detachedCtxCancelFn(cause)
		ctxCancelFn(cause)
	}
}

func isReleaseLockLost(detachedCtx context.Context) bool {
	return stderrors.Is(context.Cause(detachedCtx), lock.ErrReleaseLockLost)
}

func loadDeployedAndPendingReleases(ctx context.Context, history revisionLoader, preloaded []*release.Release, opts previousReleaseOptions) ([]*release.Release, error) {
	revisions, err := history.Revisions(ctx)
	if err != nil {
		return nil, fmt.Errorf("get release revisions: %w", err)
	}

	revisions = lo.Filter(revisions, func(r release.Metadata, _ int) bool {
		status := helmreleasestatus.Status(r.Status)

		return !r.Deleting && (status == helmreleasestatus.StatusDeployed || status.IsPending())
	})

	rels := make([]*release.Release, 0, len(revisions))
	for _, revision := range revisions {
		rel, found := lo.Find(preloaded, func(r *release.Release) bool {
			return r != nil && r.Version() == revision.Version
		})
		if !found {
			rel = release.NewReleaseFromRevision(ctx, revision, history)
		}

		if err := rel.LoadHead(ctx); err != nil {
			if opts.skipPruned && stderrors.Is(err, release.ErrReleaseNotFound) {
				continue
			}

			if helmreleasestatus.Status(revision.Status).IsPending() {
				log.FromContext(ctx).Warn(ctx, "Skipped stuck revision %d of release %q with status %q: %s", revision.Version, revision.Name, revision.Status, err)

				continue
			}

			return nil, fmt.Errorf("get release revision %d: %w", revision.Version, err)
		}

		if opts.skipPruned && rel.Status().String() != revision.Status {
			rel = rel.WithStatus(ctx, helmreleasestatus.Status(revision.Status))
		}

		rels = append(rels, rel)
	}

	return rels, nil
}

// The failure plan and auto-rollback must still run after the deploy is canceled or timed out, so
// they run on trackingCtx, which ignores that cancellation, and get a timeout of their own.
func newFailureContext(trackingCtx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout == 0 {
		return context.WithCancel(trackingCtx)
	}

	return context.WithTimeoutCause(trackingCtx, timeout, fmt.Errorf("context timed out: failure handling timed out after %s", timeout.String()))
}

func newInformerFactory(ctx context.Context, watchErrCh chan error, dynamicClient dynamic.Interface) *kdutil.Concurrent[*informer.InformerFactory] {
	return informer.NewConcurrentInformerFactory(ctx.Done(), watchErrCh, dynamicClient, informer.ConcurrentInformerFactoryOptions{
		OnNonFatalWatchError: func(gvr schema.GroupVersionResource, namespace string, err error) {
			log.FromContext(ctx).Warn(ctx, "No access to %s in namespace %q, tracking continues without it: %s", gvr.GroupResource().String(), namespace, err)
		},
	})
}

// Reports enabled=false when release locking is disabled, in which case callers must skip acquiring
// the lock entirely.
func newReleaseLockManager(ctx context.Context, releaseNamespace string, clientFactory kube.ClientFactorier, legacyNoReleaseLock bool) (*lock.LockManager, bool, error) {
	if legacyNoReleaseLock {
		return nil, false, nil
	}

	lockManager, err := lock.NewLockManager(ctx, releaseNamespace, false, clientFactory)
	if err != nil {
		return nil, false, fmt.Errorf("construct lock manager: %w", err)
	}

	return lockManager, true, nil
}

func printNotes(ctx context.Context, notes string) {
	if notes == "" {
		return
	}

	log.FromContext(ctx).InfoBlock(ctx, log.BlockOptions{
		BlockTitle: color.Style{color.Bold, color.Blue}.Render("Release notes"),
	}, func() {
		log.FromContext(ctx).Info(ctx, notes)
	})
}

func printReport(ctx context.Context, report *ReleaseReportV3) {
	if totalOpsLen := len(report.CompletedOperations) + len(report.CanceledOperations) + len(report.FailedOperations); totalOpsLen == 0 {
		return
	}

	if len(report.CompletedOperations) > 0 {
		log.FromContext(ctx).InfoBlock(ctx, log.BlockOptions{
			BlockTitle: color.Style{color.Bold, color.Green}.Render("Completed operations"),
		}, func() {
			for _, op := range report.CompletedOperations {
				log.FromContext(ctx).Info(ctx, util.Capitalize(op))
			}
		})
	}

	if len(report.CanceledOperations) > 0 {
		log.FromContext(ctx).InfoBlock(ctx, log.BlockOptions{
			BlockTitle: color.Style{color.Bold, color.Yellow}.Render("Canceled operations"),
		}, func() {
			for _, op := range report.CanceledOperations {
				log.FromContext(ctx).Info(ctx, util.Capitalize(op))
			}
		})
	}

	if len(report.FailedOperations) > 0 {
		log.FromContext(ctx).InfoBlock(ctx, log.BlockOptions{
			BlockTitle: color.Style{color.Bold, color.Red}.Render("Failed operations"),
		}, func() {
			for _, op := range report.FailedOperations {
				log.FromContext(ctx).Info(ctx, util.Capitalize(op))
			}
		})
	}
}

func resolveDeployState(revisions []release.Metadata) (int, common.DeployType) {
	newRevision := 1
	if last, found := lo.Last(revisions); found {
		newRevision = last.Version + 1
	}

	switch {
	case len(release.DeployedRevisions(revisions)) > 0:
		return newRevision, common.DeployTypeUpgrade
	case len(revisions) > 0:
		return newRevision, common.DeployTypeInstall
	default:
		return newRevision, common.DeployTypeInitial
	}
}

func runFailurePlan(ctx context.Context, releaseNamespace string, failedPlan *plan.Plan, infos *plan.ResourceInfos, taskStore *kdutil.Concurrent[*statestore.TaskStore], logStore *kdutil.Concurrent[*logstore.LogStore], informerFactory *kdutil.Concurrent[*informer.InformerFactory], history *release.History, clientFactory *kube.ClientFactory, opts runFailureInstallPlanOptions) (result *runFailurePlanResult, nonCritErrs, critErrs *util.MultiError) {
	critErrs = &util.MultiError{}
	nonCritErrs = &util.MultiError{}

	log.FromContext(ctx).Debug(ctx, "Build failure plan")

	failurePlan, err := plan.BuildFailurePlan(ctx, failedPlan, infos, plan.BuildFailurePlanOptions{
		NoFinalTracking: opts.NoFinalTracking,
	})
	if err != nil {
		return nil, nonCritErrs, critErrs.Add(fmt.Errorf("build failure plan: %w", err))
	}

	if planIsUseless := lo.NoneBy(failurePlan.Operations(), func(op *plan.Operation) bool {
		switch op.Category {
		case plan.OperationCategoryResource, plan.OperationCategoryTrack, plan.OperationCategoryRelease:
			return true
		default:
			return false
		}
	}); planIsUseless {
		return &runFailurePlanResult{}, nonCritErrs, critErrs
	}

	log.FromContext(ctx).Debug(ctx, "Execute failure plan")

	if err := plan.ExecutePlan(ctx, releaseNamespace, failurePlan, taskStore, logStore, informerFactory, history, clientFactory, plan.ExecutePlanOptions{
		LegacyProgressReporter: opts.LegacyProgressReporter,
		TrackingOptions:        opts.TrackingOptions,
		NetworkParallelism:     opts.NetworkParallelism,
	}); err != nil {
		critErrs.Add(fmt.Errorf("execute failure plan: %w", err))
	}

	resourceOps := lo.Filter(failurePlan.Operations(), func(op *plan.Operation, _ int) bool {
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

	return &runFailurePlanResult{
		CanceledResourceOps:  canceledResourceOps,
		CompletedResourceOps: completedResourceOps,
		FailedResourceOps:    failedResourceOps,
	}, nonCritErrs, critErrs
}

func savePlanAsDot(plan *plan.Plan, path string) error {
	dotByte, err := plan.ToDOT()
	if err != nil {
		return fmt.Errorf("convert plan to DOT file: %w", err)
	}

	if err := os.WriteFile(path, dotByte, 0o600); err != nil {
		return fmt.Errorf("write DOT graph file at %q: %w", path, err)
	}

	return nil
}

func saveReport(reportPath string, report *ReleaseReportV3) error {
	reportByte, err := json.MarshalIndent(report, "", "\t")
	if err != nil {
		return fmt.Errorf("marshal report: %w", err)
	}

	if err := os.WriteFile(reportPath, reportByte, 0o600); err != nil {
		return fmt.Errorf("write report: %w", err)
	}

	return nil
}

// selectLastReleases selects the latest and the latest deployed revisions without reading their
// bodies. When they are the same revision, both are the same value, so a group is read only once.
func selectLastReleases(ctx context.Context, history *release.History) (*release.Release, *release.Release, error) {
	revisions, err := history.Revisions(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("get release revisions: %w", err)
	}

	lastRevision, found := lo.Last(revisions)
	if !found {
		return nil, nil, nil
	}

	last := release.NewReleaseFromRevision(ctx, lastRevision, history)

	deployedRevision, found := lo.Last(release.DeployedRevisions(revisions))
	if !found {
		return last, nil, nil
	}

	if deployedRevision.Version == lastRevision.Version {
		return last, last, nil
	}

	return last, release.NewReleaseFromRevision(ctx, deployedRevision, history), nil
}

func writeWithSyntaxHighlight(outStream io.Writer, text, lang string, colorLevel terminfo.ColorLevel) error {
	if colorLevel == color.LevelNo {
		if _, err := outStream.Write([]byte(text)); err != nil {
			return fmt.Errorf("write to output: %w", err)
		}

		return nil
	}

	var formatterName string
	switch colorLevel {
	case color.Level16:
		formatterName = "terminal16"
	case color.Level256:
		formatterName = "terminal256"
	case color.LevelRgb:
		formatterName = "terminal16m"
	default:
		panic(fmt.Sprintf("unexpected color level %d", colorLevel))
	}

	if err := quick.Highlight(outStream, text, lang, formatterName, syntaxHighlightThemeName); err != nil {
		return fmt.Errorf("highlight and write to output: %w", err)
	}

	return nil
}
