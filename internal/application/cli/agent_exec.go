package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/habaduday/haba-ctl/internal/application/agentclient"
	"github.com/habaduday/haba-ctl/internal/application/agentclient/gen"
	"github.com/habaduday/haba-ctl/internal/domain"
	"github.com/habaduday/haba-ctl/internal/infrastructure/sshx"
)

// cancelGrace is how long exec waits for the job to stop after asking the
// agent to cancel it.
const cancelGrace = 2 * time.Second

// withAgent resolves the server, opens a verified connection and runs fn
// with the session.
func withAgent(ctx context.Context, cmd *cobra.Command, opts Options, newInventory func() (domain.Inventory, error), name string, fn func(ctx context.Context, server domain.Server, sess *Session) error) error {
	inv, err := newInventory()
	if err != nil {
		return err
	}

	server, err := ResolveServer(ctx, inv, name)
	if err != nil {
		return err
	}

	sess, err := openSession(ctx, cmd, opts, inv, server)
	if err != nil {
		if errors.Is(err, sshx.ErrKeyNotAccepted) {
			return fmt.Errorf("%s: %w; deploy the agent again to install the key on the server: habapm agent deploy %s", server.Name, err, server.Name)
		}

		return fmt.Errorf("%s: %w", server.Name, err)
	}
	defer func() { _ = sess.Close() }()

	return fn(ctx, server, sess)
}

// agentRequestError renders a failure of an agent request with the server's
// name and a hint where one helps.
func agentRequestError(serverName string, err error) error {
	var mismatch *agentclient.VersionMismatchError
	switch {
	case errors.Is(err, context.Canceled):
		return fmt.Errorf("%s: interrupted", serverName)
	case errors.As(err, &mismatch):
		return fmt.Errorf("%s: %w", serverName, err)
	case errors.Is(err, agentclient.ErrTokenRejected):
		return fmt.Errorf("%s: the stored token was not accepted; deploy the agent again: habapm agent deploy %s", serverName, serverName)
	case errors.Is(err, agentclient.ErrAgentError):
		return fmt.Errorf("%s: %w", serverName, err)
	default:
		return fmt.Errorf("%s: the agent is not reachable; deploy the agent with habapm agent deploy %s: %w", serverName, serverName, err)
	}
}

// newAgentExecCommand returns the command that starts an operation on the
// agent and waits for its job.
func newAgentExecCommand(opts Options, newInventory func() (domain.Inventory, error)) *cobra.Command {
	var allowMismatch bool

	cmd := &cobra.Command{
		Use:   "exec <operation> [server]",
		Short: "Start an operation on the agent and wait for its job",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			serverName := ""
			if len(args) == 2 {
				serverName = args[1]
			}

			return runAgentExec(cmd.Context(), cmd, opts, newInventory, args[0], serverName, allowMismatch)
		},
	}

	cmd.Flags().BoolVar(&allowMismatch, "allow-version-mismatch", false, "run even when the agent version differs from the habapm version")

	return cmd
}

// runAgentExec starts the operation, waits for the job and prints its
// output. An operation habapm does not know is reported before any
// connection is made.
func runAgentExec(ctx context.Context, cmd *cobra.Command, opts Options, newInventory func() (domain.Inventory, error), operation, serverName string, allowMismatch bool) error {
	if !agentclient.KnowsOperation(operation) {
		return agentclient.UnknownOperationError(operation)
	}

	return withAgent(ctx, cmd, opts, newInventory, serverName, func(ctx context.Context, server domain.Server, sess *Session) error {
		// The interrupt key is captured once the connection is open, so that
		// while connecting it keeps its default effect: a waiting handshake
		// or the fingerprint question ends the command at once and nothing
		// is pinned.
		ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
		defer stop()

		client, err := sess.NewAgent(server.Token)
		if err != nil {
			return fmt.Errorf("%s: %w", server.Name, err)
		}

		if err := client.CheckVersion(ctx, allowMismatch); err != nil {
			return agentRequestError(server.Name, err)
		}

		job, err := client.StartOperation(ctx, operation)
		if err != nil {
			return agentRequestError(server.Name, err)
		}

		// The output is printed as it grows while the job runs. Wait returns
		// as soon as the context is canceled, so nothing has to run beside
		// it.
		finished, err := client.Wait(ctx, job.ID, cmd.OutOrStdout())
		if err != nil {
			if ctx.Err() != nil {
				// The command was interrupted: ask the agent to cancel the
				// job and wait briefly for it to stop before exiting.
				grace, cancelGraceCtx := context.WithTimeout(context.WithoutCancel(ctx), cancelGrace)
				defer cancelGraceCtx()
				_, _ = client.Cancel(grace, job.ID)
				_, _ = client.Wait(grace, job.ID, io.Discard)

				return errors.New("the command was interrupted; the agent was asked to cancel the job")
			}

			return agentRequestError(server.Name, err)
		}

		return jobResultError(finished)
	})
}

// jobResultError renders the outcome of a finished job as an error, or nil
// when the job succeeded.
func jobResultError(finished *gen.Job) error {
	switch finished.Status {
	case gen.JobStatusSucceeded:
		return nil
	case gen.JobStatusFailed:
		if code, ok := finished.ExitCode.Get(); ok {
			return fmt.Errorf("the job failed with exit status %d: %s", code, jobErrorText(finished))
		}

		return fmt.Errorf("the job failed: %s", jobErrorText(finished))
	case gen.JobStatusCanceled:
		return errors.New("the job was canceled")
	default:
		return fmt.Errorf("the job ended with the status %s", finished.Status)
	}
}

// jobErrorText returns the error message the agent recorded for the job.
func jobErrorText(job *gen.Job) string {
	if message, ok := job.Error.Get(); ok {
		return message
	}

	return ""
}
