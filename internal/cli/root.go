package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"sextant/internal/sources"
	"sextant/internal/tui"
)

// Version is overridden at build time via -ldflags when cutting releases.
var Version = "0.1.0-dev"

// NewRootCmd constructs the root Cobra command with all subcommands attached.
func NewRootCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:          "sextant",
		Short:        "Translate Helm charts and GitOps manifests across Flux v2, Argo CD, and Rancher Fleet",
		Version:       Version,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			return tui.Run(tui.DefaultDeps())
		},
	}

	cmd.AddCommand(
		newGenerateCmd(),
		newConvertCmd(),
		newTemplateCmd(),
		newValidateCmd(),
		newFormatsCmd(),
		newSearchCmd(),
		newInspectCmd(),
		newConfigCmd(),
		newArchCmd(),
		newTUICmd(),
	)
	return cmd
}

// Execute runs the CLI entrypoint.
func Execute() error {
	root := NewRootCmd()
	if err := root.Execute(); err != nil {
		// Errors can quote remote chart content (YAML snippets, URLs), so strip control sequences.
		fmt.Fprintln(os.Stderr, "Error:", sources.SanitizeTerminalText(err.Error(), true))
		return err
	}
	return nil
}
