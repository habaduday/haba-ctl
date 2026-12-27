package cli

import (
	"fmt"
	"net"
	"strconv"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/habaduday/haba-proxy/internal/domain"
)

// newServerCommand returns the group of commands that manage the local server
// list.
func newServerCommand(newInventory func() (domain.Inventory, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "server",
		Short: "Manage the local server list",
	}

	cmd.AddCommand(
		newServerListCommand(newInventory),
		newServerRemoveCommand(newInventory),
	)

	return cmd
}

// newServerListCommand returns the command that prints the configured
// servers. The token and the private key content are never printed.
func newServerListCommand(newInventory func() (domain.Inventory, error)) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the configured servers",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			inv, err := newInventory()
			if err != nil {
				return err
			}

			servers, err := inv.List(cmd.Context())
			if err != nil {
				return fmt.Errorf("failed to read the server list: %w", err)
			}

			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			if _, err := fmt.Fprintln(w, "NAME\tADDRESS\tUSER\tPINNED"); err != nil {
				return fmt.Errorf("failed to print the server list: %w", err)
			}

			for _, server := range servers {
				pinned := "no"
				if server.PinnedKey != "" {
					pinned = "yes"
				}

				addr := net.JoinHostPort(server.Address, strconv.Itoa(server.Port))
				if _, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", server.Name, addr, server.User, pinned); err != nil {
					return fmt.Errorf("failed to print the server list: %w", err)
				}
			}

			if err := w.Flush(); err != nil {
				return fmt.Errorf("failed to print the server list: %w", err)
			}

			return nil
		},
	}
}

// newServerRemoveCommand returns the command that removes a server from the
// local list. Nothing on the server itself is changed and no connection is
// made.
func newServerRemoveCommand(newInventory func() (domain.Inventory, error)) *cobra.Command {
	return &cobra.Command{
		Use:   "remove <name>",
		Short: "Remove a server from the list",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) == 1 {
				name = args[0]
			}

			inv, err := newInventory()
			if err != nil {
				return err
			}

			server, err := ResolveServer(cmd.Context(), inv, name)
			if err != nil {
				return err
			}

			if err := inv.Remove(cmd.Context(), server.Name); err != nil {
				return fmt.Errorf("failed to remove server %s: %w", server.Name, err)
			}

			return nil
		},
	}
}
