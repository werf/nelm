package action

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/gookit/color"

	"github.com/werf/nelm/v2/pkg/common"
	helmchart "github.com/werf/nelm/v2/pkg/helm/pkg/chart"
	chartcommonutil "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common/util"
	"github.com/werf/nelm/v2/pkg/helm/pkg/chart/loader"
	helmrelease "github.com/werf/nelm/v2/pkg/helm/pkg/release"
	helmreleasestatus "github.com/werf/nelm/v2/pkg/helm/pkg/release/common"
	"github.com/werf/nelm/v2/pkg/kube"
	"github.com/werf/nelm/v2/pkg/log"
	"github.com/werf/nelm/v2/pkg/release"
	"github.com/werf/nelm/v2/pkg/resource/spec"
)

const (
	DefaultReleaseGetLogLevel     = log.ErrorLevel
	DefaultReleaseGetOutputFormat = common.OutputFormatYAML
)

type ReleaseGetOptions struct {
	common.KubeConnectionOptions

	// NetworkParallelism limits the number of concurrent network-related operations (API calls, resource fetches).
	// Defaults to DefaultNetworkParallelism if not set or <= 0.
	NetworkParallelism int
	// OutputFormat specifies the output format for the release information.
	// Valid values: "yaml" (default), "json", "table".
	// Defaults to DefaultReleaseGetOutputFormat (yaml) if not specified.
	OutputFormat string
	// OutputNoPrint, when true, suppresses printing the output and only returns the result data structure.
	// Useful when calling this programmatically.
	OutputNoPrint bool
	// PrintValues, when true, includes the computed values used to render the release in the output.
	// These are the merged values from all sources (values.yaml, --set flags, etc.).
	PrintValues bool
	// ReleaseStorageDriver specifies how release metadata is stored in Kubernetes.
	// Valid values: "secret" (default), "configmap", "sql".
	// Defaults to "secret" if not specified or set to "default".
	ReleaseStorageDriver string
	// ReleaseStorageSQLConnection is the SQL connection string when using SQL storage driver.
	// Only used when ReleaseStorageDriver is "sql".
	ReleaseStorageSQLConnection string
	// Revision specifies which release revision to retrieve.
	// If 0, retrieves the latest deployed revision.
	Revision int
	// SkipValues omits value loading and computation; library calls compute values by default.
	SkipValues bool
	// TempDirPath is the directory for temporary files during the operation.
	// A temporary directory is created automatically if not specified.
	TempDirPath string
}

type ReleaseGetResultV3 struct {
	APIVersion    string                   `json:"apiVersion"`
	Release       *ReleaseGetResultRelease `json:"release"`
	Chart         *ReleaseGetResultChart   `json:"chart"`
	Notes         string                   `json:"notes,omitempty"`
	Values        map[string]interface{}   `json:"values,omitempty"`
	ResourceSpecs []*spec.ResourceSpec     `json:"resourceSpecs,omitempty"`
}

type ReleaseGetResultRelease struct {
	Name        string                      `json:"name"`
	Namespace   string                      `json:"namespace"`
	Revision    int                         `json:"revision"`
	Status      helmreleasestatus.Status    `json:"status"`
	DeployedAt  *ReleaseGetResultDeployedAt `json:"deployedAt"`
	Annotations map[string]string           `json:"annotations"`
	Labels      map[string]string           `json:"labels"`
}

type ReleaseGetResultDeployedAt struct {
	Human string `json:"human"`
	Unix  int    `json:"unix"`
}

type ReleaseGetResultChart struct {
	Name       string `json:"name"`
	Version    string `json:"version"`
	AppVersion string `json:"appVersion"`
}

// Retrieves detailed information about the Helm release from the cluster.
func ReleaseGet(ctx context.Context, releaseName, releaseNamespace string, opts ReleaseGetOptions) (*ReleaseGetResultV3, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("get home directory: %w", err)
	}

	opts, err = applyReleaseGetOptionsDefaults(opts, homeDir)
	if err != nil {
		return nil, fmt.Errorf("build release get options: %w", err)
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

	loader.NoChartLockWarning = ""

	log.Default.Debug(ctx, "Get release")

	var (
		relAccessor helmrelease.Accessor
		projection  *release.RevisionData
	)
	if opts.SkipValues {
		revision := release.Revision{Name: releaseName, Namespace: releaseNamespace, Version: opts.Revision}
		if revision.Version == 0 {
			revisions, listErr := releaseStorage.Revisions(ctx, releaseName)
			if listErr != nil {
				return nil, fmt.Errorf("list release revisions: %w", listErr)
			}

			if len(revisions) == 0 {
				err = release.ErrReleaseNotFound
			} else {
				revision = revisions[len(revisions)-1]
			}
		}

		if err == nil {
			projection, err = releaseStorage.LoadRevisionData(ctx, revision, release.LoadRevisionDataOptions{Resources: true})
		}
	} else {
		relAccessor, err = releaseStorage.GetRelease(ctx, releaseName, opts.Revision)
	}

	if err != nil {
		if errors.Is(err, release.ErrReleaseUndecodable) {
			return nil, fmt.Errorf("%w; remove its storage object by hand to make the release readable again", err)
		}

		if !errors.Is(err, release.ErrReleaseNotFound) {
			return nil, fmt.Errorf("get release: %w", err)
		}

		if opts.Revision != 0 {
			_, existsErr := releaseStorage.GetRelease(ctx, releaseName, 0)
			if existsErr == nil {
				return nil, &ReleaseRevisionNotFoundError{
					ReleaseName:      releaseName,
					ReleaseNamespace: releaseNamespace,
					Revision:         opts.Revision,
				}
			}

			if !errors.Is(existsErr, release.ErrReleaseNotFound) {
				return nil, fmt.Errorf("check release existence: %w", existsErr)
			}
		}

		return nil, &ReleaseNotFoundError{
			ReleaseName:      releaseName,
			ReleaseNamespace: releaseNamespace,
		}
	}

	var result *ReleaseGetResultV3
	if projection != nil {
		result, err = buildReleaseGetProjectionResult(ctx, projection, releaseNamespace)
	} else {
		result, err = buildReleaseGetResult(ctx, relAccessor, releaseNamespace)
	}

	if err != nil {
		return nil, err
	}

	if opts.OutputNoPrint {
		return result, nil
	}

	var resultMessage string

	savedValues := result.Values
	if !opts.PrintValues {
		result.Values = nil
	}

	switch opts.OutputFormat {
	case common.OutputFormatJSON:
		b, err := json.MarshalIndent(result, "", strings.Repeat(" ", 2))
		if err != nil {
			return nil, fmt.Errorf("marshal result to json: %w", err)
		}

		resultMessage = string(b)
	case common.OutputFormatYAML:
		b, err := yaml.MarshalContext(ctx, result, yaml.UseLiteralStyleIfMultiline(true))
		if err != nil {
			return nil, fmt.Errorf("marshal result to yaml: %w", err)
		}

		resultMessage = string(b)
	default:
		return nil, fmt.Errorf("unknown output format %q", opts.OutputFormat)
	}

	if !opts.PrintValues {
		result.Values = savedValues
	}

	var colorLevel color.Level
	if color.Enable {
		colorLevel = color.TermColorLevel()
	}

	if err := writeWithSyntaxHighlight(os.Stdout, resultMessage, opts.OutputFormat, colorLevel); err != nil {
		return nil, fmt.Errorf("write result to output: %w", err)
	}

	return result, nil
}

