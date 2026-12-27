//go:build e2e

package e2e

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-ctl/internal/agentbin"
	"github.com/habaduday/haba-ctl/internal/application/deploy"
	"github.com/habaduday/haba-ctl/internal/domain"
)

// serverName is the name of the server in the list of the run.
const serverName = "srv-1"

// forgetRunState resets what habapm knows, for a deployment to a fresh
// server.
func forgetRunState(t *testing.T) {
	t.Helper()

	// A run that has not deployed yet has no list to forget.
	_ = os.Remove(filepath.Join(configDir, "habapm", "config.json"))
}

// waitForAgent waits until the agent on the server answers echo_ok and fails
// the test when it does not answer within the timeout.
func waitForAgent(t *testing.T, timeout time.Duration) {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for {
		stdout, _, exit := runHabapm("agent", "exec", "echo_ok")
		if exit == 0 && strings.Contains(stdout, "OK") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the agent did not answer within %s", timeout)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// TestDeploy_WhenFreshServer_ThenAgentIsInstalledAndWorks shares the Docker
// Compose server and the habapm configuration directory with the other e2e
// tests, so it stays serial.
//
//nolint:paralleltest // shares the Docker Compose server and the habapm configuration directory with the other e2e tests
func TestDeploy_WhenFreshServer_ThenAgentIsInstalledAndWorks(t *testing.T) {
	// Given a fresh server
	rebuildServer(t)
	forgetRunState(t)

	// When the deployment accepts the fingerprint in the pseudo-terminal
	out, code := runHabapmPTY(t, "y\n", "agent", "deploy", serverName,
		"--addr", habapmAddress(), "--user", "root", "--key", privKeyPath)

	// Then
	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "OK")

	stored := storedServer(t, serverName)

	// The binary on the server is owned by root with mode 0755.
	owner, code1 := execServer(t, "stat -c '%U %a' /usr/local/bin/habapa")
	require.Equal(t, 0, code1)
	assert.Equal(t, "root 755\n", owner)

	// The environment file is owned by root with mode 0600 and holds the
	// token from the server list.
	envStat, code2 := execServer(t, "stat -c '%U %a' /etc/habapa/agent.env")
	require.Equal(t, 0, code2)
	assert.Equal(t, "root 600\n", envStat)
	env, code3 := execServer(t, "cat /etc/habapa/agent.env")
	require.Equal(t, 0, code3)
	assert.Contains(t, env, "HABAPA_LISTEN_ADDR=127.0.0.1:7700")
	assert.Contains(t, env, "HABAPA_API_TOKEN="+stored.Token)

	// The unit file equals the text from the design.
	unit, code4 := execServer(t, "cat /etc/systemd/system/habapa.service")
	require.Equal(t, 0, code4)
	assert.Equal(t, deploy.UnitText, unit)

	// The service is enabled and active.
	enabled, code5 := execServer(t, "systemctl is-enabled habapa")
	require.Equal(t, 0, code5)
	assert.Equal(t, "enabled\n", enabled)
	active, code6 := execServer(t, "systemctl is-active habapa")
	require.Equal(t, 0, code6)
	assert.Equal(t, "active\n", active)

	// The agent listens on 127.0.0.1:7700 and on no other address.
	listen, code7 := execServer(t, "ss -tln")
	require.Equal(t, 0, code7)
	assert.Contains(t, listen, "127.0.0.1:7700")
	assert.NotContains(t, listen, "0.0.0.0:7700")
	assert.NotContains(t, listen, "[::]:7700")
	assert.NotContains(t, listen, "*:7700")

	// The agent works.
	stdout, _, code8 := runHabapm("agent", "exec", "echo_ok")
	require.Equal(t, 0, code8, stdout)
	assert.Equal(t, "OK\n", stdout)
	status, _, code9 := runHabapm("agent", "status")
	require.Equal(t, 0, code9, status)
	assert.Contains(t, status, domain.Version)
	assert.Contains(t, status, "echo_ok")
}

// TestDeploy_WhenRunAgain_ThenBinaryIsReplacedAndTokenKept shares the Docker
// Compose server and the habapm configuration directory with the other e2e
// tests, so it stays serial.
//
//nolint:paralleltest // shares the Docker Compose server and the habapm configuration directory with the other e2e tests
func TestDeploy_WhenRunAgain_ThenBinaryIsReplacedAndTokenKept(t *testing.T) {
	// Given a server with the agent installed
	ensureAgentInstalled(t)
	previousToken := storedServer(t, serverName).Token

	// A file that is not the agent sits at the destination. The service is
	// stopped first, because a running program cannot be overwritten in
	// place.
	_, stopCode := execServer(t, "systemctl stop habapa")
	require.Equal(t, 0, stopCode)
	_, code := execServer(t, "echo not-an-agent > /usr/local/bin/habapa")
	require.Equal(t, 0, code)

	// When the deployment runs again with no connection flags and no
	// terminal
	stdout, stderr, exit := runHabapm("agent", "deploy", serverName)

	// Then
	require.Equal(t, 0, exit, stdout+stderr)
	assert.NotContains(t, stdout+stderr, "[y/N]", "nothing was prompted")

	// The embedded binary is on the server again.
	sum, code2 := execServer(t, "sha256sum /usr/local/bin/habapa")
	require.Equal(t, 0, code2)
	assert.Equal(t, embeddedSHA256(t), strings.Fields(sum)[0])

	// The token is unchanged in the list and in the file.
	kept := storedServer(t, serverName)
	require.Equal(t, previousToken, kept.Token)
	env, code3 := execServer(t, "cat /etc/habapa/agent.env")
	require.Equal(t, 0, code3)
	assert.Contains(t, env, "HABAPA_API_TOKEN="+previousToken)

	// The agent is running.
	stdout2, _, code4 := runHabapm("agent", "exec", "echo_ok")
	require.Equal(t, 0, code4, stdout2)
	assert.Equal(t, "OK\n", stdout2)
}

// TestAgentService_KeepsTheAgentRunning shares the Docker Compose server and
// the habapm configuration directory with the other e2e tests, so it stays
// serial.
//
//nolint:paralleltest // shares the Docker Compose server and the habapm configuration directory with the other e2e tests
func TestAgentService_KeepsTheAgentRunning(t *testing.T) {
	// Given a server with the agent installed
	ensureAgentInstalled(t)

	t.Run("when_the_agent_is_killed_then_systemd_restarts_it", func(t *testing.T) {
		// When the agent process is killed
		_, code := execServer(t, "systemctl kill -s SIGKILL habapa")
		require.Equal(t, 0, code)

		// Then it answers again within ten seconds, without a deployment
		waitForAgent(t, 10*time.Second)
	})

	t.Run("when_the_server_reboots_then_the_agent_starts_by_itself", func(t *testing.T) {
		// When the server reboots
		restartServer(t)

		// Then the agent starts by itself, without a new deployment
		waitForAgent(t, 30*time.Second)
	})
}

// embeddedSHA256 is the checksum of the embedded agent binary for the host
// architecture of the test server.
func embeddedSHA256(t *testing.T) string {
	t.Helper()

	binary, err := agentbin.AgentForArch("amd64")
	require.NoError(t, err)
	gz, err := gzip.NewReader(bytes.NewReader(binary.Data))
	require.NoError(t, err)
	raw, err := io.ReadAll(gz)
	require.NoError(t, err)
	sum := sha256.Sum256(raw)

	return hex.EncodeToString(sum[:])
}
