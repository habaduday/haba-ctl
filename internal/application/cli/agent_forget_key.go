package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/habaduday/haba-proxy/internal/domain"
)

// newAgentForgetKeyCommand returns the command that clears the pinned host
// key of a server, for the case where the server was rebuilt and its key
// legitimately changed.
func newAgentForgetKeyCommand(newInventory func() (domain.Inventory, error)) *cobra.Command {
	return &cobra.Command{
		Use:   "forget-key <name>",
		Short: "Forget the pinned host key of a server",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) == 1 {
				name = args[0]
			}

			return runAgentForgetKey(cmd.Context(), newInventory, name)
		},
	}
}

// runAgentForgetKey clears the pinned key. The next connection asks for
// confirmation again.
func runAgentForgetKey(ctx context.Context, newInventory func() (domain.Inventory, error), name string) error {
	inv, err := newInventory()
	if err != nil {
		return err
	}

	server, err := ResolveServer(ctx, inv, name)
	if err != nil {
		return err
	}

	server.PinnedKey = ""
	if err := inv.Update(ctx, server); err != nil {
		return fmt.Errorf("failed to forget the pinned key of %s: %w", server.Name, err)
	}

	return nil
}
