package action

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"sync/atomic"
	"time"

	"github.com/gookit/color"
	"github.com/samber/lo"
	"k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/werf/kubedog/pkg/dyntracker/logstore"
	"github.com/werf/kubedog/pkg/dyntracker/statestore"
	kdutil "github.com/werf/kubedog/pkg/dyntracker/util"
	"github.com/werf/kubedog/pkg/informer"
	"github.com/werf/nelm/v2/pkg/chart"
	"github.com/werf/nelm/v2/pkg/common"
	helmchart "github.com/werf/nelm/v2/pkg/helm/pkg/chart"
	"github.com/werf/nelm/v2/pkg/helm/pkg/registry"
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
	"github.com/werf/nelm/v2/pkg/werfdata"
)

const DefaultReleaseInstallLogLevel = log.InfoLevel

var _ release.Historier = (*savedPlanHistory)(nil)

type ReleaseInstallOptions struct {
	common.ChartRepoConnectionOptions
	common.KubeConnectionOptions
	common.ReleaseInstallRuntimeOptions
	common.SecretValuesOptions
	common.TrackingOptions
	common.ValuesOptions

	// AutoRollback, when true, automatically rolls back to the previous deployed release on installation failure.
	// Only works if there is a previously successfully deployed release.
	AutoRollback bool
	// Chart specifies the chart to install. Can be a local directory path, chart archive,
	// OCI registry URL (oci://registry/chart), or chart repository reference (repo/chart).
	// Defaults to current directory if not specified.
	Chart string
	// ChartAppVersion overrides the appVersion field in Chart.yaml.
	// Used to set application version metadata without modifying the chart file.
	ChartAppVersion string
	// ChartProvenanceKeyring is the path to a keyring file containing public keys
	// used to verify chart provenance signatures. Used with signed charts for security.
	ChartProvenanceKeyring string
	// ChartProvenanceStrategy defines how to verify chart provenance.
	// Defaults to DefaultChartProvenanceStrategy if not set.
	ChartProvenanceStrategy string
	// ChartRepoSkipUpdate, when true, skips updating the chart repository cache before fetching the chart.
	// Useful for offline operations or when repository is known to be up-to-date.
	ChartRepoSkipUpdate bool
	// ChartVersion specifies the version of the chart to install (e.g., "1.2.3").
	// If not specified, the latest version is used.
	ChartVersion string
	// DefaultChartAPIVersion sets the default Chart API version when Chart.yaml doesn't specify one.
	DefaultChartAPIVersion string
	// DefaultChartName sets the default chart name when Chart.yaml doesn't specify one.
	DefaultChartName string
	// DefaultChartVersion sets the default chart version when Chart.yaml doesn't specify one.
	DefaultChartVersion string
	// DockerConfig is the path to the Docker configuration directory (e.g., ~/.docker).
	DockerConfig string
	// DropInvalidAnnotationsAndLabels disables strict annotations and labels validation.
	DropInvalidAnnotationsAndLabels bool
	// IgnoreBundleJS, when true, ignores the existing bundle.js and rebuilds it from TypeScript sources,
	// installing their dependencies with the package manager of the chart if they are not installed.
	IgnoreBundleJS bool
	// InstallGraphPath, if specified, saves the Graphviz representation of the install plan to this file path.
	// Useful for debugging and visualizing the dependency graph of resource operations.
	InstallGraphPath string
	// InstallReportPath, if specified, saves a JSON report of the installation results to this file path.
	// The report includes the release status and lists of completed, canceled, and failed operations.
	InstallReportPath string
	// LegacyChartRenderResult, if specified, installs this ChartRender result (Remote, not
	// LintMode) instead of rendering the chart again; render options are taken from it and
	// ignored here. Fails if the release revision or deploy type changed since the render.
	// Incompatible with plan artifacts.
	LegacyChartRenderResult *ChartRenderResultV2
	// LegacyChartType specifies the chart type for legacy compatibility.
	// Used internally for backward compatibility with werf integration.
	LegacyChartType common.LegacyChartType
	// LegacyExtraValues provides additional values programmatically.
	// Used internally for backward compatibility with werf integration.
	LegacyExtraValues map[string]interface{}
	// LegacyLogRegistryStreamOut is the output writer for Helm registry client logs.
	// Defaults to io.Discard if not set. Used for debugging registry operations.
	LegacyLogRegistryStreamOut io.Writer
	// LegacyNoReleaseLock, when true, disables acquiring the werf-synchronization release lock in the cluster.
	LegacyNoReleaseLock bool
	// LegacyPatches are patch rules supplied programmatically, applied after
	// chart-shipped and PatchesFiles rules. Rules are UNSCOPED: use Match.Charts to
	// constrain a rule to a (sub)chart, which matches chart path segments and so does not
	// reach nested sub-subcharts unless they are listed too.
	// When LegacyPlanArtifact is used, what gets applied was already fixed by
	// ReleasePlanInstall, and these rules only feed the diff patches of the auto-rollback
	// plan.
	LegacyPatches spec.Patches
	// LegacyPlanArtifact provides plan artifact as a result of the release plan install action.
	LegacyPlanArtifact *PlanArtifact
	// LegacyProgressReportCh, when non-nil, receives ProgressReport snapshots during deployment.
	// Must be a buffered channel with capacity >= 1. Intermediate reports may be dropped if the
	// consumer is slow; checkpoints and the final report use blocking sends, interruptible by
	// cancellation. ReleaseInstall closes the channel when it returns, on every path.
	// Incompatible with AutoRollback. See docs/progress-report.md.
	LegacyProgressReportCh chan<- progrep.ProgressReport
	// LegacyProgressReportPhases enables preparation phases and their details. Reports may arrive
	// before the plan is built, with no operations. Requires LegacyProgressReportCh to receive them.
	LegacyProgressReportPhases bool
	// NetworkParallelism limits the number of concurrent network-related operations (API calls, resource fetches).
	// Defaults to DefaultNetworkParallelism if not set or <= 0.
	NetworkParallelism int
	// NoCreateNamespace, when true, skips creating the release namespace entirely.
	NoCreateNamespace bool
	// NoShowNotes, when true, suppresses printing of NOTES.txt after successful installation.
	// NOTES.txt typically contains usage instructions and next steps.
	NoShowNotes bool
	// NodeBinaryPath, if specified, uses this path as the Node.js binary instead of the one in PATH.
	NodeBinaryPath string
	// PlanArtifactLifetime, specifies how long plan artifact be valid.
	PlanArtifactLifetime time.Duration
	// PlanArtifactPath, if specified, saves the install plan artifact to this file path.
	PlanArtifactPath string
	// RegistryCredentialsPath is the path to Docker config.json file with registry credentials.
	// Defaults to DockerConfig/config.json if not set.
	// Used for authenticating to OCI registries when pulling charts.
	RegistryCredentialsPath string
	// ReleaseHistoryLimit sets the maximum number of release revisions to keep in storage.
	// When exceeded, the oldest revisions are deleted. Defaults to DefaultReleaseHistoryLimit if not set or <= 0.
	// Note: Only release metadata is deleted; actual Kubernetes resources are not affected.
	// Unlike ReleaseInstallRuntimeOptions, not frozen in the plan artifact: the value passed here always applies.
	ReleaseHistoryLimit int
	// RollbackGraphPath, if specified, saves the Graphviz representation of the rollback plan (if auto-rollback occurs)
	// to this file path. Only used when AutoRollback is true and rollback is triggered.
	RollbackGraphPath string
	// ShowSubchartNotes, when true, shows NOTES.txt from subcharts in addition to the main chart's notes.
	// By default, only the parent chart's NOTES.txt is displayed.
	ShowSubchartNotes bool
	// TempDirPath is the directory for temporary files during the operation.
	// A temporary directory is created automatically if not specified.
	TempDirPath string
	// TemplatesAllowDNS, when true, enables DNS lookups in chart templates using template functions.
	// WARNING: This can make template rendering non-deterministic and slower.
	TemplatesAllowDNS bool
	// Timeout is the maximum duration of the release installation. If the installation fails,
	// is canceled or times out, the failure plan and auto-rollback get the same duration again.
	// If 0, no timeout is applied and the operation runs until completion or error.
	Timeout time.Duration
}

