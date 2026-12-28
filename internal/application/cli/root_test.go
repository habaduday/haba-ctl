package cli_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-ctl/internal/application/cli"
	"github.com/habaduday/haba-ctl/internal/domain"
)

// failingCommand returns a command whose body always fails.
func failingCommand() *cobra.Command {
	return &cobra.Command{
		Use: "fail",
		RunE: func(cmd *cobra.Command, args []string) error {
			return errors.New("something broke")
		},
	}
}

// newTestRoot builds the root command with the given options and captures
// its output in buffers. It must be called inside every test or subtest:
// cli.Execute mutates the root command.
func newTestRoot(t *testing.T, opts cli.Options) (*cobra.Command, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()

	var stdout, stderr bytes.Buffer
	root := cli.NewRootCommand(opts)
	root.SetOut(&stdout)
	root.SetErr(&stderr)

	return root, &stdout, &stderr
}

func TestExecute_ReportsErrors(t *testing.T) {
	t.Parallel()

	t.Run("when_a_command_body_fails_then_a_plain_error_is_printed_on_stderr_without_usage", func(t *testing.T) {
		t.Parallel()

		// Given
		root, stdout, stderr := newTestRoot(t, cli.Options{})
		root.AddCommand(failingCommand())

		// When
		err := cli.Execute(root, []string{"fail"})

		// Then
		require.Error(t, err)
		assert.Equal(t, "something broke\n", stderr.String())
		assert.Empty(t, stdout.String())
		assert.NotContains(t, stderr.String(), "Usage:")
	})

	t.Run("when_the_flag_is_unknown_then_the_usage_is_shown", func(t *testing.T) {
		t.Parallel()

		// Given
		root, stdout, _ := newTestRoot(t, cli.Options{})
		root.AddCommand(failingCommand())

		// When
		err := cli.Execute(root, []string{"fail", "--no-such-flag"})

		// Then
		require.Error(t, err)
		assert.Contains(t, stdout.String(), "Usage:")
	})
}

func TestRoot_WhenVersionFlag_ThenVersionPrinted(t *testing.T) {
	t.Parallel()

	// Given
	root, stdout, stderr := newTestRoot(t, cli.Options{})

	// When
	err := cli.Execute(root, []string{"--version"})

	// Then
	require.NoError(t, err)
	assert.Equal(t, "habapm version "+domain.Version+"\n", stdout.String())
	assert.Empty(t, stderr.String())
}

func TestRoot_WhenBuilt_ThenAgentAndServerGroupsExist(t *testing.T) {
	t.Parallel()

	// Given
	root := cli.NewRootCommand(cli.Options{})

	// When
	names := make(map[string]bool, len(root.Commands()))
	for _, cmd := range root.Commands() {
		names[cmd.Name()] = true
	}

	// Then
	assert.True(t, names["agent"], "agent command group is missing")
	assert.True(t, names["server"], "server command group is missing")
}
