package action

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/gookit/color"
	"github.com/pkg/errors"
	"github.com/samber/lo"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/werf/nelm/v2/pkg/chart"
	"github.com/werf/nelm/v2/pkg/common"
	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/kube"
	"github.com/werf/nelm/v2/pkg/log"
	"github.com/werf/nelm/v2/pkg/plan"
	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource"
	"github.com/werf/nelm/v2/pkg/resource/spec"
	"github.com/werf/nelm/v2/pkg/util"
	"github.com/werf/nelm/v2/pkg/werfdata"
)

const DefaultReleasePlanInstallLogLevel = log.InfoLevel

var (
	ErrChangesPlanned         = errors.New("changes planned")
	ErrResourceChangesPlanned = errors.New("resource changes planned")
	ErrReleaseInstallPlanned  = errors.New("no resource changes planned, but still must install release")
)

type ReleasePlanInstallOptions struct {
	common.ChartRepoConnectionOptions
	common.KubeConnectionOptions
	common.ReleaseInstallRuntimeOptions
	common.ResourceDiffOptions
	common.SecretValuesOptions
	common.ValuesOptions

	// Chart specifies the chart to plan installation for. Can be a local directory path, chart archive,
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
	// ChartVersion specifies the version of the chart to plan for (e.g., "1.2.3").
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
	// ErrorIfChangesPlanned, when true, returns ErrChangesPlanned if any changes are detected.
	// Used with --exit-code flag to return exit code 2 if changes are planned, 0 if no changes, 1 on error.
	ErrorIfChangesPlanned bool
	// IgnoreBundleJS, when true, ignores the existing bundle.js and rebuilds it from TypeScript sources,
	// installing their dependencies with the package manager of the chart if they are not installed.
	IgnoreBundleJS bool
	// InstallGraphPath, if specified, saves the Graphviz representation of the install plan to this file path.
	// Useful for debugging and visualizing the dependency graph of resource operations.
	InstallGraphPath string
	// LegacyChartType specifies the chart type for legacy compatibility.
	// Used internally for backward compatibility with werf integration.
	LegacyChartType common.LegacyChartType
	// LegacyExtraValues provides additional values programmatically.
	// Used internally for backward compatibility with werf integration.
	LegacyExtraValues map[string]interface{}
	// LegacyHelmCompatibleTracking enables Helm-compatible tracking behavior: only Jobs-hooks are tracked.
	LegacyHelmCompatibleTracking bool
	// LegacyLogRegistryStreamOut is the output writer for Helm registry client logs.
	// Defaults to io.Discard if not set. Used for debugging registry operations.
	LegacyLogRegistryStreamOut io.Writer
	// LegacyPatches are patch rules supplied programmatically, applied after
	// chart-shipped and PatchesFiles rules. Rules are UNSCOPED: use Match.Charts to
	// constrain a rule to a (sub)chart, which matches chart path segments and so does not
	// reach nested sub-subcharts unless they are listed too.
	// Unlike PatchesFiles, these are not stored in the plan artifact, but what gets
	// applied is fixed here: rules passed to ReleaseInstall alongside the artifact only
	// feed the diff patches of the auto-rollback plan.
	LegacyPatches spec.Patches
	// NetworkParallelism limits the number of concurrent network-related operations (API calls, resource fetches).
	// Defaults to DefaultNetworkParallelism if not set or <= 0.
	NetworkParallelism int
	// NoFinalTracking, when true, disables final tracking operations in the plan that have no
	// create/update/delete resource operations after them. This speeds up plan generation.
	NoFinalTracking bool
	// NodeBinaryPath, if specified, uses this path as the Node.js binary instead of the one in PATH.
	NodeBinaryPath string
	// PlanArtifactPath, if specified, saves the install plan artifact to this file path.
	PlanArtifactPath string
	// RegistryCredentialsPath is the path to Docker config.json file with registry credentials.
	// Defaults to DockerConfig/config.json if not set.
	// Used for authenticating to OCI registries when pulling charts.
	RegistryCredentialsPath string
	// SkipPlanArtifact omits the returned artifact when no artifact file is requested.
	SkipPlanArtifact bool
	// TempDirPath is the directory for temporary files during the operation.
	// A temporary directory is created automatically if not specified.
	TempDirPath string
	// TemplatesAllowDNS, when true, enables DNS lookups in chart templates using template functions.
	// WARNING: This can make template rendering non-deterministic and slower.
	TemplatesAllowDNS bool
	// Timeout is the maximum duration for the entire plan operation.
	// If 0, no timeout is applied and the operation runs until completion or error.
	Timeout time.Duration
}

