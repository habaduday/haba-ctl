package sshx_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-ctl/internal/infrastructure/sshx"
	"github.com/habaduday/haba-ctl/internal/infrastructure/sshx/sshxtest"
)

func TestClient_Run_ExecutesCommands(t *testing.T) {
	t.Parallel()

	t.Run("when_arguments_contain_special_characters_then_they_arrive_unchanged", func(t *testing.T) {
		t.Parallel()

		// Given
		client := connectTest(t, sshxtest.New(t, nil), "root")
		args := []string{"a b", "it's", `d"q`, "$HOME", "`cmd`", "multi\nline", "a'b"}

		// When
		res, err := client.Run(context.Background(), append([]string{"printf", "%s\n"}, args...))

		// Then
		require.NoError(t, err)
		want := strings.Join(args, "\n") + "\n"
		assert.Equal(t, want, res.Output)
	})

	t.Run("when_the_command_succeeds_then_the_output_is_returned_without_error", func(t *testing.T) {
		t.Parallel()

		// Given
		client := connectTest(t, sshxtest.New(t, nil), "root")

		// When
		res, err := client.Run(context.Background(), []string{"echo", "hello"})

		// Then
		require.NoError(t, err)
		assert.Equal(t, 0, res.ExitCode)
		assert.Empty(t, res.Signal)
		assert.Equal(t, "hello\n", res.Output)
	})

	t.Run("when_the_command_exits_non_zero_then_the_error_carries_the_status_and_the_output", func(t *testing.T) {
		t.Parallel()

		// Given
		client := connectTest(t, sshxtest.New(t, nil), "root")

		// When
		res, err := client.Run(context.Background(), []string{"sh", "-c", "echo boom >&2; exit 3"})

		// Then
		require.Error(t, err)
		assert.Equal(t, 3, res.ExitCode)
		assert.ErrorContains(t, err, "status 3")
		assert.ErrorContains(t, err, "boom")
	})

	t.Run("when_the_context_is_already_canceled_then_the_command_is_canceled", func(t *testing.T) {
		t.Parallel()

		// Given
		client := connectTest(t, sshxtest.New(t, nil), "root")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		// When
		_, err := client.Run(ctx, []string{"sleep", "5"})

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "canceled")
	})
}

func TestClient_Run_HandlesUserPrivileges(t *testing.T) {
	t.Parallel()

	t.Run("when_the_user_is_root_then_the_command_runs_without_sudo", func(t *testing.T) {
		t.Parallel()

		// Given
		var seen string
		s := sshxtest.New(t, func(ctx context.Context, user, command string, stdin io.Reader, stdout, stderr io.Writer) sshxtest.Result {
			seen = command

			return sshxtest.ExecSession(ctx, user, command, stdin, stdout, stderr)
		})
		client := connectTest(t, s, "root")

		// When
		res, err := client.Run(context.Background(), []string{"echo", "direct"})

		// Then
		require.NoError(t, err)
		assert.Equal(t, "direct\n", res.Output)
		assert.Equal(t, "'echo' 'direct'", seen, "the command must run without sudo")
	})

	t.Run("when_the_user_is_not_root_then_the_command_is_raised_with_sudo", func(t *testing.T) {
		t.Parallel()

		// Given
		var seen string
		s := sshxtest.New(t, sudoSession(&seen))
		client := connectTest(t, s, "deploy")

		// When
		res, err := client.Run(context.Background(), []string{"echo", "raised"})

		// Then
		require.NoError(t, err)
		assert.Equal(t, "raised\n", res.Output)
		assert.True(t, strings.HasPrefix(seen, privilegePrefix), "the command must be prefixed with the privilege prefix")
	})

	t.Run("when_sudo_refuses_without_a_password_then_the_error_names_the_requirement", func(t *testing.T) {
		t.Parallel()

		// Given
		s := sshxtest.New(t, func(_ context.Context, _, _ string, _ io.Reader, _, stderr io.Writer) sshxtest.Result {
			_, _ = stderr.Write([]byte("sudo: a password is required"))

			return sshxtest.Result{Status: 1}
		})
		client := connectTest(t, s, "deploy")

		// When
		_, err := client.Run(context.Background(), []string{"id"})

		// Then
		require.ErrorIs(t, err, sshx.ErrRootAccessRequired)
		assert.ErrorContains(t, err, "root or passwordless sudo access is required")
	})

	t.Run("when_a_command_of_a_non_root_user_runs_as_the_user_then_it_has_no_sudo_prefix_while_others_keep_it", func(t *testing.T) {
		t.Parallel()

		// Given a handler that records every command it receives
		var seen []string
		record := func(ctx context.Context, user, command string, stdin io.Reader, stdout, stderr io.Writer) sshxtest.Result {
			seen = append(seen, command)

			return sshxtest.ExecSession(ctx, user, strings.TrimPrefix(command, privilegePrefix), stdin, stdout, stderr)
		}
		s := sshxtest.New(t, record)
		client := connectTest(t, s, "deploy")

		// When the installation command runs as the user and another command
		// runs raised
		_, userErr := client.RunAsUser(context.Background(), []string{"echo", "as the user"})
		_, raisedErr := client.Run(context.Background(), []string{"echo", "raised"})

		// Then
		require.NoError(t, userErr)
		require.NoError(t, raisedErr)
		require.Len(t, seen, 2)
		assert.Equal(t, "'echo' 'as the user'", seen[0], "the installation command must run as the user, without sudo")
		assert.True(t, strings.HasPrefix(seen[1], privilegePrefix), "every other command must still be raised with sudo")
	})
}

func TestClient_Run_WhenCommandEndsBySignal_ThenErrorNamesTheSignal(t *testing.T) {
	t.Parallel()

	// Given a server whose commands are killed after they start, so that the
	// local process dies by a signal and the server reports it
	s := sshxtest.New(t, killAfterStartSession(50*time.Millisecond))
	client := connectTest(t, s, "root")

	// When
	res, err := client.Run(context.Background(), []string{"sleep", "30"})

	// Then
	require.Error(t, err)
	assert.Equal(t, "KILL", res.Signal)
	assert.ErrorContains(t, err, "SIGKILL")
}

// killAfterStartSession returns a session function that starts the command
// with the local shell and kills it after the given delay, so that the
// process dies by a signal and the server reports an exit signal.
func killAfterStartSession(delay time.Duration) sshxtest.SessionFunc {
	return func(ctx context.Context, _, command string, stdin io.Reader, stdout, stderr io.Writer) sshxtest.Result {
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
		cmd.Stdin = stdin
		outBuf := &bytes.Buffer{}
		errBuf := &bytes.Buffer{}
		cmd.Stdout = outBuf
		cmd.Stderr = errBuf
		cmd.WaitDelay = 100 * time.Millisecond

		if err := cmd.Start(); err != nil {
			_, _ = stderr.Write([]byte(err.Error()))

			return sshxtest.Result{Status: 127}
		}

		time.Sleep(delay)
		_ = cmd.Process.Kill()

		res := sshxtest.Result{}
		if runErr := cmd.Wait(); runErr != nil {
			var exitErr *exec.ExitError
			if errors.As(runErr, &exitErr) {
				if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
					res.Signal = sshxtest.SignalName(status.Signal())
				} else {
					res.Status = exitErr.ExitCode()
				}
			}
		}

		_, _ = stdout.Write(outBuf.Bytes())
		_, _ = stderr.Write(errBuf.Bytes())

		return res
	}
}
