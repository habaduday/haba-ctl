package command_test

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-ctl/internal/domain"
	"github.com/habaduday/haba-ctl/internal/infrastructure/command"
)

func runCommand(t *testing.T, ctx context.Context, executor *command.Executor, argv ...string) (string, *int, error) {
	t.Helper()
	execution, err := executor.Start(ctx, argv...)
	if err != nil {
		return "", nil, err
	}

	output, readErr := io.ReadAll(execution)
	require.NoError(t, readErr)
	exitCode, waitErr := execution.Wait()
	require.NoError(t, execution.Close())
	return string(output), exitCode, waitErr
}

// startSleepingChild starts a command that sleeps in a background child for 30
// seconds and returns the execution and the pid of that child. The caller is
// responsible for canceling the context or closing the execution.
func startSleepingChild(t *testing.T, executor *command.Executor, ctx context.Context) (domain.Execution, int) {
	t.Helper()

	pidFile := filepath.Join(t.TempDir(), "child.pid")
	execution, err := executor.Start(ctx, "sh", "-c", "sleep 30 & echo $! > "+pidFile+"; wait")
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		data, readErr := os.ReadFile(pidFile)
		_, parseErr := strconv.Atoi(strings.TrimSpace(string(data)))
		return readErr == nil && parseErr == nil
	}, 2*time.Second, 20*time.Millisecond)

	pidData, err := os.ReadFile(pidFile)
	require.NoError(t, err)
	childPID, err := strconv.Atoi(strings.TrimSpace(string(pidData)))
	require.NoError(t, err)

	return execution, childPID
}

func TestExecutor_Start_ReportsOutputAndExitCode(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name       string
		argv       []string
		wantOutput string
		wantCode   int
	}{
		{
			name:       "when_the_command_succeeds_then_its_output_and_zero_exit_code_are_reported",
			argv:       []string{"echo", "OK"},
			wantOutput: "OK\n",
			wantCode:   0,
		},
		{
			name:       "when_the_command_exits_non_zero_then_its_exit_code_and_output_are_reported",
			argv:       []string{"sh", "-c", "echo boom; exit 3"},
			wantOutput: "boom\n",
			wantCode:   3,
		},
		{
			name:       "when_an_argument_contains_shell_syntax_then_it_is_passed_unchanged",
			argv:       []string{"printf", "%s", "a;b|c$(echo nope)&&d"},
			wantOutput: "a;b|c$(echo nope)&&d",
			wantCode:   0,
		},
		{
			name:       "when_output_arrives_on_both_streams_then_the_streams_are_combined",
			argv:       []string{"sh", "-c", "echo out; echo err >&2"},
			wantOutput: "out\nerr\n",
			wantCode:   0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// Given
			executor := command.New(command.Options{})

			// When
			output, exitCode, err := runCommand(t, context.Background(), executor, tt.argv...)

			// Then
			require.NoError(t, err)
			require.NotNil(t, exitCode)
			assert.Equal(t, tt.wantCode, *exitCode)
			assert.Equal(t, tt.wantOutput, output)
		})
	}
}

func TestExecutor_Start_StreamsOutputBeforeCompletion(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		payload string
	}{
		{name: "when_the_process_runs_then_its_output_is_available_before_completion", payload: "ready"},
		{name: "when_the_output_is_large_then_it_streams_without_buffering", payload: "0123456789abcdef"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// Given
			executor := command.New(command.Options{Timeout: 30 * time.Second})
			execution, err := executor.Start(context.Background(), "sh", "-c", "printf "+tt.payload+"; sleep 30")
			require.NoError(t, err)

			// When: read the payload while the command is still running.
			output := make([]byte, len(tt.payload))
			_, err = io.ReadFull(execution, output)

			// Then
			require.NoError(t, err)
			assert.Equal(t, tt.payload, string(output))
			require.NoError(t, execution.Close())
			_, waitErr := execution.Wait()
			assert.ErrorIs(t, waitErr, context.Canceled)
		})
	}
}

