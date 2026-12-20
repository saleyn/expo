package cmd

import (
	"github.com/spf13/cobra"
)

// NewRootCmd creates the root command for the exp CLI
func NewRootCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "exp",
		Short: "Manage Kubernetes experiments",
		Long: `exp is a command-line tool for managing Expo experiments in Kubernetes clusters.

Experiments allow you to safely test risky feature branches in production
with controlled traffic exposure.`,
		Version: "0.1.0",
	}

	// Add subcommands
	cmd.AddCommand(NewCreateCmd())
	cmd.AddCommand(NewListCmd())
	cmd.AddCommand(NewGetCmd())
	cmd.AddCommand(NewSetTrafficCmd())
	cmd.AddCommand(NewDisableCmd())

	return cmd
}
