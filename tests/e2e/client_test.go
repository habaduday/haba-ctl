//go:build e2e

package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-ctl/internal/domain"
)

// rewriteServer replaces the entry of the run's server list, as the user's
// editor would.
func rewriteServer(t *testing.T, server domain.Server) {
	t.Helper()

	path := filepath.Join(configDir, "habapm", "config.json")
	data, err := os.ReadFile(path)
	require.NoError(t, err)

	var state struct {
		Servers []domain.Server `json:"servers"`
	}
	require.NoError(t, json.Unmarshal(data, &state))

	for i := range state.Servers {
		if state.Servers[i].Name == server.Name {
			state.Servers[i] = server
		}
	}

	rewritten, err := json.Marshal(state)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, rewritten, 0o600))
}

// TestAgentCommands_WhenStoredTokenIsWrong_ThenDeployAgainRestoresAccess
// shares the Docker Compose server and the habapm configuration directory
// with the other e2e tests, so it stays serial.
//
//nolint:paralleltest // shares the Docker Compose server and the habapm configuration directory with the other e2e tests
func TestAgentCommands_WhenStoredTokenIsWrong_ThenDeployAgainRestoresAccess(t *testing.T) {
	// Given a server with the agent installed
	ensureAgentInstalled(t)

	// When the token in the server list is replaced by another value
	stored := storedServer(t, serverName)
	stored.Token = "wrong-token"
	rewriteServer(t, stored)

	// Then the command reports the rejected token and suggests deploying
	// again
	stdout, stderr, exit := runHabapm("agent", "exec", "echo_ok")
	require.NotEqual(t, 0, exit)
	output := stdout + stderr
	assert.Contains(t, output, serverName)
	assert.Contains(t, output, "token was not accepted")
	assert.Contains(t, output, "habapm agent deploy "+serverName)

	// When the deployment runs again
	stdout2, stderr2, code2 := runHabapm("agent", "deploy", serverName)

	// Then access works again
	require.Equal(t, 0, code2, stdout2+stderr2)
	stdout3, _, code3 := runHabapm("agent", "exec", "echo_ok")
	require.Equal(t, 0, code3, stdout3)
	assert.Contains(t, stdout3, "OK")
}
