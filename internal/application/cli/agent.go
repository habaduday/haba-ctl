package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/habaduday/haba-ctl/internal/application/agentclient"
	"github.com/habaduday/haba-ctl/internal/application/deploy"
	"github.com/habaduday/haba-ctl/internal/domain"
	"github.com/habaduday/haba-ctl/internal/infrastructure/sshx"
)

// defaultSSHPort is used when the address of a new server has no port.
const defaultSSHPort = 22

// Session bundles an open connection to a server and the factory of the
// agent client through the same connection.
type Session struct {
	// Runner runs commands and uploads files on the server.
	Runner deploy.Runner
	// NewAgent builds the agent client with the token the agent receives.
	NewAgent func(token string) (agentclient.Agent, error)
	// Close closes the connection.
	Close func() error
}

// newAgentCommand returns the group of commands that work with an agent
// installed on a server.
func newAgentCommand(opts Options, newInventory func() (domain.Inventory, error), newKeyStore func() (domain.KeyStore, error)) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agent",
		Short: "Work with the agent installed on a server",
	}

	cmd.AddCommand(
		newAgentDeployCommand(opts, newInventory, newKeyStore),
		newAgentExecCommand(opts, newInventory),
		newAgentStatusCommand(opts, newInventory),
		newAgentForgetKeyCommand(newInventory),
	)

	return cmd
}

// deploySettings are the command line settings of habapm agent deploy.
type deploySettings struct {
	name         string
	addr         string
	user         string
	keyPath      string
	customBinary string
}

// newAgentDeployCommand returns the command that installs or upgrades the
// agent on a server over SSH.
func newAgentDeployCommand(opts Options, newInventory func() (domain.Inventory, error), newKeyStore func() (domain.KeyStore, error)) *cobra.Command {
	var s deploySettings

	cmd := &cobra.Command{
		Use:   "deploy <name>",
		Short: "Install or upgrade the agent on a server",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				s.name = args[0]
			}

			return runAgentDeploy(cmd.Context(), cmd, opts, newInventory, newKeyStore, s)
		},
	}

	cmd.Flags().StringVar(&s.addr, "addr", "", "address of the server as host or host:port, for a server that is not in the list yet")
	cmd.Flags().StringVar(&s.user, "user", "", "SSH user, for a server that is not in the list yet")
	cmd.Flags().StringVar(&s.keyPath, "key", "", "path of the SSH private key, for a server that is not in the list yet")
	cmd.Flags().StringVar(&s.customBinary, "agent-bin", "", "agent binary to install instead of the embedded one, as an uncompressed file")

	return cmd
}

// runAgentDeploy resolves the server, opens a verified connection and runs
// the deployment. A failure carries the server's name. The interrupt key
// cancels the command in progress and stops the deployment.
func runAgentDeploy(ctx context.Context, cmd *cobra.Command, opts Options, newInventory func() (domain.Inventory, error), newKeyStore func() (domain.KeyStore, error), s deploySettings) error {
	inv, err := newInventory()
	if err != nil {
		return err
	}

	store, err := newKeyStore()
	if err != nil {
		return err
	}

	server, err := resolveDeployServer(ctx, inv, s, store.Path())
	if err != nil {
		return err
	}

	sess, err := openDeploySession(ctx, cmd, opts, inv, server, store)
	if err != nil {
		return fmt.Errorf("deploy to %s failed: %w", server.Name, err)
	}
	defer func() { _ = sess.Close() }()

	// The interrupt key is captured once the connection is open, so that
	// while connecting it keeps its default effect: a waiting handshake or
	// the fingerprint question ends the command at once and nothing is
	// pinned. The save closure keeps using the context it was given.
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()

	result, err := deploy.Run(ctx, sess.Runner, func(token string) (deploy.AgentClient, error) {
		agent, agentErr := sess.NewAgent(token)

		return agent, agentErr
	}, deploy.Options{
		Server:       server,
		CustomBinary: s.customBinary,
		Out:          cmd.OutOrStdout(),
	})
	if err != nil {
		return fmt.Errorf("deploy to %s failed: %w", server.Name, err)
	}

	// Keep the token the deployment generated. The entry is read again,
	// since openSession stored the pinned host key on it.
	if result.Token != "" {
		stored, getErr := inv.Get(ctx, server.Name)
		if getErr != nil {
			return fmt.Errorf("failed to store the agent token: %w", getErr)
		}
		stored.Token = result.Token
		if err := persistServer(ctx, inv, stored); err != nil {
			return fmt.Errorf("failed to store the agent token: %w", err)
		}
	}

	return nil
}

// openSession opens a verified connection to the server without the
// bootstrap, so that the commands that only talk to the installed agent
// change nothing on the server. The pinned key is stored as soon as the user
// confirms it, so that the rest of the command and later commands connect
// without asking again.
func openSession(ctx context.Context, cmd *cobra.Command, opts Options, inv domain.Inventory, server domain.Server) (*Session, error) {
	return openVerifiedSession(ctx, cmd, opts, inv, server, nil)
}

// openDeploySession opens a verified connection to the server and enables
// the bootstrap when the deployment uses the key of habapm and there is a
// prompt to ask in. The public key line is read before the connection, so
// that a missing pair is generated before habapm connects.
func openDeploySession(ctx context.Context, cmd *cobra.Command, opts Options, inv domain.Inventory, server domain.Server, store domain.KeyStore) (*Session, error) {
	prompt := opts.Prompt
	if prompt == nil {
		prompt = interactivePrompt(cmd)
	}

	var bootstrap *sshx.Bootstrap
	if server.KeyPath == store.Path() && prompt != nil {
		line, err := publicKeyLineWithNotice(cmd, store)
		if err != nil {
			return nil, err
		}

		passwordPrompt := opts.PasswordPrompt
		if passwordPrompt == nil {
			passwordPrompt = terminalPasswordPrompt{out: cmd.ErrOrStderr()}
		}

		bootstrap = &sshx.Bootstrap{
			Password:      passwordPrompt,
			PublicKeyLine: line,
			Notices:       cmd.ErrOrStderr(),
		}
	}

	return openVerifiedSession(ctx, cmd, opts, inv, server, bootstrap)
}

