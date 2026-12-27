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

	"github.com/habaduday/haba-proxy/internal/infrastructure/sshx"
	"github.com/habaduday/haba-proxy/internal/infrastructure/sshx/sshxtest"
)

func TestRun_WhenArgumentsContainSpecialCharacters_ThenTheyArriveUnchanged(t *testing.T) {
	// Given
	client := connectTest(t, sshxtest.New(t, nil), "root")
	args := []string{"a b", "it's", `d"q`, "$HOME", "`cmd`", "multi\nline", "a'b"}

	// When
	res, err := client.Run(context.Background(), append([]string{"printf", "%s\n"}, args...))

	// Then
	require.NoError(t, err)
	want := strings.Join(args, "\n") + "\n"
	assert.Equal(t, want, res.Output)
}

func TestRun_WhenCommandSucceeds_ThenOutputAndNoError(t *testing.T) {
	// Given
	client := connectTest(t, sshxtest.New(t, nil), "root")

	// When
	res, err := client.Run(context.Background(), []string{"echo", "hello"})

	// Then
	require.NoError(t, err)
	assert.Equal(t, 0, res.ExitCode)
	assert.Empty(t, res.Signal)
	assert.Equal(t, "hello\n", res.Output)
}

func TestRun_WhenCommandExitsNonZero_ThenErrorCarriesStatusAndOutput(t *testing.T) {
	// Given
	client := connectTest(t, sshxtest.New(t, nil), "root")

	// When
	res, err := client.Run(context.Background(), []string{"sh", "-c", "echo boom >&2; exit 3"})

	// Then
	require.Error(t, err)
	assert.Equal(t, 3, res.ExitCode)
	assert.ErrorContains(t, err, "status 3")
	assert.ErrorContains(t, err, "boom")
}

func TestRun_WhenCommandEndsBySignal_ThenErrorNamesTheSignal(t *testing.T) {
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

func TestRun_WhenUserIsRoot_ThenCommandRunsDirectly(t *testing.T) {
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
}

func TestRun_WhenUserIsNotRoot_ThenCommandIsRaisedWithSudo(t *testing.T) {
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
}

func TestRun_WhenSudoRefusesWithoutPassword_ThenClearError(t *testing.T) {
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
}

func TestRun_WhenContextCancelledDuringCommand_ThenCommandCancelled(t *testing.T) {
	// Given
	client := connectTest(t, sshxtest.New(t, nil), "root")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// When
	_, err := client.Run(ctx, []string{"sleep", "5"})

	// Then
	require.Error(t, err)
	assert.ErrorContains(t, err, "canceled")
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