func applyReleaseGetOptionsDefaults(opts ReleaseGetOptions, homeDir string) (ReleaseGetOptions, error) {
	var err error
	if opts.TempDirPath == "" {
		opts.TempDirPath, err = os.MkdirTemp("", "")
		if err != nil {
			return ReleaseGetOptions{}, fmt.Errorf("create temp dir: %w", err)
		}
	}

	opts.KubeConnectionOptions.ApplyDefaults(homeDir)

	if opts.NetworkParallelism <= 0 {
		opts.NetworkParallelism = common.DefaultNetworkParallelism
	}

	if opts.ReleaseStorageDriver == common.ReleaseStorageDriverDefault {
		opts.ReleaseStorageDriver = common.ReleaseStorageDriverSecrets
	}

	if opts.OutputFormat == "" {
		opts.OutputFormat = DefaultReleaseGetOutputFormat
	}

	return opts, nil
}

func buildReleaseGetProjectionResult(ctx context.Context, data *release.RevisionData, namespace string) (*ReleaseGetResultV3, error) {
	specs, err := revisionDataResourceSpecs(ctx, data, namespace)
	if err != nil {
		return nil, err
	}

	chart := &ReleaseGetResultChart{}
	if data.Chart != nil {
		chart.Name, chart.Version, chart.AppVersion = data.Chart.Name, data.Chart.Version, data.Chart.AppVersion
	}

	return &ReleaseGetResultV3{
		APIVersion: "v3",
		Chart:      chart,
		Notes:      data.Resources.Notes,
		Release: &ReleaseGetResultRelease{
			Name:        data.Revision.Name,
			Namespace:   data.Revision.Namespace,
			Revision:    data.Revision.Version,
			Status:      data.State.Status,
			Annotations: data.Revision.Annotations,
			Labels:      data.Labels,
			DeployedAt: &ReleaseGetResultDeployedAt{
				Human: data.State.LastDeployed.String(),
				Unix:  int(data.State.LastDeployed.Unix()),
			},
		},
		ResourceSpecs: specs,
	}, nil
}

func buildReleaseGetResult(ctx context.Context, relAccessor helmrelease.Accessor, releaseNamespace string) (*ReleaseGetResultV3, error) {
	chartAccessor, err := helmchart.NewAccessor(relAccessor.Chart())
	if err != nil {
		return nil, fmt.Errorf("construct chart accessor: %w", err)
	}

	values, err := chartcommonutil.CoalesceValues(relAccessor.Chart(), relAccessor.Config())
	if err != nil {
		return nil, fmt.Errorf("coalesce release values: %w", err)
	}

	chartMetadata := chartAccessor.MetadataAsMap()
	chartVersion, _ := chartMetadata["Version"].(string)
	chartAppVersion, _ := chartMetadata["AppVersion"].(string)

	result := &ReleaseGetResultV3{
		APIVersion: "v3",
		Chart: &ReleaseGetResultChart{
			Name:       chartAccessor.Name(),
			Version:    chartVersion,
			AppVersion: chartAppVersion,
		},
		Notes: relAccessor.Notes(),
		Release: &ReleaseGetResultRelease{
			Name:      relAccessor.Name(),
			Namespace: relAccessor.Namespace(),
			Revision:  relAccessor.Version(),
			Status:    helmreleasestatus.Status(relAccessor.Status()),
			DeployedAt: &ReleaseGetResultDeployedAt{
				Human: relAccessor.DeployedAt().String(),
				Unix:  int(relAccessor.DeployedAt().Unix()),
			},
			Annotations: relAccessor.Annotations(),
			Labels:      relAccessor.Labels(),
		},
		Values: values,
	}

	resSpecs, err := release.ReleaseToResourceSpecs(ctx, relAccessor, releaseNamespace)
	if err != nil {
		return nil, fmt.Errorf("convert release to resource specs: %w", err)
	}

	result.ResourceSpecs = append(result.ResourceSpecs, resSpecs...)

	return result, nil
}