// openVerifiedSession opens a verified connection to the server with the
// given bootstrap.
func openVerifiedSession(ctx context.Context, cmd *cobra.Command, opts Options, inv domain.Inventory, server domain.Server, bootstrap *sshx.Bootstrap) (*Session, error) {
	save := func(pinnedKey string) error {
		server.PinnedKey = pinnedKey
		if err := persistServer(ctx, inv, server); err != nil {
			return fmt.Errorf("failed to store the pinned host key: %w", err)
		}

		return nil
	}

	prompt := opts.Prompt
	if prompt == nil {
		prompt = interactivePrompt(cmd)
	}

	open := opts.NewSession
	if open == nil {
		open = defaultNewSession
	}

	return open(ctx, server, save, prompt, bootstrap)
}

// persistServer saves what habapm knows about the server: an entry that is
// in the list is updated, a new one is added.
func persistServer(ctx context.Context, inv domain.Inventory, server domain.Server) error {
	_, err := inv.Get(ctx, server.Name)
	switch {
	case errors.Is(err, domain.ErrServerNotFound):
		return inv.Add(ctx, server)
	case err != nil:
		return err
	}

	return inv.Update(ctx, server)
}

// resolveDeployServer returns the server entry to deploy to. A known name
// uses the stored entry; an unknown name builds a new entry from the command
// line settings and returns it unsaved, because it enters the list once its
// host key has been confirmed. A new entry without --key records the path of
// the key pair of habapm. Without a name, the single stored server is used.
func resolveDeployServer(ctx context.Context, inv domain.Inventory, s deploySettings, ownKeyPath string) (domain.Server, error) {
	if s.name == "" {
		return ResolveServer(ctx, inv, "")
	}

	server, err := inv.Get(ctx, s.name)
	if err == nil {
		if s.addr != "" || s.user != "" || s.keyPath != "" {
			return domain.Server{}, fmt.Errorf(
				"%s is already in the server list as %s@%s and is deployed with its stored settings; omit --addr and --user, or remove the server first with 'habapm server remove %s'",
				s.name, server.User, net.JoinHostPort(server.Address, strconv.Itoa(server.Port)), s.name)
		}

		return server, nil
	}
	if !errors.Is(err, domain.ErrServerNotFound) {
		return domain.Server{}, err
	}

	if s.addr == "" || s.user == "" {
		return domain.Server{}, fmt.Errorf("%w: pass --addr and --user to deploy to a new server", domain.ErrServerNotFound)
	}

	host, port, err := splitAddress(s.addr)
	if err != nil {
		return domain.Server{}, err
	}

	keyPath := s.keyPath
	if keyPath == "" {
		keyPath = ownKeyPath
	}

	return domain.Server{
		Name:    s.name,
		Address: host,
		Port:    port,
		User:    s.user,
		KeyPath: keyPath,
	}, nil
}

// splitAddress splits an address into host and port, using the default SSH
// port when none is given.
func splitAddress(addr string) (string, int, error) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		if strings.Contains(addr, ":") {
			return "", 0, fmt.Errorf("invalid address %q: %w", addr, err)
		}

		return addr, defaultSSHPort, nil
	}

	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, fmt.Errorf("invalid port in the address %q", addr)
	}

	return host, port, nil
}

// defaultNewSession opens a verified SSH connection to the server and binds
// the agent client to it. The bootstrap, when given, installs the public key
// with the user's password on the same connection.
func defaultNewSession(ctx context.Context, server domain.Server, save func(pinnedKey string) error, prompt sshx.FingerprintPrompt, bootstrap *sshx.Bootstrap) (*Session, error) {
	client, err := sshx.Connect(ctx, sshx.Options{
		Server:    server,
		Prompt:    prompt,
		Save:      save,
		Bootstrap: bootstrap,
	})
	if err != nil {
		return nil, err
	}

	return &Session{
		Runner: client,
		NewAgent: func(token string) (agentclient.Agent, error) {
			return agentclient.New(client, token)
		},
		Close: client.Close,
	}, nil
}

// interactivePrompt returns the prompt that asks on the command's standard
// streams, or nil when the standard input is not a terminal, so that the
// connection of an unpinned server fails instead of pinning silently. The
// question goes to the error stream, so that standard output carries command
// output only.
func interactivePrompt(cmd *cobra.Command) sshx.FingerprintPrompt {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return nil
	}

	return terminalPrompt{in: cmd.InOrStdin(), out: cmd.ErrOrStderr()}
}

// terminalPrompt asks the user to confirm a server's host key fingerprint.
type terminalPrompt struct {
	in  io.Reader
	out io.Writer
}

func (p terminalPrompt) Confirm(host, fingerprint string) (bool, error) {
	if _, err := fmt.Fprintf(p.out, "The authenticity of host %s can't be established.\nHost key fingerprint: %s\nConnect and pin this key? [y/N] ", host, fingerprint); err != nil {
		return false, fmt.Errorf("failed to show the fingerprint: %w", err)
	}

	answer, err := bufio.NewReader(p.in).ReadString('\n')
	if err != nil && answer == "" {
		return false, fmt.Errorf("failed to read the answer: %w", err)
	}

	answer = strings.ToLower(strings.TrimSpace(answer))

	return answer == "y" || answer == "yes", nil
}
