package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"sextant/internal/config"
	"sextant/internal/formats/yamlutil"
)

func newConfigCmd() *cobra.Command {
	var cfgPath string
	cmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect or update saved workspace defaults",
	}
	cmd.PersistentFlags().StringVar(&cfgPath, "config", "", "Override config file path (defaults to user config dir)")

	cmd.AddCommand(
		&cobra.Command{
			Use:   "path",
			Short: "Print the workspace config file path",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				p := cfgPath
				if p == "" {
					p = config.DefaultPath()
				}
				fmt.Fprintln(cmd.OutOrStdout(), p)
				return nil
			},
		},
		&cobra.Command{
			Use:   "show",
			Short: "Display the active workspace configuration",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				cfg, err := config.Load(cfgPath)
				if err != nil {
					return err
				}
				out, err := yamlutil.MarshalDocument(cfg)
				if err != nil {
					return err
				}
				fmt.Fprint(cmd.OutOrStdout(), out)
				return nil
			},
		},
		&cobra.Command{
			Use:   "set <key> <value>",
			Short: "Set and save a workspace default (e.g. defaultFormat, argoProject, fleetDefaultTarget, ingressClassName)",
			Args:  cobra.ExactArgs(2),
			RunE: func(cmd *cobra.Command, args []string) error {
				cfg, err := config.Load(cfgPath)
				if err != nil {
					return err
				}
				if err := config.SetField(cfg, args[0], args[1]); err != nil {
					return err
				}
				if err := config.Save(cfgPath, cfg); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Updated %s = %s\n", args[0], args[1])
				return nil
			},
		},
		&cobra.Command{
			Use:   "reset",
			Short: "Reset saved workspace defaults back to built-in values",
			Args:  cobra.NoArgs,
			RunE: func(cmd *cobra.Command, args []string) error {
				p := cfgPath
				if p == "" {
					p = config.DefaultPath()
				}
				if p != "" {
					if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
						return err
					}
				}
				fmt.Fprintln(cmd.OutOrStdout(), "Reset configuration to built-in defaults.")
				return nil
			},
		},
	)

	return cmd
}
