package cli_test

import (
	"bytes"
	"errors"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-proxy/internal/application/cli"
	"github.com/habaduday/haba-proxy/internal/domain"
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

func TestExecute_WhenCommandFails_ThenPlainErrorOnStderrAndNoUsage(t *testing.T) {
	// Given
	var stdout, stderr bytes.Buffer
	root := cli.NewRootCommand(cli.Options{})
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.AddCommand(failingCommand())

	// When
	err := cli.Execute(root, []string{"fail"})

	// Then
	require.Error(t, err)
	assert.Equal(t, "something broke\n", stderr.String())
	assert.Empty(t, stdout.String())
	assert.NotContains(t, stderr.String(), "Usage:")
}

func TestExecute_WhenFlagIsUnknown_ThenUsageShown(t *testing.T) {
	// Given
	var stdout, stderr bytes.Buffer
	root := cli.NewRootCommand(cli.Options{})
	root.SetOut(&stdout)
	root.SetErr(&stderr)
	root.AddCommand(failingCommand())

	// When
	err := cli.Execute(root, []string{"fail", "--no-such-flag"})

	// Then
	require.Error(t, err)
	assert.Contains(t, stdout.String(), "Usage:")
}

func TestRoot_WhenVersionFlag_ThenVersionPrinted(t *testing.T) {
	// Given
	var stdout, stderr bytes.Buffer
	root := cli.NewRootCommand(cli.Options{})
	root.SetOut(&stdout)
	root.SetErr(&stderr)

	// When
	err := cli.Execute(root, []string{"--version"})

	// Then
	require.NoError(t, err)
	assert.Equal(t, "habapm version "+domain.Version+"\n", stdout.String())
	assert.Empty(t, stderr.String())
}

func TestRoot_WhenBuilt_ThenAgentAndServerGroupsExist(t *testing.T) {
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