// savedPlanHistory replaces the copies of the predecessors in a saved plan, possibly stale, with
// the ones read in this run. Storage reads the stored body of any other revision itself.
type savedPlanHistory struct {
	release.Historier

	liveReleases []helmrel.Accessor
}

func (h *savedPlanHistory) UpdateReleaseState(ctx context.Context, rel helmrel.Accessor, opts release.UpdateReleaseStateOptions) error {
	status, err := release.ReleaseStatus(ctx, rel)
	if err != nil {
		return fmt.Errorf("get target release status: %w", err)
	}

	live, found := lo.Find(h.liveReleases, func(live helmrel.Accessor) bool {
		return live != nil && live.Name() == rel.Name() && live.Namespace() == rel.Namespace() && live.Version() == rel.Version()
	})
	if found {
		copied, err := live.Copy()
		if err != nil {
			return fmt.Errorf("copy release: %w", err)
		}

		copied.SetStatus(status)
		rel = copied
	} else {
		opts.UseStoredPayload = true
	}

	if err := h.Historier.UpdateReleaseState(ctx, rel, opts); err != nil {
		return fmt.Errorf("update release state: %w", err)
	}

	return nil
}

type runRollbackPlanOptions struct {
	common.ReleaseInstallRuntimeOptions
	common.TrackingOptions

	LegacyPatches      spec.Patches
	NetworkParallelism int
	RollbackGraphPath  string

	preloaded []helmrel.Accessor
}

type runRollbackPlanResult struct {
	CanceledResourceOps  []*plan.Operation
	CompletedResourceOps []*plan.Operation
	FailedResourceOps    []*plan.Operation
}

type ReleaseInstallResultV1 struct {
	APIVersion string                       `json:"apiVersion"`
	Release    *ReleaseInstallResultRelease `json:"release"`
	Resources  []*spec.ResourceSpec         `json:"resources,omitempty"`
}

type ReleaseInstallResultRelease struct {
	Name      string                   `json:"name"`
	Namespace string                   `json:"namespace"`
	Revision  int                      `json:"revision"`
	Status    helmreleasestatus.Status `json:"status"`
}

type releaseInstallOutcome struct {
	err    error
	result *ReleaseInstallResultV1
}

// Install or upgrade the Helm release. Returns a result unless the release failed with critical
// errors. The result is also returned when the release was skipped as already up to date
// (Release.Status is StatusSkipped) and when non-critical errors are returned alongside it.
func ReleaseInstall(ctx context.Context, releaseName, releaseNamespace string, opts ReleaseInstallOptions) (*ReleaseInstallResultV1, error) {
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
		return releaseInstall(ctx, ctxCancelFn, context.WithoutCancel(ctx), &atomic.Bool{}, releaseName, releaseNamespace, opts, reporter)
	}

	ctx, _ = context.WithTimeoutCause(ctx, opts.Timeout, fmt.Errorf("context timed out: action timed out after %s", opts.Timeout.String()))

	// The failure plan and auto-rollback outlive the timeout, but not this function.
	detachedCtx, detachedCtxCancelFn := context.WithCancelCause(context.WithoutCancel(ctx))
	defer detachedCtxCancelFn(fmt.Errorf("context canceled: action finished"))

	executingPlan := &atomic.Bool{}

	actionCh := make(chan *releaseInstallOutcome, 1)
	go func() {
		result, err := releaseInstall(ctx, ctxCancelFn, detachedCtx, executingPlan, releaseName, releaseNamespace, opts, reporter)
		actionCh <- &releaseInstallOutcome{err: err, result: result}
	}()

	select {
	case outcome := <-actionCh:
		return outcome.result, outcome.err
	case <-ctx.Done():
	}

	// A canceled plan execution is followed by the failure plan and auto-rollback, which have a
	// timeout of their own.
	if !executingPlan.Load() {
		return nil, context.Cause(ctx)
	}

	select {
	case outcome := <-actionCh:
		return outcome.result, outcome.err
	case <-time.After(opts.Timeout + failureHandlingTimeoutGrace):
		return nil, context.Cause(ctx)
	}
}