func TestExecutor_Start_WhenProgramMissing_ThenReturnsErrorNamingProgram(t *testing.T) {
	t.Parallel()

	// Given
	executor := command.New(command.Options{})

	// When
	execution, err := executor.Start(context.Background(), "habapa-definitely-missing-program")

	// Then
	assert.Nil(t, execution)
	require.Error(t, err)
	assert.ErrorIs(t, err, exec.ErrNotFound)
	assert.Contains(t, err.Error(), "habapa-definitely-missing-program")
}

func TestExecutor_Start_WhenCanceled_ThenStopsChildProcess(t *testing.T) {
	t.Parallel()

	// Given
	executor := command.New(command.Options{})
	ctx, cancel := context.WithCancel(context.Background())
	execution, childPID := startSleepingChild(t, executor, ctx)

	outputDone := make(chan error, 1)
	go func() {
		_, readErr := io.Copy(io.Discard, execution)
		outputDone <- readErr
	}()

	// When
	cancel()
	require.NoError(t, <-outputDone)
	_, waitErr := execution.Wait()

	// Then
	require.Error(t, waitErr)
	assert.ErrorIs(t, waitErr, context.Canceled)
	require.NoError(t, execution.Close())
	require.Eventually(t, func() bool {
		return syscall.Kill(childPID, 0) == syscall.ESRCH
	}, 2*time.Second, 20*time.Millisecond)
}

func TestExecutor_Start_WhenTimeoutExceeded_ThenReturnsTimeoutError(t *testing.T) {
	t.Parallel()

	// Given
	executor := command.New(command.Options{Timeout: 100 * time.Millisecond})

	// When
	start := time.Now()
	output, exitCode, err := runCommand(t, context.Background(), executor, "sleep", "5")

	// Then
	require.Error(t, err)
	assert.ErrorIs(t, err, command.ErrTimeout)
	assert.Less(t, time.Since(start), 2*time.Second)
	assert.Nil(t, exitCode)
	assert.Empty(t, output)
}

func TestExecutor_Start_WhenClosedBeforeCompletion_ThenStopsChildProcess(t *testing.T) {
	t.Parallel()

	// Given
	executor := command.New(command.Options{Timeout: 30 * time.Second})
	execution, childPID := startSleepingChild(t, executor, context.Background())

	// When
	require.NoError(t, execution.Close())
	_, waitErr := execution.Wait()

	// Then
	assert.ErrorIs(t, waitErr, context.Canceled)
	require.Eventually(t, func() bool {
		return syscall.Kill(childPID, 0) == syscall.ESRCH
	}, 2*time.Second, 20*time.Millisecond)
}

func TestExecutor_Start_WhenProcessKilledBySignal_ThenReturnsAbnormalTerminationError(t *testing.T) {
	t.Parallel()

	// Given
	executor := command.New(command.Options{Timeout: 30 * time.Second})

	// When
	output, exitCode, err := runCommand(t, context.Background(), executor, "sh", "-c", "echo before; kill -TERM $$")

	// Then
	require.Error(t, err)
	assert.ErrorIs(t, err, command.ErrAbnormalTermination)
	require.NotNil(t, exitCode)
	assert.Negative(t, *exitCode)
	assert.Contains(t, output, "before")
}

func TestExecutor_Start_WhenCalledTwiceAfterCompletion_ThenReturnsSameResult(t *testing.T) {
	t.Parallel()

	// Given
	executor := command.New(command.Options{})
	execution, err := executor.Start(context.Background(), "echo", "OK")
	require.NoError(t, err)
	_, err = io.Copy(io.Discard, execution)
	require.NoError(t, err)
	firstCode, firstErr := execution.Wait()

	// When
	secondCode, secondErr := execution.Wait()
	require.NoError(t, execution.Close())
	require.NoError(t, execution.Close())

	// Then
	assert.Equal(t, firstCode, secondCode)
	assert.Equal(t, firstErr, secondErr)
}