// Plans the next release installation without applying changes to the cluster.
func ReleasePlanInstall(ctx context.Context, releaseName, releaseNamespace string, opts ReleasePlanInstallOptions) (*PlanArtifact, error) {
	ctx, ctxCancelFn := context.WithCancelCause(ctx)

	if opts.Timeout == 0 {
		return releasePlanInstall(ctx, ctxCancelFn, releaseName, releaseNamespace, opts)
	}

	ctx, _ = context.WithTimeoutCause(ctx, opts.Timeout, fmt.Errorf("context timed out: action timed out after %s", opts.Timeout.String()))
	defer ctxCancelFn(fmt.Errorf("context canceled: action finished"))

	type actionResult struct {
		artifact *PlanArtifact // Replace with your actual type
		err      error
	}

	actionCh := make(chan actionResult, 1)
	go func() {
		planArtifact, err := releasePlanInstall(ctx, ctxCancelFn, releaseName, releaseNamespace, opts)
		actionCh <- actionResult{artifact: planArtifact, err: err}
	}()

	for {
		select {
		case res := <-actionCh:
			return res.artifact, res.err
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		}
	}
}

func releasePlanInstall(ctx context.Context, ctxCancelFn context.CancelCauseFunc, releaseName, releaseNamespace string, opts ReleasePlanInstallOptions) (*PlanArtifact, error) {
	currentDir, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("get current working directory: %w", err)
	}

	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("get home directory: %w", err)
	}

	opts, err = applyReleasePlanInstallOptionsDefaults(opts, currentDir, homeDir)
	if err != nil {
		return nil, fmt.Errorf("build release plan install options: %w", err)
	}

	defer setEnvUntilRestore("WERF_SECRET_KEY", opts.SecretKey)()

	helmRegistryClient, err := newChartRegistryClient(ctx, opts.Chart, opts.ChartRepoConnectionOptions, opts.RegistryCredentialsPath, opts.LegacyLogRegistryStreamOut)
	if err != nil {
		return nil, fmt.Errorf("construct registry client: %w", err)
	}

	if releaseName == "" || releaseNamespace == "" {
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
		SQLConnection: opts.ReleaseStorageSQLConnection,
	})
	if err != nil {
		return nil, fmt.Errorf("construct release storage: %w", err)
	}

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

	log.Default.Info(ctx, color.Style{color.Bold, color.Green}.Render("Planning release install")+" %q (namespace: %q)", releaseName, releaseNamespace)

	log.Default.Debug(ctx, "Build release history")

	history, err := release.BuildHistory(ctx, releaseName, releaseStorage, release.BuildHistoryOptions{})
	if err != nil {
		return nil, fmt.Errorf("build release history: %w", err)
	}

	needArtifact := !opts.SkipPlanArtifact || opts.PlanArtifactPath != ""

	prevRelease, prevDeployedRelease, err := selectLastReleases(ctx, history)
	if err != nil {
		return nil, fmt.Errorf("select last releases: %w", err)
	}

	revisions, err := history.Revisions(ctx)
	if err != nil {
		return nil, fmt.Errorf("get release revisions: %w", err)
	}

	newRevision, deployType := resolveDeployState(revisions)
	prevReleaseFailed := prevRelease != nil && prevRelease.Status() == helmreleasestatus.StatusFailed

	log.Default.Debug(ctx, "Render chart")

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
		TemplatesAllowDNS:               opts.TemplatesAllowDNS,
		TempDirPath:                     opts.TempDirPath,
		IgnoreBundleJS:                  opts.IgnoreBundleJS,
		NodeBinaryPath:                  opts.NodeBinaryPath,
	})
	if err != nil {
		return nil, fmt.Errorf("render chart: %w", err)
	}

	rollbackRuntimeOptions := opts.ReleaseInstallRuntimeOptions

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

	releasableResSpecs, err := spec.BuildPatchedResourceSpecs(ctx, releaseNamespace, renderPatchedResSpecs, patchers)
	if err != nil {
		return nil, fmt.Errorf("build releasable resource specs: %w", err)
	}

	newRelease, err := release.NewRelease(releaseName, releaseNamespace, newRevision, deployType, releasableResSpecs, renderChartResult.Chart, renderChartResult.ReleaseConfig, release.ReleaseOptions{
		InfoAnnotations: opts.ReleaseInfoAnnotations,
		Labels:          opts.ReleaseLabels,
		Notes:           renderChartResult.Notes,
	})
	if err != nil {
		return nil, fmt.Errorf("construct new release: %w", err)
	}

	log.Default.Debug(ctx, "Convert previous release to resource specs")

	var prevRelResSpecs []*spec.ResourceSpec
	if prevRelease != nil {
		prevRelResSpecs, err = release.LazyReleaseToResourceSpecs(ctx, prevRelease, releaseNamespace)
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
	})
	if err != nil {
		return nil, fmt.Errorf("build resources: %w", err)
	}

	log.Default.Debug(ctx, "Locally validate resources")

	if err := resource.ValidateLocal(ctx, releaseNamespace, instResources, opts.ResourceValidationOptions); err != nil {
		return nil, fmt.Errorf("locally validate resources: %w", err)
	}

	log.Default.Debug(ctx, "Build resource infos")

	lastDeployedOrLastRelease := lo.Ternary(prevDeployedRelease != nil, prevDeployedRelease, prevRelease)

	var lastDeployedOrLastRelResSpecs []*spec.ResourceSpec
	if lastDeployedOrLastRelease != nil {
		lastDeployedOrLastRelResSpecs, err = release.LazyReleaseToResourceSpecs(ctx, lastDeployedOrLastRelease, releaseNamespace)
		if err != nil {
			return nil, fmt.Errorf("convert last deployed or last release to resource specs: %w", err)
		}
	}

	instResInfos, delResInfos, err := plan.BuildResourceInfos(ctx, deployType, releaseName, releaseNamespace, instResources, delResources, prevReleaseFailed, clientFactory, plan.BuildResourceInfosOptions{
		DiffPatches:                        patches.Diff,
		NetworkParallelism:                 opts.NetworkParallelism,
		NoRemoveManualChanges:              opts.NoRemoveManualChanges,
		LastDeployedOrLastRelResourceSpecs: lastDeployedOrLastRelResSpecs,
		ExtraRuntimeAnnotations:            opts.ExtraRuntimeAnnotations,
		ExtraRuntimeLabels:                 opts.ExtraRuntimeLabels,
	})
	if err != nil {
		return nil, fmt.Errorf("build resource infos: %w", err)
	}

	log.Default.Debug(ctx, "Remotely validate resources")

	if err := plan.ValidateRemote(releaseName, releaseNamespace, instResInfos, opts.ForceAdoption); err != nil {
		return nil, fmt.Errorf("remotely validate resources: %w", err)
	}

	log.Default.Debug(ctx, "Build release infos")

	prevDeployedReleases, err := loadDeployedAndPendingReleases(ctx, history, []*release.LazyRelease{prevRelease, prevDeployedRelease}, previousReleaseOptions{})
	if err != nil {
		return nil, fmt.Errorf("load deployed and pending releases: %w", err)
	}

	newLazyRelease := release.NewLazyRelease(newRelease)

	relInfos, err := plan.BuildReleaseInfos(ctx, deployType, prevDeployedReleases, newLazyRelease)
	if err != nil {
		return nil, fmt.Errorf("build release infos: %w", err)
	}

	log.Default.Debug(ctx, "Build install plan")

	installPlan, err := plan.BuildPlan(ctx, instResInfos, delResInfos, relInfos, releaseNamespace, plan.BuildPlanOptions{
		NoFinalTracking: opts.NoFinalTracking,
	})
	if err != nil {
		handleBuildPlanErr(ctx, installPlan, err, opts.InstallGraphPath, opts.TempDirPath, "release-install-graph.dot")

		return nil, fmt.Errorf("%w: install: %w", ErrBuildPlan, err)
	}

	if opts.InstallGraphPath != "" {
		if err := savePlanAsDot(installPlan, opts.InstallGraphPath); err != nil {
			return nil, fmt.Errorf("save release install graph: %w", err)
		}
	}

	result, err := release.IsReleaseUpToDate(ctx, prevRelease, newRelease)
	if err != nil {
		return nil, fmt.Errorf("check if release is up to date: %w", err)
	}

	releaseIsUpToDate := result.UpToDate

	installPlanIsUseless := !plan.PlanTriggersRelease(installPlan)

	installPlanIsEmpty := lo.NoneBy(installPlan.Operations(), func(op *plan.Operation) bool {
		switch op.Category {
		case plan.OperationCategoryResource, plan.OperationCategoryTrack:
			return true
		default:
			return false
		}
	})

	log.Default.Debug(ctx, "Calculate planned changes")

	changes, err := plan.CalculatePlannedChanges(ctx, instResInfos, delResInfos, plan.CalculatePlannedChangesOptions{
		PlanDisplayPatches: patches.PlanDisplay,
	})
	if err != nil {
		return nil, fmt.Errorf("calculate planned changes: %w", err)
	}

	if releaseIsUpToDate && installPlanIsUseless {
		// Only changes of resources that don't trigger releases can be left, and they won't be applied.
		changes = nil

		log.Default.Info(ctx, color.Style{color.Bold, color.Green}.Render(fmt.Sprintf("No changes planned for release %q (namespace: %q)", releaseName, releaseNamespace)))
	} else if installPlanIsEmpty || len(changes) == 0 {
		log.Default.Info(ctx, color.Style{color.Bold, color.Yellow}.Render(releaseMustInstallMessage(releaseName, releaseNamespace, result.Reason)))
	}

	if needArtifact {
		// The artifact stores whole releases. Each release of the plan shares its body with one of
		// the release infos, so a revision is read once.
		for _, info := range relInfos {
			if err := info.Release.Load(ctx, release.LoadRevisionOptions{Archive: true, Resources: true}); err != nil {
				return nil, fmt.Errorf("load release revision %d for plan artifact: %w", info.Release.Version(), err)
			}
		}
	}

	planArtifact := &PlanArtifact{
		APIVersion: PlanArtifactSchemeVersion,
		Data: &PlanArtifactData{
			Options:                  opts.ReleaseInstallRuntimeOptions,
			RollbackOptions:          &rollbackRuntimeOptions,
			Release:                  newLazyRelease,
			Plan:                     installPlan,
			Changes:                  changes,
			InstallableResourceInfos: instResInfos,
			ReleaseInfos:             relInfos,
		},
		DeployType: deployType,
		Release: PlanArtifactRelease{
			Name:      releaseName,
			Namespace: releaseNamespace,
			Revision:  newRelease.Version(),
		},
		Timestamp: time.Now().UTC(),
	}

	if err := logPlannedChanges(ctx, planArtifact, opts.ResourceDiffOptions); err != nil {
		return nil, fmt.Errorf("log planned changes: %w", err)
	}

	if opts.PlanArtifactPath != "" {
		if err := WritePlanArtifact(ctx, planArtifact, opts.PlanArtifactPath, opts.SecretKey, opts.SecretWorkDir); err != nil {
			return nil, fmt.Errorf("save install plan to %q: %w", opts.PlanArtifactPath, err)
		}
	}

	if !needArtifact {
		planArtifact = nil
	}

	if opts.ErrorIfChangesPlanned {
		if releaseIsUpToDate && installPlanIsUseless {
			return planArtifact, nil
		} else if installPlanIsEmpty || len(changes) == 0 {
			return planArtifact, ErrReleaseInstallPlanned
		}

		return planArtifact, ErrResourceChangesPlanned
	}

	return planArtifact, nil
}

