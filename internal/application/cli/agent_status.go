package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/habaduday/haba-proxy/internal/domain"
)

// newAgentStatusCommand returns the command that shows the information the
// agent reports about itself.
func newAgentStatusCommand(opts Options, newInventory func() (domain.Inventory, error)) *cobra.Command {
	var allowMismatch bool

	cmd := &cobra.Command{
		Use:   "status [server]",
		Short: "Show the agent version, the server and its operations",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			serverName := ""
			if len(args) == 1 {
				serverName = args[0]
			}

			return runAgentStatus(cmd.Context(), cmd, opts, newInventory, serverName, allowMismatch)
		},
	}

	cmd.Flags().BoolVar(&allowMismatch, "allow-version-mismatch", false, "run even when the agent version differs from the habapm version")

	return cmd
}

// runAgentStatus prints the agent version, the server hostname, the
// operating system, the CPU architecture and the operations of the agent.
func runAgentStatus(ctx context.Context, cmd *cobra.Command, opts Options, newInventory func() (domain.Inventory, error), serverName string, allowMismatch bool) error {
	return withAgent(ctx, cmd, opts, newInventory, serverName, func(ctx context.Context, server domain.Server, sess *Session) error {
		client, err := sess.NewAgent(server.Token)
		if err != nil {
			return fmt.Errorf("%s: %w", server.Name, err)
		}

		if err := client.CheckVersion(ctx, allowMismatch); err != nil {
			return agentRequestError(server.Name, err)
		}

		info, err := client.Info(ctx)
		if err != nil {
			return agentRequestError(server.Name, err)
		}

		operations := make([]string, len(info.Operations))
		for i, operation := range info.Operations {
			operations[i] = operation.Name
		}

		out := cmd.OutOrStdout()
		for _, line := range []struct{ label, value string }{
			{"agent version", info.Version},
			{"hostname", info.Hostname},
			{"operating system", info.Os},
			{"CPU architecture", info.Arch},
			{"operations", strings.Join(operations, ", ")},
		} {
			if _, err := fmt.Fprintf(out, "%s: %s\n", line.label, line.value); err != nil {
				return fmt.Errorf("failed to print the status: %w", err)
			}
		}

		return nil
	})
}
