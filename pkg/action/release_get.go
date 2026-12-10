package action

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/goccy/go-yaml"
	"github.com/gookit/color"

	"github.com/werf/nelm/v2/pkg/common"
	chartcommonutil "github.com/werf/nelm/v2/pkg/helm/pkg/chart/common/util"
	"github.com/werf/nelm/v2/pkg/helm/pkg/chart/loader"
	chartv2 "github.com/werf/nelm/v2/pkg/helm/pkg/chart/v2"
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

	revision := release.Revision{Name: releaseName, Namespace: releaseNamespace, Version: opts.Revision}

	projection, err := releaseStorage.LoadRevision(ctx, revision, release.LoadRevisionOptions{Resources: true, Archive: !opts.SkipValues})
	if err != nil {
		if errors.Is(err, release.ErrReleaseUndecodable) {
			return nil, fmt.Errorf("read release data: %w; check the stored revision before retrying", err)
		}

		if !errors.Is(err, release.ErrReleaseNotFound) {
			return nil, fmt.Errorf("get release: %w", err)
		}

		if opts.Revision != 0 {
			revisions, existsErr := releaseStorage.Revisions(ctx, releaseName)
			if existsErr != nil {
				return nil, fmt.Errorf("check release existence: %w", existsErr)
			}

			if len(revisions) > 0 {
				return nil, &ReleaseRevisionNotFoundError{ReleaseName: releaseName, ReleaseNamespace: releaseNamespace, Revision: opts.Revision}
			}
		}

		return nil, &ReleaseNotFoundError{
			ReleaseName:      releaseName,
			ReleaseNamespace: releaseNamespace,
		}
	}

	result, err := buildReleaseGetProjectionResult(ctx, projection, releaseNamespace, !opts.SkipValues)
	if err != nil {
		return nil, fmt.Errorf("build release result: %w", err)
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
		b, err := yaml.MarshalContext(ctx, result, yaml.UseLiteralStyleIfMultiline(true), yaml.CustomMarshaler(func(number json.Number) ([]byte, error) {
			literal, err := json.Marshal(number)
			if err != nil {
				return nil, fmt.Errorf("marshal number: %w", err)
			}

			// The YAML encoder reparses marshaler output and recognizes exponents only with a decimal point.
			if exponent := bytes.IndexAny(literal, "eE"); exponent >= 0 && !bytes.ContainsRune(literal[:exponent], '.') {
				literal = []byte(string(literal[:exponent]) + ".0" + string(literal[exponent:]))
			}

			return literal, nil
		}))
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

func buildReleaseGetProjectionResult(ctx context.Context, data *release.RevisionData, namespace string, withValues bool) (*ReleaseGetResultV3, error) {
	specs, err := revisionDataResourceSpecs(ctx, data, namespace)
	if err != nil {
		return nil, fmt.Errorf("build release resource specs: %w", err)
	}

	chart := &ReleaseGetResultChart{}
	if data.Chart != nil {
		chart.Name, chart.Version, chart.AppVersion = data.Chart.Name, data.Chart.Version, data.Chart.AppVersion
	}

	var values map[string]any
	if withValues {
		var defaults map[string]any
		if data.Archive != nil {
			defaults = data.Archive.Values
		}

		values, err = chartcommonutil.CoalesceValues(&chartv2.Chart{Metadata: &chartv2.Metadata{Name: chart.Name}, Values: defaults}, data.Config)
		if err != nil {
			return nil, fmt.Errorf("coalesce release values: %w", err)
		}
	}

	return &ReleaseGetResultV3{
		APIVersion: "v3",
		Chart:      chart,
		Notes:      data.Resources.Notes,
		Release: &ReleaseGetResultRelease{
			Name:        data.Revision.Name,
			Namespace:   data.Revision.Namespace,
			Revision:    data.Revision.Version,
			Status:      helmreleasestatus.Status(data.Revision.Status),
			Annotations: data.Revision.Annotations,
			Labels:      data.Labels,
			DeployedAt: &ReleaseGetResultDeployedAt{
				Human: data.LastDeployed.String(),
				Unix:  int(data.LastDeployed.Unix()),
			},
		},
		ResourceSpecs: specs,
		Values:        values,
	}, nil
}
