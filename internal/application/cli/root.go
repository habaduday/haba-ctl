// Package cli defines the habapm command tree.
package cli

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/habaduday/haba-ctl/internal/domain"
	"github.com/habaduday/haba-ctl/internal/infrastructure/inventory"
	"github.com/habaduday/haba-ctl/internal/infrastructure/sshx"
)

// Options carries the dependencies of the command tree.
type Options struct {
	// NewInventory builds the inventory of servers that the commands work
	// with. When nil, the default JSON file inventory under the user's
	// configuration directory is used.
	NewInventory func() (domain.Inventory, error)
	// NewKeyStore builds the store of the key pair of habapm. When nil, the
	// pair is kept in the directory of the server list at the default
	// location.
	NewKeyStore func() (domain.KeyStore, error)
	// NewSession opens a verified connection to the server and binds the
	// agent client to it. The save callback stores the pinned host key when
	// the prompt confirmed it, and the bootstrap, when it is not nil,
	// installs the public key with the user's password. When nil, a real SSH
	// connection is opened, asking for the fingerprint on the standard input
	// when it is a terminal.
	NewSession func(ctx context.Context, server domain.Server, save func(pinnedKey string) error, prompt sshx.FingerprintPrompt, bootstrap *sshx.Bootstrap) (*Session, error)
	// Prompt answers the fingerprint confirmation of a server without a
	// pinned key. When nil, the standard input is asked when it is a
	// terminal.
	Prompt sshx.FingerprintPrompt
	// PasswordPrompt asks for the password of the SSH user when the
	// bootstrap installs the key. When nil, the terminal is asked.
	PasswordPrompt sshx.PasswordPrompt
}

// NewRootCommand builds the habapm command tree. Commands write their output
// to the streams set on the returned command; when none are set, output goes
// to standard output and diagnostics to standard error.
func NewRootCommand(opts Options) *cobra.Command {
	newInventory := opts.NewInventory
	if newInventory == nil {
		newInventory = defaultInventory
	}

	newKeyStore := opts.NewKeyStore
	if newKeyStore == nil {
		newKeyStore = defaultKeyStore
	}

	root := &cobra.Command{
		Use:           "habapm",
		Short:         "Manager for habapa agents on remote servers",
		Version:       domain.Version,
		SilenceErrors: true,
	}
	root.SetVersionTemplate("habapm version {{.Version}}\n")

	root.AddCommand(
		newAgentCommand(opts, newInventory, newKeyStore),
		newServerCommand(newInventory),
		newKeyCommand(newKeyStore),
	)

	return root
}

// defaultInventory returns the JSON file inventory at the default location.
func defaultInventory() (domain.Inventory, error) {
	path, err := inventory.DefaultPath()
	if err != nil {
		return nil, err
	}

	return inventory.New(path), nil
}

// Execute runs the command tree with the given arguments and prints a failure
// as one plain line on the tree's error stream, without a timestamp or a
// stack trace. The usage text is shown for a wrong command line but not when
// a command body fails. It returns the error so that the caller can set the
// exit status.
func Execute(root *cobra.Command, args []string) error {
	root.SetArgs(args)

	// The hook runs after the command line has been parsed, so from here on a
	// failure comes from the command body and must not print the usage text.
	// A command that defines its own persistent pre-run must silence the
	// usage the same way.
	root.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		cmd.SilenceUsage = true
		return nil
	}

	_, err := root.ExecuteC()
	if err != nil {
		fmt.Fprintln(root.ErrOrStderr(), err.Error())
	}

	return err
}