func releaseInstall(ctx context.Context, ctxCancelFn context.CancelCauseFunc, detachedCtx context.Context, executingPlan *atomic.Bool, releaseName, releaseNamespace string, opts ReleaseInstallOptions, reporter *plan.LegacyProgressReporter) (*ReleaseInstallResultV1, error) {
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
		return nil, fmt.Errorf("get current working directory: %w", err)
	}

	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("get home directory: %w", err)
	}

	opts, err = applyReleaseInstallOptionsDefaults(opts, currentDir, homeDir)
	if err != nil {
		return nil, fmt.Errorf("build release install options: %w", err)
	}

	defer setEnvUntilRestore("WERF_SECRET_KEY", opts.SecretKey)()

	var planArtifact *PlanArtifact

	if opts.PlanArtifactPath != "" {
		log.Default.Info(ctx, "Using %s plan artifact", opts.PlanArtifactPath)

		log.Default.Debug(ctx, "Read plan artifact")

		planArtifact, err = ReadPlanArtifact(ctx, opts.PlanArtifactPath, opts.SecretKey, opts.SecretWorkDir)
		if err != nil {
			return nil, fmt.Errorf("read plan artifact from %s: %w", opts.PlanArtifactPath, err)
		}
	} else {
		planArtifact = opts.LegacyPlanArtifact
	}

	usePlan := planArtifact != nil

	if usePlan {
		log.Default.Debug(ctx, "Validate plan artifact")

		if err := ValidatePlanArtifact(planArtifact, opts.PlanArtifactLifetime); err != nil {
			return nil, fmt.Errorf("validate plan artifact: %w", err)
		}

		releaseNamespace = planArtifact.Release.Namespace
		releaseName = planArtifact.Release.Name

		opts.ReleaseInstallRuntimeOptions = planArtifact.Data.Options
	}

	var helmRegistryClient *registry.Client
	if !usePlan && opts.LegacyChartRenderResult == nil {
		helmRegistryClient, err = newChartRegistryClient(ctx, opts.Chart, opts.ChartRepoConnectionOptions, opts.RegistryCredentialsPath, opts.LegacyLogRegistryStreamOut)
		if err != nil {
			return nil, fmt.Errorf("construct registry client: %w", err)
		}
	}

	if !usePlan && opts.LegacyChartRenderResult == nil && (releaseName == "" || releaseNamespace == "") {
		downloadDir, err := os.MkdirTemp(opts.TempDirPath, "chart-download-")
		if err != nil {
			return nil, fmt.Errorf("create chart download directory: %w", err)
		}
		defer os.RemoveAll(downloadDir)

		opts.Chart, releaseName, releaseNamespace, err = loadRecordedRelease(ctx, opts.Chart, helmRegistryClient, downloadDir, releaseName, releaseNamespace, chart.DownloadChartOptions{
			ChartRepoConnectionOptions: opts.ChartRepoConnectionOptions,
			ChartProvenanceKeyring:     opts.ChartProvenanceKeyring,
			ChartProvenanceStrategy:    opts.ChartProvenanceStrategy,
			ChartVersion:               opts.ChartVersion,
		})
		if err != nil {
			return nil, fmt.Errorf("resolve release: %w", err)
		}
	}

	if err := requireRelease(releaseName, releaseNamespace); err != nil {
		return nil, err
	}

	if renderResult := opts.LegacyChartRenderResult; renderResult != nil {
		if renderResult.installable.ReleaseName != releaseName || renderResult.installable.ReleaseNamespace != releaseNamespace {
			return nil, fmt.Errorf("chart render result release mismatch: expected %q (namespace: %q), got %q (namespace: %q)",
				renderResult.installable.ReleaseName, renderResult.installable.ReleaseNamespace, releaseName, releaseNamespace)
		}
	}

	kubeConfig, err := kube.NewKubeConfig(ctx, kube.KubeConfigOptions{
		KubeConnectionOptions: opts.KubeConnectionOptions,
		KubeContextNamespace:  releaseNamespace, // TODO: unset it everywhere
	})
	if err != nil {
		return nil, fmt.Errorf("construct kube config: %w", err)
	}

	clientFactory, err := kube.NewClientFactory(ctx, kubeConfig)
	if err != nil {
		return nil, fmt.Errorf("construct kube client factory: %w", err)
	}

	releaseStorage, err := release.NewReleaseStorage(ctx, releaseNamespace, opts.ReleaseStorageDriver, clientFactory, release.ReleaseStorageOptions{
		HistoryLimit:  opts.ReleaseHistoryLimit,
		SQLConnection: opts.ReleaseStorageSQLConnection,
	})
	if err != nil {
		return nil, fmt.Errorf("construct release storage: %w", err)
	}

	lockManager, lockEnabled, err := newReleaseLockManager(ctx, releaseNamespace, clientFactory, opts.LegacyNoReleaseLock)
	if err != nil {
		return nil, err
	}

	if !opts.NoCreateNamespace {
		if err := createReleaseNamespace(ctx, clientFactory, releaseNamespace); err != nil {
			return nil, fmt.Errorf("create release namespace: %w", err)
		}
	}

	log.Default.Info(ctx, color.Style{color.Bold, color.Green}.Render("Start release")+" %q (namespace: %q)", releaseName, releaseNamespace)

	if lockEnabled {
		if lock, err := lockManager.LockRelease(ctx, releaseName); err != nil {
			return nil, fmt.Errorf("lock release: %w", err)
		} else {
			defer func() {
				_ = lockManager.Unlock(lock)
			}()
		}
	}

	log.Default.Debug(ctx, "Build release history")

	history, err := release.BuildHistory(ctx, releaseName, releaseStorage, release.BuildHistoryOptions{})
	if err != nil {
		return nil, fmt.Errorf("build release history: %w", err)
	}

	prevRelease, prevDeployedRelease, err := loadInstallPredecessors(ctx, history, installPredecessorOptions{compareConfig: true, autoRollback: opts.AutoRollback, needDeployed: !usePlan})
	if err != nil {
		return nil, fmt.Errorf("load release predecessors: %w", err)
	}

	revisions, err := history.Revisions(ctx)
	if err != nil {
		return nil, fmt.Errorf("get release revisions: %w", err)
	}

	newRevision, deployType := resolveDeployState(revisions)

	// Like release rollback, auto-rollback uses the caller's options, without the ones from the
	// .werf-data of the new chart that are merged below.
	rollbackRuntimeOptions := opts.ReleaseInstallRuntimeOptions
	if usePlan && planArtifact.Data.RollbackOptions != nil {
		rollbackRuntimeOptions = *planArtifact.Data.RollbackOptions
	}

	var (
		installPlan  *plan.Plan
		newRelease   helmrel.Accessor
		instResInfos []*plan.InstallableResourceInfo
		relInfos     []*plan.ReleaseInfo
	)

	if usePlan {
		if planArtifact.Release.Revision != newRevision {
			return nil, fmt.Errorf("plan artifact release revision mismatch: expected %d, got %d",
				planArtifact.Release.Revision, newRevision)
		}

		installPlan = planArtifact.Data.Plan

		if planArtifact.Data.Release == nil || planArtifact.Data.Release.Accessor == nil {
			return nil, fmt.Errorf("plan artifact has no release")
		}

		newRelease = planArtifact.Data.Release.Accessor

		instResInfos = planArtifact.Data.InstallableResourceInfos
		relInfos = planArtifact.Data.ReleaseInfos
	} else {
		prevReleaseFailed := prevRelease != nil && prevRelease.Status() == helmreleasestatus.StatusFailed.String()

		var (
			releasableResSpecs []*spec.ResourceSpec
			chartAccessor      helmchart.Accessor
			releaseConfig      map[string]interface{}
			notes              string
			diffPatches        []*spec.CompiledPatch
		)

		if opts.LegacyChartRenderResult != nil {
			log.Default.Debug(ctx, "Use chart render result")

			installable := opts.LegacyChartRenderResult.installable

			opts.ReleaseInstallRuntimeOptions, err = mergeWerfDataRuntimeOptions(installable.Chart, opts.ReleaseInstallRuntimeOptions)
			if err != nil {
				return nil, fmt.Errorf("merge chart %s options: %w", werfdata.DirName, err)
			}

			if installable.Revision != newRevision {
				return nil, fmt.Errorf("chart render result release revision mismatch: expected %d, got %d", installable.Revision, newRevision)
			}

			if installable.DeployType != deployType {
				return nil, fmt.Errorf("chart render result deploy type mismatch: expected %q, got %q", installable.DeployType, deployType)
			}

			resSpecs := installable.ResourceSpecs
			if opts.NoInstallStandaloneCRDs {
				resSpecs = lo.Reject(resSpecs, func(res *spec.ResourceSpec, _ int) bool {
					return res.StoreAs == common.StoreAsNone
				})
			}

			log.Default.Debug(ctx, "Build releasable resource specs")

			var patchers []spec.ResourcePatcher
			if opts.LegacyHelmCompatibleTracking {
				patchers = append(patchers, spec.NewLegacyOnlyTrackJobsPatcher())
			}

			releasableResSpecs, err = spec.BuildPatchedResourceSpecs(ctx, releaseNamespace, resSpecs, patchers)
			if err != nil {
				return nil, fmt.Errorf("build releasable resource specs: %w", err)
			}

			patches, err := resolveDiffPatches(installable.Chart, opts.DefaultPatchesDisable, opts.PatchesFiles, opts.LegacyPatches)
			if err != nil {
				return nil, fmt.Errorf("resolve diff patches: %w", err)
			}

			chartAccessor = installable.Chart
			releaseConfig = installable.ReleaseConfig
			notes = installable.Notes
			diffPatches = patches.Diff
		} else {
			helmOptions := common.HelmOptions{
				ChartLoadOpts: common.ChartLoadOptions{
					ChartAppVersion:            opts.ChartAppVersion,
					ChartType:                  opts.LegacyChartType,
					DefaultChartAPIVersion:     opts.DefaultChartAPIVersion,
					DefaultChartName:           opts.DefaultChartName,
					DefaultChartVersion:        opts.DefaultChartVersion,
					DefaultSecretValuesDisable: opts.DefaultSecretValuesDisable,
					DefaultValuesDisable:       opts.DefaultValuesDisable,
					ExtraValues:                opts.LegacyExtraValues,
					SecretKeyIgnore:            opts.SecretKeyIgnore,
					SecretValuesFiles:          opts.SecretValuesFiles,
					SecretWorkDir:              opts.SecretWorkDir,
				},
			}

			log.Default.Debug(ctx, "Render chart")

			if phaseReporter != nil {
				phaseReporter.ReportPhase(ctx, progrep.PhaseKindRendering, plan.ReportPhaseOptions{
					RenderDetails: &progrep.RenderDetails{},
				})
			}

			renderChartResult, err := chart.RenderChart(ctx, opts.Chart, releaseName, releaseNamespace, newRevision, deployType, helmRegistryClient, clientFactory, chart.RenderChartOptions{
				ChartRepoConnectionOptions:      opts.ChartRepoConnectionOptions,
				ValuesOptions:                   opts.ValuesOptions,
				ChartProvenanceKeyring:          opts.ChartProvenanceKeyring,
				ChartProvenanceStrategy:         opts.ChartProvenanceStrategy,
				ChartRepoNoUpdate:               opts.ChartRepoSkipUpdate,
				ChartVersion:                    opts.ChartVersion,
				DropInvalidAnnotationsAndLabels: opts.DropInvalidAnnotationsAndLabels,
				HelmOptions:                     helmOptions,
				NoValuesSchemaValidation:        opts.NoValuesSchemaValidation,
				NoStandaloneCRDs:                opts.NoInstallStandaloneCRDs,
				Remote:                          true,
				SubchartNotes:                   opts.ShowSubchartNotes,
				TemplatesAllowDNS:               opts.TemplatesAllowDNS,
				IgnoreBundleJS:                  opts.IgnoreBundleJS,
				NodeBinaryPath:                  opts.NodeBinaryPath,
				TempDirPath:                     opts.TempDirPath,
			})
			if err != nil {
				return nil, fmt.Errorf("render chart: %w", err)
			}

			opts.ReleaseInstallRuntimeOptions, err = mergeWerfDataRuntimeOptions(renderChartResult.Chart, opts.ReleaseInstallRuntimeOptions)
			if err != nil {
				return nil, fmt.Errorf("merge chart %s options: %w", werfdata.DirName, err)
			}

			log.Default.Debug(ctx, "Resolve patches")

			patches, err := resolvePatches(renderChartResult.Chart, opts.DefaultPatchesDisable, opts.PatchesFiles, opts.LegacyPatches, renderChartResult.Values)
			if err != nil {
				return nil, fmt.Errorf("resolve patches: %w", err)
			}

			log.Default.Debug(ctx, "Build transformed resource specs")

			transformedResSpecs, err := spec.BuildTransformedResourceSpecs(ctx, releaseNamespace, renderChartResult.ResourceSpecs, []spec.ResourceTransformer{
				spec.NewResourceListsTransformer(),
			})
			if err != nil {
				return nil, fmt.Errorf("build transformed resource specs: %w", err)
			}

			log.Default.Debug(ctx, "Build render patched resource specs")

			renderPatchedResSpecs, err := spec.BuildRenderPatchedResourceSpecs(ctx, releaseNamespace, transformedResSpecs, patches.Render)
			if err != nil {
				return nil, fmt.Errorf("build render patched resource specs: %w", err)
			}

			log.Default.Debug(ctx, "Build releasable resource specs")

			patchers := []spec.ResourcePatcher{
				spec.NewExtraMetadataPatcher(opts.ExtraAnnotations, opts.ExtraLabels),
				spec.NewSecretStringDataPatcher(),
			}

			if opts.LegacyHelmCompatibleTracking {
				patchers = append(patchers, spec.NewLegacyOnlyTrackJobsPatcher())
			}

			releasableResSpecs, err = spec.BuildPatchedResourceSpecs(ctx, releaseNamespace, renderPatchedResSpecs, patchers)
			if err != nil {
				return nil, fmt.Errorf("build releasable resource specs: %w", err)
			}

			if phaseReporter != nil {
				phaseReporter.ReportPhase(ctx, progrep.PhaseKindRendering, plan.ReportPhaseOptions{
					RenderDetails: &progrep.RenderDetails{ResourceCount: lo.ToPtr(len(releasableResSpecs))},
				})
				phaseReporter.ReportCheckpoint(ctx)
			}

			chartAccessor = renderChartResult.Chart
			releaseConfig = renderChartResult.ReleaseConfig
			notes = renderChartResult.Notes
			diffPatches = patches.Diff
		}

		newRelease, err = release.NewRelease(releaseName, releaseNamespace, newRevision, deployType, releasableResSpecs, chartAccessor, releaseConfig, release.ReleaseOptions{
			InfoAnnotations: opts.ReleaseInfoAnnotations,
			Labels:          opts.ReleaseLabels,
			Notes:           notes,
		})
		if err != nil {
			return nil, fmt.Errorf("construct new release: %w", err)
		}

		log.Default.Debug(ctx, "Convert previous release to resource specs")

		var prevRelResSpecs []*spec.ResourceSpec
		if prevRelease != nil {
			prevRelResSpecs, err = release.ReleaseToResourceSpecs(ctx, prevRelease, releaseNamespace)
			if err != nil {
				return nil, fmt.Errorf("convert previous release to resource specs: %w", err)
			}
		}

		log.Default.Debug(ctx, "Build last deployed only resource specs")

		lastDeployedOnlyResSpecs, err := buildLastDeployedOnlyResSpecs(ctx, prevRelease, prevRelResSpecs, prevDeployedRelease, releaseNamespace)
		if err != nil {
			return nil, fmt.Errorf("build last deployed only resource specs: %w", err)
		}

		log.Default.Debug(ctx, "Convert new release to resource specs")

		newRelResSpecs, err := release.ReleaseToResourceSpecs(ctx, newRelease, releaseNamespace)
		if err != nil {
			return nil, fmt.Errorf("convert new release to resource specs: %w", err)
		}

		log.Default.Debug(ctx, "Build resources")

		instResources, delResources, err := resource.BuildResources(ctx, deployType, releaseNamespace, prevRelResSpecs, newRelResSpecs, []spec.ResourcePatcher{
			spec.NewReleaseMetadataPatcher(releaseName, releaseNamespace),
			spec.NewExtraMetadataPatcher(opts.ExtraRuntimeAnnotations, opts.ExtraRuntimeLabels),
		}, resource.BuildResourcesOptions{
			DefaultDeletePropagation: metav1.DeletionPropagation(opts.DefaultDeletePropagation),
			DeleteOnlyResSpecs:       lastDeployedOnlyResSpecs,
			NoPodLogs:                opts.NoPodLogs,
		})
		if err != nil {
			return nil, fmt.Errorf("build resources: %w", err)
		}

		log.Default.Debug(ctx, "Locally validate resources")

		if err := resource.ValidateLocal(ctx, releaseNamespace, instResources, opts.ResourceValidationOptions); err != nil {
			return nil, fmt.Errorf("locally validate resources: %w", err)
		}

		log.Default.Debug(ctx, "Build resource infos")

		var delResInfos []*plan.DeletableResourceInfo

		lastDeployedOrLastRelease := lo.Ternary(prevDeployedRelease != nil, prevDeployedRelease, prevRelease)

		var lastDeployedOrLastRelResSpecs []*spec.ResourceSpec
		if lastDeployedOrLastRelease != nil {
			lastDeployedOrLastRelResSpecs, err = release.ReleaseToResourceSpecs(ctx, lastDeployedOrLastRelease, releaseNamespace)
			if err != nil {
				return nil, fmt.Errorf("convert last deployed or last release to resource specs: %w", err)
			}
		}

		var onResourceAnalyzed func(context.Context)
		if phaseReporter != nil {
			phaseReporter.ReportPhase(ctx, progrep.PhaseKindAnalyzing, plan.ReportPhaseOptions{
				AnalyzeDetails: &progrep.AnalyzeDetails{Total: len(instResources) + len(delResources)},
			})
			onResourceAnalyzed = phaseReporter.ReportAnalyzedResource
		}

		instResInfos, delResInfos, err = plan.BuildResourceInfos(ctx, deployType, releaseName, releaseNamespace, instResources, delResources, prevReleaseFailed, clientFactory, plan.BuildResourceInfosOptions{
			OnResourceAnalyzed:                 onResourceAnalyzed,
			DiffPatches:                        diffPatches,
			NetworkParallelism:                 opts.NetworkParallelism,
			NoRemoveManualChanges:              opts.NoRemoveManualChanges,
			LastDeployedOrLastRelResourceSpecs: lastDeployedOrLastRelResSpecs,
			ExtraRuntimeAnnotations:            opts.ExtraRuntimeAnnotations,
			ExtraRuntimeLabels:                 opts.ExtraRuntimeLabels,
		})
		if err != nil {
			return nil, fmt.Errorf("build resource infos: %w", err)
		}

		if phaseReporter != nil {
			phaseReporter.ReportCheckpoint(ctx)
			phaseReporter.ReportPhase(ctx, progrep.PhaseKindPlanning, plan.ReportPhaseOptions{})
		}

		log.Default.Debug(ctx, "Remotely validate resources")

		if err := plan.ValidateRemote(releaseName, releaseNamespace, instResInfos, opts.ForceAdoption); err != nil {
			return nil, fmt.Errorf("remotely validate resources: %w", err)
		}

		log.Default.Debug(ctx, "Build release infos")

		prevDeployedReleases, err := loadDeployedAndPendingReleases(ctx, history, []helmrel.Accessor{prevRelease, prevDeployedRelease}, previousReleaseOptions{})
		if err != nil {
			return nil, fmt.Errorf("load deployed and pending releases: %w", err)
		}

		relInfos, err = plan.BuildReleaseInfos(ctx, deployType, prevDeployedReleases, newRelease)
		if err != nil {
			return nil, fmt.Errorf("build release infos: %w", err)
		}

		log.Default.Debug(ctx, "Build install plan")

		installPlan, err = plan.BuildPlan(ctx, instResInfos, delResInfos, relInfos, releaseNamespace, plan.BuildPlanOptions{
			NoFinalTracking: opts.NoFinalTracking,
		})
		if err != nil {
			handleBuildPlanErr(ctx, installPlan, err, opts.InstallGraphPath, opts.TempDirPath, "release-install-graph.dot")

			return nil, fmt.Errorf("%w: install: %w", ErrBuildPlan, err)
		}
	}

	if opts.InstallGraphPath != "" {
		if err := savePlanAsDot(installPlan, opts.InstallGraphPath); err != nil {
			return nil, fmt.Errorf("save release install graph: %w", err)
		}
	}

	result, err := release.IsReleaseUpToDate(prevRelease, newRelease)
	if err != nil {
		return nil, fmt.Errorf("check if release is up to date: %w", err)
	}

	releaseIsUpToDate := result.UpToDate

	installPlanIsUseless := !plan.PlanTriggersRelease(installPlan)

	if phaseReporter != nil {
		phaseReporter.ReportPhase(ctx, progrep.PhaseKindExecuting, plan.ReportPhaseOptions{})
	}

	if releaseIsUpToDate && installPlanIsUseless {
		if opts.InstallReportPath != "" {
			if err := saveReport(opts.InstallReportPath, &ReleaseReportV3{
				APIVersion: "v3",
				Release:    releaseName,
				Namespace:  releaseNamespace,
				Revision:   newRelease.Version(),
				Status:     helmreleasestatus.Status("skipped"),
			}); err != nil {
				return nil, fmt.Errorf("save release install report: %w", err)
			}
		}

		if !opts.NoShowNotes {
			printNotes(ctx, newRelease.Notes())
		}

		if reporter != nil {
			reporter.StartPlan(installPlan, releaseNamespace, instResInfos, clientFactory.Mapper(), plan.StartPlanOptions{
				UntouchedResourcesOnly: true,
			})
			reporter.ReportCheckpoint(ctx)
		}

		log.Default.Info(ctx, color.Style{color.Bold, color.Green}.Render(fmt.Sprintf("Skipped release %q (namespace: %q): cluster resources already as desired", releaseName, releaseNamespace)))

		return newReleaseInstallResult(releaseName, releaseNamespace, prevRelease.Version(), helmreleasestatus.Status("skipped"), instResInfos), nil
	}

	taskStore := kdutil.NewConcurrent(statestore.NewTaskStore())
	logStore := kdutil.NewConcurrent(logstore.NewLogStore())

	// Set before the check: if the timeout wrapper has already given up, this check sees it.
	executingPlan.Store(true)

	if ctx.Err() != nil {
		return nil, fmt.Errorf("execute release install plan: %w", context.Cause(ctx))
	}

	trackingCtx, trackingCtxCancelFn := context.WithCancelCause(detachedCtx)
	defer trackingCtxCancelFn(fmt.Errorf("context canceled: action finished"))

	watchErrCh := make(chan error, 1)
	informerFactory := newInformerFactory(trackingCtx, watchErrCh, clientFactory.Dynamic())

	log.Default.Debug(ctx, "Start tracking")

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

	log.Default.Debug(ctx, "Execute release install plan")

	var executionHistory release.Historier = history
	if usePlan {
		live := []helmrel.Accessor{prevRelease, prevDeployedRelease}
		for _, op := range installPlan.Operations() {
			if create, ok := op.Config.(*plan.OperationConfigCreateRelease); ok && create.Release != nil {
				live = append(live, create.Release.Accessor)
			}
		}

		executionHistory = &savedPlanHistory{Historier: history, liveReleases: live}
	}

	executePlanErr := plan.ExecutePlan(ctx, releaseNamespace, installPlan, taskStore, logStore, informerFactory, executionHistory, clientFactory, plan.ExecutePlanOptions{
		LegacyProgressReporter:   reporter,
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

		runFailurePlanResult, nonCritErrs, critErrs := runFailurePlan(failureCtx, releaseNamespace, installPlan, instResInfos, relInfos, taskStore, logStore, informerFactory, executionHistory, clientFactory, runFailureInstallPlanOptions{
			LegacyProgressReporter: reporter,
			TrackingOptions:        opts.TrackingOptions,
			NetworkParallelism:     opts.NetworkParallelism,
		})

		criticalErrs.Add(critErrs)
		nonCriticalErrs.Add(nonCritErrs)

		if runFailurePlanResult != nil {
			completedResourceOps = append(completedResourceOps, runFailurePlanResult.CompletedResourceOps...)
			canceledResourceOps = append(canceledResourceOps, runFailurePlanResult.CanceledResourceOps...)
			failedResourceOps = append(failedResourceOps, runFailurePlanResult.FailedResourceOps...)
		}

		if opts.AutoRollback && prevDeployedRelease != nil {
			preloaded := []helmrel.Accessor{prevDeployedRelease, prevRelease}
			if !usePlan {
				previous := lo.FilterMap(relInfos, func(info *plan.ReleaseInfo, _ int) (helmrel.Accessor, bool) {
					if info.Release == nil {
						return nil, false
					}

					return info.Release.Accessor, info.Release.Accessor.Version() != newRevision
				})
				preloaded = append(preloaded, previous...)
			}

			runRollbackPlanResult, nonCritErrs, critErrs := runRollbackPlan(failureCtx, releaseName, releaseNamespace, newRelease, prevDeployedRelease, taskStore, logStore, informerFactory, history, clientFactory, runRollbackPlanOptions{
				ReleaseInstallRuntimeOptions: rollbackRuntimeOptions,
				TrackingOptions:              opts.TrackingOptions,
				LegacyPatches:                opts.LegacyPatches,
				NetworkParallelism:           opts.NetworkParallelism,
				RollbackGraphPath:            opts.RollbackGraphPath,
				preloaded:                    preloaded,
			})

			criticalErrs.Add(critErrs)
			nonCriticalErrs.Add(nonCritErrs)

			if runRollbackPlanResult != nil {
				completedResourceOps = append(completedResourceOps, runRollbackPlanResult.CompletedResourceOps...)
				canceledResourceOps = append(canceledResourceOps, runRollbackPlanResult.CanceledResourceOps...)
				failedResourceOps = append(failedResourceOps, runRollbackPlanResult.FailedResourceOps...)
			}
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
		Revision:            newRelease.Version(),
		Status:              lo.Ternary(executePlanErr == nil, helmreleasestatus.StatusDeployed, helmreleasestatus.StatusFailed),
		CompletedOperations: reportCompletedOps,
		CanceledOperations:  reportCanceledOps,
		FailedOperations:    reportFailedOps,
	}

	printReport(ctx, report)

	executingPlan.Store(false)

	if opts.InstallReportPath != "" {
		if err := saveReport(opts.InstallReportPath, report); err != nil {
			nonCriticalErrs.Add(fmt.Errorf("save release install report: %w", err))
		}
	}

	if !criticalErrs.HasErrors() && !opts.NoShowNotes {
		printNotes(ctx, newRelease.Notes())
	}

	if criticalErrs.HasErrors() {
		allErrs := &util.MultiError{}
		allErrs.Add(criticalErrs, nonCriticalErrs)

		return nil, fmt.Errorf("failed release %q (namespace: %q): %w", releaseName, releaseNamespace, allErrs)
	}

	installResult := newReleaseInstallResult(releaseName, releaseNamespace, newRelease.Version(), helmreleasestatus.StatusDeployed, instResInfos)

	if nonCriticalErrs.HasErrors() {
		return installResult, fmt.Errorf("succeeded release %q (namespace: %q), but non-critical errors encountered: %w", releaseName, releaseNamespace, nonCriticalErrs)
	}

	log.Default.Info(ctx, color.Style{color.Bold, color.Green}.Render(fmt.Sprintf("Succeeded release %q (namespace: %q)", releaseName, releaseNamespace)))

	return installResult, nil
}

func applyReleaseInstallOptionsDefaults(opts ReleaseInstallOptions, currentDir, homeDir string) (ReleaseInstallOptions, error) {
	var err error
	if opts.TempDirPath == "" {
		opts.TempDirPath, err = os.MkdirTemp("", "")
		if err != nil {
			return ReleaseInstallOptions{}, fmt.Errorf("create temp dir: %w", err)
		}
	}

	opts.KubeConnectionOptions.ApplyDefaults(homeDir)
	opts.ChartRepoConnectionOptions.ApplyDefaults()
	opts.ValuesOptions.ApplyDefaults()
	opts.SecretValuesOptions.ApplyDefaults(currentDir)
	opts.TrackingOptions.ApplyDefaults()

	if opts.Chart == "" {
		opts.Chart = currentDir
	}

	if opts.LegacyLogRegistryStreamOut == nil {
		opts.LegacyLogRegistryStreamOut = io.Discard
	}

	if opts.AutoRollback && opts.LegacyProgressReportCh != nil {
		return ReleaseInstallOptions{}, fmt.Errorf("auto rollback is not supported together with legacy progress reporting")
	}

	if opts.LegacyChartRenderResult != nil {
		if opts.LegacyChartRenderResult.installable == nil {
			return ReleaseInstallOptions{}, fmt.Errorf("chart render result can't be installed: it must be rendered with Remote and without LintMode")
		}

		if opts.PlanArtifactPath != "" || opts.LegacyPlanArtifact != nil {
			return ReleaseInstallOptions{}, fmt.Errorf("chart render result is not supported together with plan artifact")
		}
	}

	if opts.NetworkParallelism <= 0 {
		opts.NetworkParallelism = common.DefaultNetworkParallelism
	}

	if opts.ReleaseHistoryLimit <= 0 {
		opts.ReleaseHistoryLimit = common.DefaultReleaseHistoryLimit
	}

	switch opts.ReleaseStorageDriver {
	case common.ReleaseStorageDriverDefault:
		opts.ReleaseStorageDriver = common.ReleaseStorageDriverSecrets
	case common.ReleaseStorageDriverMemory:
		return ReleaseInstallOptions{}, fmt.Errorf("memory release storage driver is not supported")
	}

	if opts.RegistryCredentialsPath == "" {
		opts.RegistryCredentialsPath = filepath.Join(opts.DockerConfig, "config.json")
	}

	if opts.ChartProvenanceStrategy == "" {
		opts.ChartProvenanceStrategy = common.DefaultChartProvenanceStrategy
	}

	if opts.DefaultDeletePropagation == "" {
		opts.DefaultDeletePropagation = string(common.DefaultDeletePropagation)
	}

	return opts, nil
}

func createReleaseNamespace(ctx context.Context, clientFactory kube.ClientFactorier, releaseNamespace string) error {
	cmUnstruct := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "ConfigMap",
			"metadata": map[string]interface{}{
				"name":      common.LockConfigMapName,
				"namespace": releaseNamespace,
			},
		},
	}

	nsUnstruct := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "Namespace",
			"metadata": map[string]interface{}{
				"name": releaseNamespace,
			},
		},
	}

	cmResSpec := spec.NewResourceSpec(cmUnstruct, releaseNamespace, spec.ResourceSpecOptions{})
	nsResSpec := spec.NewResourceSpec(nsUnstruct, releaseNamespace, spec.ResourceSpecOptions{})

	_, cmApplyErr := clientFactory.KubeClient().Apply(ctx, cmResSpec, kube.KubeClientApplyOptions{
		DefaultNamespace: releaseNamespace,
		DryRun:           true,
	})
	if cmApplyErr == nil {
		return nil
	}

	if !errors.IsForbidden(cmApplyErr) && !errors.IsNotFound(cmApplyErr) {
		return fmt.Errorf("dry-run apply release synchronization configmap: %w", cmApplyErr)
	}

	if _, nsApplyErr := clientFactory.KubeClient().Apply(ctx, nsResSpec, kube.KubeClientApplyOptions{
		DefaultNamespace: releaseNamespace,
		DryRun:           true,
	}); nsApplyErr != nil {
		if errors.IsForbidden(nsApplyErr) || errors.IsNotFound(nsApplyErr) {
			allErr := &util.MultiError{}

			return fmt.Errorf("can't apply ConfigMap for locking, and can't apply release namespace (in case ConfigMap apply error caused by non-existent namespace): %w", allErr.Add(cmApplyErr, nsApplyErr))
		}

		return fmt.Errorf("dry-run apply release namespace: %w", nsApplyErr)
	}

	log.Default.Debug(ctx, "Ensure release namespace %q", releaseNamespace)

	if _, err := clientFactory.KubeClient().Create(ctx, nsResSpec, kube.KubeClientCreateOptions{}); err != nil {
		return fmt.Errorf("create release namespace: %w", err)
	}

	return nil
}

