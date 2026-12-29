package action

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/werf/common-go/pkg/secrets_manager"
	"github.com/werf/nelm/v2/pkg/common"
	"github.com/werf/nelm/v2/pkg/log"
)

// contextRecorder prints what the log calls receive, the way a logger could.
type contextRecorder struct {
	log.Logger

	hasOwnSecret bool
	mu           sync.Mutex
	printed      []string
}

func (r *contextRecorder) Debug(ctx context.Context, _ string, _ ...interface{}) {
	r.record(ctx)
}

func (r *contextRecorder) Info(ctx context.Context, _ string, _ ...interface{}) {
	r.record(ctx)
}

func (r *contextRecorder) record(ctx context.Context) {
	opts := common.HelmOptionsFromContext(ctx)

	r.mu.Lock()
	defer r.mu.Unlock()

	r.printed = append(r.printed, fmt.Sprintf("%+v %#v", ctx, opts))
	r.hasOwnSecret = r.hasOwnSecret || opts.ChartLoadOpts.SecretsManager != secrets_manager.Manager
}

func TestChartLint_SecretKey(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"

	t.Setenv("WERF_SECRET_KEY", "11111111111111111111111111111111")

	require.NoError(t, ChartLint(context.Background(), ChartLintOptions{
		Chart: newEncryptedTestChart(t, "v2", "content", key),
		ResourceValidationOptions: common.ResourceValidationOptions{
			NoResourceValidation: true,
		},
		SecretValuesOptions: common.SecretValuesOptions{
			SecretKey: key,
		},
		TempDirPath: t.TempDir(),
	}))
}

func TestChartRender_SecretKey_ConcurrentRendersUseTheirOwnKey(t *testing.T) {
	const envKey = "11111111111111111111111111111111"

	t.Setenv("WERF_SECRET_KEY", envKey)

	type render struct {
		chartDir string
		key      string
		want     string
	}

	var renders []render
	for i, key := range []string{"0123456789abcdef0123456789abcdef", "fedcba9876543210fedcba9876543210"} {
		for _, apiVersion := range []string{"v2", "v3"} {
			name := fmt.Sprintf("chart-%d-%s", i, apiVersion)
			renders = append(renders, render{chartDir: newEncryptedTestChart(t, apiVersion, name, key), key: key, want: name})
		}
	}

	var wg sync.WaitGroup
	for range 10 {
		for _, r := range renders {
			wg.Add(1)

			go func() {
				defer wg.Done()

				res, err := ChartRender(context.Background(), ChartRenderOptions{
					Chart:         r.chartDir,
					OutputNoPrint: true,
					SecretValuesOptions: common.SecretValuesOptions{
						SecretKey: r.key,
					},
					TempDirPath: t.TempDir(),
				})
				if !assert.NoError(t, err) || !assert.Len(t, res.Resources, 1) {
					return
				}

				assert.Equal(t, map[string]interface{}{"value": r.want, "file": r.want}, res.Resources[0].Unstruct.Object["data"])
			}()
		}
	}

	wg.Wait()

	assert.Equal(t, envKey, os.Getenv("WERF_SECRET_KEY"))
}

func TestChartRender_SecretKey_IsNotShownByPrintingTheContext(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"

	recorder := &contextRecorder{Logger: log.NewLogboekLogger()}

	_, err := ChartRender(log.ContextWithLogger(context.Background(), recorder), ChartRenderOptions{
		Chart:         newEncryptedTestChart(t, "v2", "content", key),
		OutputNoPrint: true,
		SecretValuesOptions: common.SecretValuesOptions{
			SecretKey: key,
		},
		TempDirPath: t.TempDir(),
	})
	require.NoError(t, err)

	require.True(t, recorder.hasOwnSecret, "no log call received the secrets manager of the render")

	for _, printed := range recorder.printed {
		require.NotContains(t, printed, key)
	}
}

func TestChartRender_SecretKey_LeavesEnvUntouched(t *testing.T) {
	t.Run("previously set", func(t *testing.T) {
		t.Setenv("WERF_SECRET_KEY", "previous")

		renderSecretValuesTypesChart(t)

		assert.Equal(t, "previous", os.Getenv("WERF_SECRET_KEY"))
	})

	t.Run("previously unset", func(t *testing.T) {
		t.Setenv("WERF_SECRET_KEY", "")
		require.NoError(t, os.Unsetenv("WERF_SECRET_KEY"))

		renderSecretValuesTypesChart(t)

		_, isSet := os.LookupEnv("WERF_SECRET_KEY")
		assert.False(t, isSet)
	})
}

func TestChartRender_SecretKey_LooksUpTheKeyWhenNotSet(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"

	render := func(t *testing.T, chartDir, secretWorkDir string) {
		t.Helper()

		res, err := ChartRender(context.Background(), ChartRenderOptions{
			Chart:         chartDir,
			OutputNoPrint: true,
			SecretValuesOptions: common.SecretValuesOptions{
				SecretWorkDir: secretWorkDir,
			},
			TempDirPath: t.TempDir(),
		})
		require.NoError(t, err)
		require.Len(t, res.Resources, 1)
		assert.Equal(t, map[string]interface{}{"value": "content", "file": "content"}, res.Resources[0].Unstruct.Object["data"])
	}

	t.Run("environment", func(t *testing.T) {
		chartDir := newEncryptedTestChart(t, "v2", "content", key)
		t.Setenv("WERF_SECRET_KEY", key)

		render(t, chartDir, t.TempDir())
	})

	t.Run("key file in the secret work dir", func(t *testing.T) {
		chartDir := newEncryptedTestChart(t, "v2", "content", key)
		t.Setenv("WERF_SECRET_KEY", "")

		workDir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(workDir, ".werf_secret_key"), []byte(key+"\n"), 0o600))

		render(t, chartDir, workDir)
	})
}

