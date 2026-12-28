package main

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"github.com/chanced/caps"
	"github.com/pkg/errors"
	"github.com/samber/lo"
	"github.com/spf13/cobra"

	"github.com/werf/common-go/pkg/cli"
	"github.com/werf/logboek"
	"github.com/werf/nelm/v2/pkg/action"
	"github.com/werf/nelm/v2/pkg/common"
	"github.com/werf/nelm/v2/pkg/featgate"
	helmcmd "github.com/werf/nelm/v2/pkg/helm/pkg/cmd"
	"github.com/werf/nelm/v2/pkg/log"
)

func abort(ctx context.Context, err error, exitCode int) {
	log.FromContext(ctx).WarnPop(ctx, "final")
	log.FromContext(ctx).Error(ctx, "Error: %s", err)
	os.Exit(exitCode)
}

func periodicStackTraces() {
	go func() {
		for {
			buf := make([]byte, 1<<20)
			runtime.Stack(buf, true)
			fmt.Printf("%s", buf)

			time.Sleep(time.Second * time.Duration(10))
		}
	}()
}

func main() {
	if featgate.FeatGatePeriodicStackTraces.Enabled() {
		periodicStackTraces()
	}

	ctx := logboek.NewContext(context.Background(), logboek.DefaultLogger())

	cli.FlagEnvVarsPrefix = caps.ToScreamingSnake(common.Brand) + "_"
	afterAllCommandsBuiltFuncs := make(map[*cobra.Command]func(cmd *cobra.Command) error)

	// Needed for embedding original Helm 3 commands.
	var err error

	helmRootCmd, err = helmcmd.NewRootCmd(os.Stdout, os.Args[1:], helmcmd.SetupLogging)
	if err != nil {
		abort(ctx, fmt.Errorf("new helm root command: %w", err), 1)
	}

	rootCmd := NewRootCommand(ctx, afterAllCommandsBuiltFuncs)

	for cmd, fn := range afterAllCommandsBuiltFuncs {
		if err := fn(cmd); err != nil {
			abort(ctx, err, 1)
		}
	}

	featGatesEnvVars := lo.Map(featgate.FeatGates, func(fg *featgate.FeatGate, index int) string {
		return fg.EnvVarName()
	})

	if unsupportedEnvVars := lo.Without(cli.FindUndefinedFlagEnvVarsInEnviron(), featGatesEnvVars...); len(unsupportedEnvVars) > 0 {
		log.FromContext(ctx).Warn(ctx, "Unsupported environment variable(s): %s", strings.Join(unsupportedEnvVars, ","))
	}

	if err := rootCmd.ExecuteContext(ctx); err != nil {
		var exitCode int
		if errors.Is(err, action.ErrChangesPlanned) || errors.Is(err, action.ErrResourceChangesPlanned) {
			exitCode = 2
		} else if errors.Is(err, action.ErrReleaseInstallPlanned) {
			exitCode = 3
		} else {
			exitCode = 1
		}

		abort(ctx, err, exitCode)
	}
}
