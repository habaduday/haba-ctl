package domain_test

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-ctl/internal/domain"
)

type stubExecutor struct {
	execution domain.Execution
	err       error
	argv      []string
}

func (s *stubExecutor) Start(_ context.Context, argv ...string) (domain.Execution, error) {
	s.argv = append([]string(nil), argv...)
	return s.execution, s.err
}

func TestNewEchoOkOperation_RunsCommand(t *testing.T) {
	t.Parallel()

	t.Run("when_started_then_the_executor_execution_is_returned_with_the_echo_argv", func(t *testing.T) {
		t.Parallel()

		// Given
		execution := completedExecution("OK\n", 0)
		executor := &stubExecutor{execution: execution}
		op := domain.NewEchoOkOperation(executor)

		// When
		res, err := op.Run(context.Background())

		// Then
		require.NoError(t, err)
		assert.Same(t, execution, res)
		assert.Equal(t, []string{"echo", "OK"}, executor.argv)
		assert.Empty(t, op.Locks)

		outputBytes, readErr := io.ReadAll(res)
		require.NoError(t, readErr)
		require.NoError(t, res.Close())
		exitCode, err := res.Wait()
		require.NoError(t, err)
		assert.Equal(t, "OK\n", string(outputBytes))
		require.NotNil(t, exitCode)
		assert.Equal(t, 0, *exitCode)
	})

	t.Run("when_the_executor_fails_to_start_then_the_error_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		startErr := errors.New("command failed")
		executor := &stubExecutor{err: startErr}
		op := domain.NewEchoOkOperation(executor)

		// When
		execution, err := op.Run(context.Background())

		// Then
		assert.Nil(t, execution)
		assert.ErrorIs(t, err, startErr)
	})
}

func TestOperationCatalog_WhenDuplicateRegistered_ThenKeepsFirst(t *testing.T) {
	t.Parallel()

	// Given
	first := domain.Operation{Name: "dup", Locks: []string{"a"}}
	second := domain.Operation{Name: "dup", Locks: []string{"b"}}

	// When
	catalog := domain.NewOperationCatalog(first, second)
	op, ok := catalog.Get("dup")

	// Then
	require.True(t, ok)
	assert.Equal(t, []string{"a"}, op.Locks)
	assert.Equal(t, []string{"dup"}, catalog.Names())
}
