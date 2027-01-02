package cli_test

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-ctl/internal/application/cli"
)

func TestTerminalPasswordPrompt_WhenTheInputIsNotATerminal_ThenThePasswordIsCanceled(t *testing.T) {
	t.Parallel()

	// Given the standard input of a test is not a terminal
	out := &bytes.Buffer{}
	prompt := cli.NewTerminalPasswordPrompt(out)

	// When
	password, err := prompt.Ask("root", "192.0.2.10")

	// Then
	require.Error(t, err, "a password cannot be read without a terminal")
	assert.Empty(t, password)
	assert.Contains(t, out.String(), "Password for root@192.0.2.10: ", "the question goes to the error stream")
}