func logPlannedChanges(ctx context.Context, planArtifact *PlanArtifact, opts common.ResourceDiffOptions) error {
	if len(planArtifact.Data.Changes) == 0 {
		return nil
	}

	log.Default.Info(ctx, "")

	var otherChanges []string

	for _, change := range planArtifact.Data.Changes {
		uDiff, err := change.UDiff(opts)
		if err != nil {
			return fmt.Errorf("calculate diff for resource %s: %w", change.ResourceMeta.IDHuman(), err)
		}

		if change.Reason == "" && (uDiff == plan.HiddenInsignificantChanges || uDiff == plan.HiddenVerboseCRDChanges) {
			otherChanges = append(otherChanges, fmt.Sprintf("%s (%s)", buildDiffHeader(change), strings.Trim(uDiff, "<>")))
			continue
		}

		if err := log.Default.InfoBlockErr(ctx, log.BlockOptions{
			BlockTitle: buildDiffHeader(change),
		}, func() error {
			log.Default.Info(ctx, "%s", uDiff)

			if change.Reason != "" {
				log.Default.Info(ctx, "<%s reason: %s>", change.Type, change.Reason)
			}

			return nil
		}); err != nil {
			return fmt.Errorf("log changes: %w", err)
		}
	}

	if len(otherChanges) > 0 {
		log.Default.Info(ctx, color.Bold.Render("Other changes")+":")

		for _, line := range otherChanges {
			log.Default.Info(ctx, "- %s", line)
		}

		log.Default.Info(ctx, "")
	}

	log.Default.Info(ctx, color.Bold.Render("Planned changes summary")+" for release %q (namespace: %q):", planArtifact.Release.Name, planArtifact.Release.Namespace)

	for _, changeType := range []string{"create", "recreate", "update", "blind apply", "delete"} {
		logSummaryLine(ctx, planArtifact.Data.Changes, changeType)
	}

	log.Default.Info(ctx, "")

	return nil
}

