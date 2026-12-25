package cmd

import (
	"context"
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/devkit-infra/devkit/internal/ui"
)

var rootCmd = &cobra.Command{
	Use:   "devkit",
	Short: "devkit creates ready-to-run services (Kitex RPC, Hertz HTTP API) and keeps their scaffolding up to date",
	Long: `devkit sets up a new service in one command, in the directory of your project:

  cd <your project directory>
  devkit ngs order       an RPC service (Kitex, Thrift)
  devkit nas gateway     an HTTP API service (Hertz) in front of the RPC services

Nothing has to be configured. The first run writes a commented devkit.yaml
there; its settings (module_prefix, idl_repo) are optional. Missing tools (Go
and the code generators) are installed automatically.

To work on a project that exists already: devkit auth <gitlab-url>, then
devkit pull <project>.`,
	SilenceUsage:      true,
	SilenceErrors:     true,
	CompletionOptions: cobra.CompletionOptions{HiddenDefaultCmd: true},
}

// Execute runs the root command and prints any error to stderr.
func Execute(ctx context.Context) error {
	if err := rootCmd.ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, ui.Stderr.Failure("error:"), err)
		return err
	}
	return nil
}