func TestChartRender_SecretValues_KeepTypesForSchemaValidation(t *testing.T) {
	const wantValuesJSON = `{"bool":true,"int":123,"list":[1,"two"],"map":{"k":7},"number":1.5,"str":"456"}`

	t.Run("default secret-values.yaml", func(t *testing.T) {
		chartDir := newSecretValuesTypesChart(t)
		encryptSecretValuesTypesFile(t, filepath.Join(chartDir, "secret-values.yaml"))

		res, err := ChartRender(context.Background(), ChartRenderOptions{
			Chart:         chartDir,
			OutputNoPrint: true,
			SecretValuesOptions: common.SecretValuesOptions{
				SecretKey: secretValuesTypesSecretKey,
			},
			TempDirPath: t.TempDir(),
		})
		require.NoError(t, err)
		assert.JSONEq(t, wantValuesJSON, renderedValuesJSON(t, res))
	})

	t.Run("custom secret values file", func(t *testing.T) {
		chartDir := newSecretValuesTypesChart(t)
		secretValuesPath := filepath.Join(t.TempDir(), "secret-values.yaml")
		encryptSecretValuesTypesFile(t, secretValuesPath)

		res, err := ChartRender(context.Background(), ChartRenderOptions{
			Chart:         chartDir,
			OutputNoPrint: true,
			SecretValuesOptions: common.SecretValuesOptions{
				SecretKey:         secretValuesTypesSecretKey,
				SecretValuesFiles: []string{secretValuesPath},
			},
			TempDirPath: t.TempDir(),
		})
		require.NoError(t, err)
		assert.JSONEq(t, wantValuesJSON, renderedValuesJSON(t, res))
	})
}

func TestChartRender_SecretValues_WarnAboutUntypedLegacyValues(t *testing.T) {
	const warning = "Secret values file \"secret-values.yaml\" has values encrypted in an old format that does not store YAML types, so they are read as strings: int, bool, number, list[0], map.k, str. To make them numbers or booleans, re-enter them with `nelm chart secret values-file edit`.\n"

	t.Run("legacy format", func(t *testing.T) {
		t.Setenv("WERF_SECRET_KEY", secretValuesTypesSecretKey)

		chartDir := newSecretValuesTypesChart(t)
		require.NoError(t, os.Remove(filepath.Join(chartDir, "values.schema.json")))
		require.NoError(t, os.CopyFS(chartDir, os.DirFS("testdata/secret-values-types/legacy")))

		ctx, logs := newLogCapturingContext(t)
		res, err := ChartRender(ctx, ChartRenderOptions{
			Chart:         chartDir,
			OutputNoPrint: true,
			SecretValuesOptions: common.SecretValuesOptions{
				SecretKey: secretValuesTypesSecretKey,
			},
			TempDirPath: t.TempDir(),
		})
		require.NoError(t, err)
		assert.JSONEq(t, `{"bool":"true","int":"123","list":["1","two"],"map":{"k":"7"},"number":"1.5","str":"456"}`, renderedValuesJSON(t, res))
		assert.Equal(t, warning, logs.String())
	})

	t.Run("legacy format failing the values schema with extra values", func(t *testing.T) {
		t.Setenv("WERF_SECRET_KEY", secretValuesTypesSecretKey)

		chartDir := newSecretValuesTypesChart(t)
		require.NoError(t, os.CopyFS(chartDir, os.DirFS("testdata/secret-values-types/legacy")))

		ctx, logs := newLogCapturingContext(t)
		_, err := ChartRender(ctx, ChartRenderOptions{
			Chart:             chartDir,
			LegacyExtraValues: map[string]interface{}{"extra": "value"},
			OutputNoPrint:     true,
			SecretValuesOptions: common.SecretValuesOptions{
				SecretKey: secretValuesTypesSecretKey,
			},
			TempDirPath: t.TempDir(),
		})
		require.ErrorContains(t, err, "want integer")
		assert.Equal(t, warning, logs.String())
	})

	t.Run("current format", func(t *testing.T) {
		t.Setenv("WERF_SECRET_KEY", secretValuesTypesSecretKey)

		chartDir := newSecretValuesTypesChart(t)
		encryptSecretValuesTypesFile(t, filepath.Join(chartDir, "secret-values.yaml"))

		ctx, logs := newLogCapturingContext(t)
		_, err := ChartRender(ctx, ChartRenderOptions{
			Chart:         chartDir,
			OutputNoPrint: true,
			SecretValuesOptions: common.SecretValuesOptions{
				SecretKey: secretValuesTypesSecretKey,
			},
			TempDirPath: t.TempDir(),
		})
		require.NoError(t, err)
		assert.Empty(t, logs.String())
	})
}
