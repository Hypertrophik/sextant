package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"sextant/internal/validate"
)

func newValidateCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "validate <path...>",
		Short: "Validate GitOps YAML manifests offline against embedded CRD schemas",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			val := validate.Default()
			totalErrors := 0
			validatedDocs := 0

			for _, target := range args {
				reports, err := val.ValidatePath(target)
				if err != nil {
					return err
				}
				for _, rep := range reports {
					if rep.Skipped && len(rep.Errors) == 0 {
						fmt.Fprintf(cmd.OutOrStdout(), "SKIP  %s (no recognized GitOps CRD)\n", rep.Path)
						continue
					}
					if len(rep.Errors) == 0 {
						validatedDocs += rep.Documents
						fmt.Fprintf(cmd.OutOrStdout(), "OK    %s (%v)\n", rep.Path, rep.SchemaKeys)
						continue
					}
					totalErrors += len(rep.Errors)
					fmt.Fprintf(cmd.ErrOrStderr(), "FAIL  %s\n", rep.Path)
					for _, ve := range rep.Errors {
						fmt.Fprintf(cmd.ErrOrStderr(), "  - %s\n", ve.String())
					}
				}
			}

			if totalErrors > 0 {
				return fmt.Errorf("validation failed with %d error(s)", totalErrors)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Validated %d GitOps document(s) with 0 errors.\n", validatedDocs)
			return nil
		},
	}
}
