//go:build e2e

package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// keyPairPath is the path of the key pair of habapm in the configuration
// directory of the run.
func keyPairPath() string {
	return filepath.Join(configDir, "habapm", "id_ed25519")
}

// passwordStateTest brings the server into the password state and the run
// into a fresh state, and restores the key state when the test ends.
func passwordStateTest(t *testing.T) {
	t.Helper()

	toPasswordState(t)
	t.Cleanup(func() { toKeyState(t) })
	forgetRunState(t)
	_ = os.Remove(keyPairPath())
}

// fingerprintAnswerPair is the answer to the fingerprint question.
func fingerprintAnswerPair() ptyAnswer {
	return ptyAnswer{marker: "[y/N]", answer: "y\n"}
}

// passwordAnswerPair is the answer to the password question.
func passwordAnswerPair(password string) ptyAnswer {
	return ptyAnswer{marker: "Password for root@", answer: password + "\n"}
}

// TestDeploy_WhenServerHasOnlyAPassword_ThenKeyIsInstalledAndAgentWorks
// shares the Docker Compose server and the habapm configuration directory
// with the other e2e tests, so it stays serial.
//
//nolint:paralleltest // shares the Docker Compose server and the habapm configuration directory with the other e2e tests
func TestDeploy_WhenServerHasOnlyAPassword_ThenKeyIsInstalledAndAgentWorks(t *testing.T) {
	// Given a server in the password state and an empty list
	passwordStateTest(t)

	// When the deployment confirms the fingerprint and types the password in
	// the pseudo-terminal
	out, code := runHabapmPTYAnswers(t, []ptyAnswer{
		fingerprintAnswerPair(),
		passwordAnswerPair(e2ePassword),
	}, "agent", "deploy", serverName, "--addr", habapmAddress(), "--user", "root")

	// Then the deployment succeeds and the password is not echoed
	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "OK")
	assert.NotContains(t, out, e2ePassword, "the password must not appear in the terminal output")

	// The key pair exists under the configuration directory of the run with
	// mode 0600 and is the key path of the entry.
	info, err := os.Stat(keyPairPath())
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	stored := storedServer(t, serverName)
	assert.Equal(t, keyPairPath(), stored.KeyPath)

	// The authorized keys of root hold the key habapm prints, exactly once,
	// owned by root with mode 0600.
	line, _, keyCode := runHabapm("key", "show")
	require.Equal(t, 0, keyCode)
	line = strings.TrimSpace(line)
	require.NotEmpty(t, line)
	stat, code2 := execServer(t, "stat -c '%U %a' /root/.ssh/authorized_keys")
	require.Equal(t, 0, code2)
	assert.Equal(t, "root 600\n", stat)
	count, code3 := execServer(t, "grep -cF '"+line+"' /root/.ssh/authorized_keys")
	require.Equal(t, 0, code3)
	assert.Equal(t, "1\n", count, "the key is installed exactly once")

	// The server list contains no password.
	data, readErr := os.ReadFile(filepath.Join(configDir, "habapm", "config.json"))
	require.NoError(t, readErr)
	assert.NotContains(t, string(data), e2ePassword)

	// A second deployment without a terminal asks nothing and succeeds.
	stdout, stderr, exit := runHabapm("agent", "deploy", serverName)
	require.Equal(t, 0, exit, stdout+stderr)
	assert.NotContains(t, stdout+stderr, "[y/N]")
	assert.NotContains(t, stdout+stderr, "Password for")
}

// TestDeploy_WhenPublicKeyWasChosenInAdvance_ThenNoPasswordIsAsked shares the
// Docker Compose server and the habapm configuration directory with the
// other e2e tests, so it stays serial.
//
//nolint:paralleltest // shares the Docker Compose server and the habapm configuration directory with the other e2e tests
func TestDeploy_WhenPublicKeyWasChosenInAdvance_ThenNoPasswordIsAsked(t *testing.T) {
	// Given a server whose authorized key is the public key of habapm, as a
	// provider's panel would have installed it when the server was created
	passwordStateTest(t)
	line, _, code := runHabapm("key", "show")
	require.Equal(t, 0, code)
	_, code = execServer(t, "mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%s\\n' '"+strings.TrimSpace(line)+"' > /root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys && printf 'PermitRootLogin prohibit-password\\n' > /etc/ssh/sshd_config.d/root.conf && systemctl restart ssh")
	require.Equal(t, 0, code)

	// When the deployment confirms the fingerprint only
	out, deployCode := runHabapmPTYAnswers(t, []ptyAnswer{
		fingerprintAnswerPair(),
	}, "agent", "deploy", serverName, "--addr", habapmAddress(), "--user", "root")

	// Then the deployment succeeds and no password is asked
	require.Equal(t, 0, deployCode, out)
	assert.Contains(t, out, "OK")
	assert.NotContains(t, out, "Password for")
}

// TestDeploy_WhenPasswordIsWrongOnce_ThenItIsAskedAgain shares the Docker
// Compose server and the habapm configuration directory with the other e2e
// tests, so it stays serial.
//
//nolint:paralleltest // shares the Docker Compose server and the habapm configuration directory with the other e2e tests
func TestDeploy_WhenPasswordIsWrongOnce_ThenItIsAskedAgain(t *testing.T) {
	// Given a server in the password state and an empty list
	passwordStateTest(t)

	// When the password is wrong once and then correct
	out, code := runHabapmPTYAnswers(t, []ptyAnswer{
		fingerprintAnswerPair(),
		passwordAnswerPair("wrong-password"),
		passwordAnswerPair(e2ePassword),
	}, "agent", "deploy", serverName, "--addr", habapmAddress(), "--user", "root")

	// Then the deployment succeeds
	require.Equal(t, 0, code, out)
	assert.Contains(t, out, "OK")
}

// TestDeploy_WhenPasswordIsWrongThreeTimes_ThenNothingIsInstalled shares the
// Docker Compose server and the habapm configuration directory with the
// other e2e tests, so it stays serial.
//
//nolint:paralleltest // shares the Docker Compose server and the habapm configuration directory with the other e2e tests
func TestDeploy_WhenPasswordIsWrongThreeTimes_ThenNothingIsInstalled(t *testing.T) {
	// Given a server in the password state and an empty list
	passwordStateTest(t)

	// When the password is wrong three times
	out, code := runHabapmPTYAnswers(t, []ptyAnswer{
		fingerprintAnswerPair(),
		passwordAnswerPair("wrong-password"),
		passwordAnswerPair("wrong-password"),
		passwordAnswerPair("wrong-password"),
	}, "agent", "deploy", serverName, "--addr", habapmAddress(), "--user", "root")

	// Then the deployment fails and reports the refused password
	require.NotEqual(t, 0, code, out)
	assert.Contains(t, out, "did not accept the password")

	// Nothing is installed on the server.
	_, statCode := execServer(t, "test -f /root/.ssh/authorized_keys")
	assert.NotEqual(t, 0, statCode, "no authorized keys file may be left on the server")

	// The server stays in the list with its pinned key and no token.
	stored := storedServer(t, serverName)
	assert.NotEmpty(t, stored.PinnedKey)
	assert.Empty(t, stored.Token)
}
