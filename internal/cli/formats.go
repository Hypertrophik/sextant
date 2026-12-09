package cli

import (
	"fmt"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"sextant/internal/formats"
)

func newFormatsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "formats",
		Short: "List supported GitOps output formats",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			reg := formats.NewDefaultRegistry()
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 2, 3, ' ', 0)
			fmt.Fprintln(tw, "FORMAT\tNAME\tDESCRIPTION")
			for _, adapter := range reg.List() {
				fmt.Fprintf(tw, "%s\t%s\t%s\n", adapter.Format(), adapter.DisplayName(), adapter.Description())
			}
			return tw.Flush()
		},
	}
}