func applyReleasePlanInstallOptionsDefaults(opts ReleasePlanInstallOptions, currentDir, homeDir string) (ReleasePlanInstallOptions, error) {
	var err error
	if opts.TempDirPath == "" {
		opts.TempDirPath, err = os.MkdirTemp("", "")
		if err != nil {
			return ReleasePlanInstallOptions{}, fmt.Errorf("create temp dir: %w", err)
		}
	}

	opts.KubeConnectionOptions.ApplyDefaults(homeDir)
	opts.ChartRepoConnectionOptions.ApplyDefaults()
	opts.ValuesOptions.ApplyDefaults()
	opts.ResourceDiffOptions.ApplyDefaults()
	opts.SecretValuesOptions.ApplyDefaults(currentDir)

	if opts.Chart == "" {
		opts.Chart = currentDir
	}

	if opts.LegacyLogRegistryStreamOut == nil {
		opts.LegacyLogRegistryStreamOut = io.Discard
	}

	if opts.NetworkParallelism <= 0 {
		opts.NetworkParallelism = common.DefaultNetworkParallelism
	}

	switch opts.ReleaseStorageDriver {
	case common.ReleaseStorageDriverDefault:
		opts.ReleaseStorageDriver = common.ReleaseStorageDriverSecrets
	case common.ReleaseStorageDriverMemory:
		return ReleasePlanInstallOptions{}, fmt.Errorf("memory release storage driver is not supported")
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

func buildDiffHeader(change *plan.ResourceChange) string {
	header := change.TypeStyle.Render(util.Capitalize(change.Type))
	header += " " + color.Style{color.Bold}.Render(change.ResourceMeta.IDHuman())

	var headerOps []string
	for _, op := range change.ExtraOperations {
		headerOps = append(headerOps, color.Style{color.Bold}.Render(op))
	}

	if len(headerOps) > 0 {
		header += ", then " + strings.Join(headerOps, ", ")
	}

	return header
}

func logSummaryLine(ctx context.Context, changes []*plan.ResourceChange, changeType string) {
	filteredChanges := lo.Filter(changes, func(change *plan.ResourceChange, _ int) bool {
		return change.Type == changeType
	})

	if len(filteredChanges) > 0 {
		log.Default.Info(ctx, "- %s: %d resources", filteredChanges[0].TypeStyle.Render(changeType), len(filteredChanges))
	}
}

func releaseMustInstallMessage(releaseName, releaseNamespace string, reason release.ReleaseOutdatedReason) string {
	msg := fmt.Sprintf("No resource changes planned, but still must install release %q (namespace: %q)", releaseName, releaseNamespace)
	if reason != release.ReleaseOutdatedReasonNone {
		msg += " because " + string(reason)
	}

	return msg
}