func newReleaseInstallResult(releaseName, releaseNamespace string, revision int, status helmreleasestatus.Status, instResInfos []*plan.InstallableResourceInfo) *ReleaseInstallResultV1 {
	// There is one InstallableResourceInfo per deploy stage, but each resource must be returned once.
	uniqResInfos := lo.UniqBy(instResInfos, func(info *plan.InstallableResourceInfo) string {
		return info.ID()
	})

	resSpecs := lo.Map(uniqResInfos, func(info *plan.InstallableResourceInfo, _ int) *spec.ResourceSpec {
		return info.LocalResource.ResourceSpec
	})

	sort.SliceStable(resSpecs, func(i, j int) bool {
		return spec.ResourceSpecSortHandler(resSpecs[i], resSpecs[j])
	})

	return &ReleaseInstallResultV1{
		APIVersion: "v1",
		Release: &ReleaseInstallResultRelease{
			Name:      releaseName,
			Namespace: releaseNamespace,
			Revision:  revision,
			Status:    status,
		},
		Resources: resSpecs,
	}
}

func runRollbackPlan(ctx context.Context, releaseName, releaseNamespace string, failedRelease, prevDeployedRelease helmrel.Accessor, taskStore *kdutil.Concurrent[*statestore.TaskStore], logStore *kdutil.Concurrent[*logstore.LogStore], informerFactory *kdutil.Concurrent[*informer.InformerFactory], history *release.History, clientFactory *kube.ClientFactory, opts runRollbackPlanOptions) (result *runRollbackPlanResult, nonCritErrs, critErrs *util.MultiError) {
	critErrs = &util.MultiError{}
	nonCritErrs = &util.MultiError{}

	log.Default.Debug(ctx, "Convert prev deployed release to resource specs")

	resSpecs, err := release.ReleaseToResourceSpecs(ctx, prevDeployedRelease, releaseNamespace)
	if err != nil {
		return nil, nonCritErrs, critErrs.Add(fmt.Errorf("convert previous deployed release to resource specs: %w", err))
	}

	log.Default.Debug(ctx, "Build transformed resource specs")

	transformedResSpecs, err := spec.BuildTransformedResourceSpecs(ctx, releaseNamespace, resSpecs, []spec.ResourceTransformer{
		spec.NewResourceListsTransformer(),
	})
	if err != nil {
		return nil, nonCritErrs, critErrs.Add(fmt.Errorf("build transformed resource specs: %w", err))
	}

	log.Default.Debug(ctx, "Build releasable resource specs")

	patchers := []spec.ResourcePatcher{
		spec.NewExtraMetadataPatcher(opts.ExtraAnnotations, opts.ExtraLabels),
		spec.NewSecretStringDataPatcher(),
	}

	if opts.LegacyHelmCompatibleTracking {
		patchers = append(patchers, spec.NewLegacyOnlyTrackJobsPatcher())
	}

	releasableResSpecs, err := spec.BuildPatchedResourceSpecs(ctx, releaseNamespace, transformedResSpecs, patchers)
	if err != nil {
		return nil, nonCritErrs, critErrs.Add(fmt.Errorf("build releasable resource specs: %w", err))
	}

	chartAccessor, err := helmchart.NewAccessor(prevDeployedRelease.Chart())
	if err != nil {
		return nil, nonCritErrs, critErrs.Add(fmt.Errorf("create chart accessor: %w", err))
	}

	newRelease, err := release.NewRelease(releaseName, releaseNamespace, failedRelease.Version()+1, common.DeployTypeRollback, releasableResSpecs, chartAccessor, prevDeployedRelease.Config(), release.ReleaseOptions{
		InfoAnnotations: opts.ReleaseInfoAnnotations,
		Labels:          opts.ReleaseLabels,
		Notes:           prevDeployedRelease.Notes(),
	})
	if err != nil {
		return nil, nonCritErrs, critErrs.Add(fmt.Errorf("construct new release: %w", err))
	}

	log.Default.Debug(ctx, "Convert failed release to resource specs")

	failedRelResSpecs, err := release.ReleaseToResourceSpecs(ctx, failedRelease, releaseNamespace)
	if err != nil {
		return nil, nonCritErrs, critErrs.Add(fmt.Errorf("convert previous release to resource specs: %w", err))
	}

	log.Default.Debug(ctx, "Convert new release to resource specs")

	newRelResSpecs, err := release.ReleaseToResourceSpecs(ctx, newRelease, releaseNamespace)
	if err != nil {
		return nil, nonCritErrs, critErrs.Add(fmt.Errorf("convert new release to resource specs: %w", err))
	}

	log.Default.Debug(ctx, "Build resources")

	instResources, delResources, err := resource.BuildResources(ctx, common.DeployTypeRollback, releaseNamespace, failedRelResSpecs, newRelResSpecs, []spec.ResourcePatcher{
		spec.NewReleaseMetadataPatcher(releaseName, releaseNamespace),
		spec.NewExtraMetadataPatcher(opts.ExtraRuntimeAnnotations, opts.ExtraRuntimeLabels),
	}, resource.BuildResourcesOptions{
		DefaultDeletePropagation: metav1.DeletionPropagation(opts.DefaultDeletePropagation),
		NoPodLogs:                opts.NoPodLogs,
	})
	if err != nil {
		return nil, nonCritErrs, critErrs.Add(fmt.Errorf("build resources: %w", err))
	}

	log.Default.Debug(ctx, "Locally validate resources")

	if err := resource.ValidateLocal(ctx, releaseNamespace, instResources, opts.ResourceValidationOptions); err != nil {
		return nil, nonCritErrs, critErrs.Add(fmt.Errorf("locally validate resources: %w", err))
	}

	log.Default.Debug(ctx, "Build resource infos")

	lastDeployedOrLastRelResSpecs, err := release.ReleaseToResourceSpecs(ctx, prevDeployedRelease, releaseNamespace)
	if err != nil {
		return nil, nonCritErrs, critErrs.Add(fmt.Errorf("convert last deployed or last release to resource specs: %w", err))
	}

	patches, err := resolveDiffPatches(chartAccessor, opts.DefaultPatchesDisable, opts.PatchesFiles, opts.LegacyPatches)
	if err != nil {
		return nil, nonCritErrs, critErrs.Add(fmt.Errorf("resolve patches: %w", err))
	}

	instResInfos, delResInfos, err := plan.BuildResourceInfos(ctx, common.DeployTypeRollback, releaseName, releaseNamespace, instResources, delResources, true, clientFactory, plan.BuildResourceInfosOptions{
		DiffPatches:                        patches.Diff,
		NetworkParallelism:                 opts.NetworkParallelism,
		NoRemoveManualChanges:              opts.NoRemoveManualChanges,
		LastDeployedOrLastRelResourceSpecs: lastDeployedOrLastRelResSpecs,
		ExtraRuntimeAnnotations:            opts.ExtraRuntimeAnnotations,
		ExtraRuntimeLabels:                 opts.ExtraRuntimeLabels,
	})
	if err != nil {
		return nil, nonCritErrs, critErrs.Add(fmt.Errorf("build resource infos: %w", err))
	}

	log.Default.Debug(ctx, "Remotely validate resources")

	if err := plan.ValidateRemote(releaseName, releaseNamespace, instResInfos, opts.ForceAdoption); err != nil {
		return nil, nonCritErrs, critErrs.Add(fmt.Errorf("remotely validate resources: %w", err))
	}

	log.Default.Debug(ctx, "Build release infos")

	prevDeployedReleases, err := loadDeployedAndPendingReleases(ctx, history, opts.preloaded, previousReleaseOptions{skipPruned: true})
	if err != nil {
		return nil, nonCritErrs, critErrs.Add(fmt.Errorf("load deployed and pending releases: %w", err))
	}

	relInfos, err := plan.BuildReleaseInfos(ctx, common.DeployTypeRollback, prevDeployedReleases, newRelease)
	if err != nil {
		return nil, nonCritErrs, critErrs.Add(fmt.Errorf("build release infos: %w", err))
	}

	log.Default.Debug(ctx, "Build rollback plan")

	rollbackPlan, err := plan.BuildPlan(ctx, instResInfos, delResInfos, relInfos, releaseNamespace, plan.BuildPlanOptions{
		NoFinalTracking: opts.NoFinalTracking,
	})
	if err != nil {
		return nil, nonCritErrs, critErrs.Add(fmt.Errorf("%w: rollback: %w", ErrBuildPlan, err))
	}

	if opts.RollbackGraphPath != "" {
		if err := savePlanAsDot(rollbackPlan, opts.RollbackGraphPath); err != nil {
			return nil, nonCritErrs, critErrs.Add(fmt.Errorf("save rollback graph: %w", err))
		}
	}

	releaseUpToDateResult, err := release.IsReleaseUpToDate(failedRelease, newRelease)
	if err != nil {
		return nil, nonCritErrs, critErrs.Add(fmt.Errorf("check if release is up to date: %w", err))
	}

	releaseIsUpToDate := releaseUpToDateResult.UpToDate

	planIsUseless := !plan.PlanTriggersRelease(rollbackPlan)

	if releaseIsUpToDate && planIsUseless {
		log.Default.Info(ctx, color.Style{color.Bold, color.Green}.Render("Skipped rollback release")+" %q (namespace: %q): cluster resources already as desired", releaseName, releaseNamespace)

		return &runRollbackPlanResult{}, nonCritErrs, critErrs
	}

	log.Default.Debug(ctx, "Execute rollback plan")

	executePlanErr := plan.ExecutePlan(ctx, releaseNamespace, rollbackPlan, taskStore, logStore, informerFactory, history, clientFactory, plan.ExecutePlanOptions{
		TrackingOptions:          opts.TrackingOptions,
		NetworkParallelism:       opts.NetworkParallelism,
		InstallableResourceInfos: instResInfos,
	})
	if executePlanErr != nil {
		critErrs.Add(fmt.Errorf("execute rollback plan: %w", executePlanErr))
	}

	resourceOps := lo.Filter(rollbackPlan.Operations(), func(op *plan.Operation, _ int) bool {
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
		runFailurePlanResult, nonCrErrs, crErrs := runFailurePlan(ctx, releaseNamespace, rollbackPlan, instResInfos, relInfos, taskStore, logStore, informerFactory, history, clientFactory, runFailureInstallPlanOptions{
			TrackingOptions:    opts.TrackingOptions,
			NetworkParallelism: opts.NetworkParallelism,
		})

		critErrs.Add(crErrs)
		nonCritErrs.Add(nonCrErrs)

		if runFailurePlanResult != nil {
			completedResourceOps = append(completedResourceOps, runFailurePlanResult.CompletedResourceOps...)
			canceledResourceOps = append(canceledResourceOps, runFailurePlanResult.CanceledResourceOps...)
			failedResourceOps = append(failedResourceOps, runFailurePlanResult.FailedResourceOps...)
		}
	}

	return &runRollbackPlanResult{
		CanceledResourceOps:  canceledResourceOps,
		CompletedResourceOps: completedResourceOps,
		FailedResourceOps:    failedResourceOps,
	}, nonCritErrs, critErrs
}
