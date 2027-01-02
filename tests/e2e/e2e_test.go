//go:build e2e

// Package e2e runs the real habapm against a fresh server in a Docker
// container. It needs Docker and a built binary: make test-e2e prepares
// both.
package e2e

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/stretchr/testify/require"
	gossh "golang.org/x/crypto/ssh"

	"github.com/habaduday/haba-ctl/internal/domain"
)

var (
	// repoRoot is the root of the repository.
	repoRoot string
	// habapmBin is the binary the tests run.
	habapmBin string
	// composeFile is the compose file of the test server.
	composeFile string
	// composeProject is the compose project name, unique to the run.
	composeProject string
	// sshPort is the published SSH port of the server on the loopback
	// interface.
	sshPort int
	// privKeyPath is the SSH private key of the run.
	privKeyPath string
	// pubKeyLine is the matching public key line, passed to the server.
	pubKeyLine string
	// configDir is the empty configuration directory habapm uses.
	configDir string
	// homeDir is the empty home directory habapm uses.
	homeDir string
	// workDir is the temporary directory of the run, removed at the end.
	workDir string
)

func TestMain(m *testing.M) {
	locateRepo()
	habapmBin = filepath.Join(repoRoot, "bin", "habapm")
	composeFile = filepath.Join(repoRoot, "tests", "e2e", "compose.yaml")

	if _, err := os.Stat(habapmBin); err != nil {
		fmt.Fprintln(os.Stderr, "bin/habapm is missing; build it with make build-habapm before running the end-to-end tests")
		os.Exit(1)
	}

	var err error
	workDir, err = os.MkdirTemp("", "habapm-e2e-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to create the working directory: %v\n", err)
		os.Exit(1)
	}
	configDir = filepath.Join(workDir, "config")
	homeDir = filepath.Join(workDir, "home")
	for _, dir := range []string{configDir, homeDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			fmt.Fprintf(os.Stderr, "failed to create %s: %v\n", dir, err)
			os.Exit(1)
		}
	}

	privKeyPath, pubKeyLine, err = generateKey()
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to generate the test key: %v\n", err)
		os.Exit(1)
	}

	sshPort, err = freePort()
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to pick a port for the server: %v\n", err)
		os.Exit(1)
	}

	composeProject = fmt.Sprintf("habapm-e2e-%d-%d", os.Getpid(), time.Now().Unix())
	if err := startStack(); err != nil {
		fmt.Fprintf(os.Stderr, "failed to start the test server: %v\n", err)
		_ = stopStack()
		_ = os.RemoveAll(workDir)
		os.Exit(1)
	}

	code := m.Run()

	if err := stopStack(); err != nil {
		fmt.Fprintf(os.Stderr, "failed to remove the test server: %v\n", err)
		code = 1
	}
	if err := os.RemoveAll(workDir); err != nil {
		fmt.Fprintf(os.Stderr, "failed to remove %s: %v\n", workDir, err)
		code = 1
	}

	os.Exit(code)
}

// locateRepo finds the repository root relative to this file.
func locateRepo() {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		fmt.Fprintln(os.Stderr, "cannot locate the repository root")
		os.Exit(1)
	}

	repoRoot = filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

// generateKey creates the ed25519 key pair of the run and stores the private
// key in the working directory.
func generateKey() (string, string, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}

	block, err := gossh.MarshalPrivateKey(priv, "habapm e2e")
	if err != nil {
		return "", "", err
	}

	path := filepath.Join(workDir, "id_ed25519")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		return "", "", err
	}

	signer, err := gossh.NewSignerFromKey(priv)
	if err != nil {
		return "", "", err
	}

	pubLine := strings.TrimSpace(string(gossh.MarshalAuthorizedKey(signer.PublicKey())))

	return path, pubLine, nil
}

// freePort returns a port on the loopback interface that is free now.
func freePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}

	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()

	return port, nil
}

// composeEnv is the environment of the compose commands of this run.
func composeEnv() []string {
	return append(os.Environ(),
		"E2E_SSH_PUBKEY="+pubKeyLine,
		fmt.Sprintf("E2E_SSH_PORT=%d", sshPort),
	)
}

// compose runs one compose command for the project of this run.
func compose(t *testing.T, args ...string) {
	t.Helper()

	cmd := exec.Command("docker", append([]string{
		"compose", "-p", composeProject, "-f", composeFile,
	}, args...)...)
	cmd.Env = composeEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("docker compose %s failed: %v: %s", strings.Join(args, " "), err, out)
	}
}

// startStack builds and starts the test server and waits for sshd.
func startStack() error {
	cmd := exec.Command("docker", append([]string{
		"compose", "-p", composeProject, "-f", composeFile,
	}, "up", "-d", "--build", "--wait")...)
	cmd.Env = composeEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker compose up: %w: %s", err, out)
	}

	return nil
}

// stopStack removes the test server and everything it left behind.
func stopStack() error {
	cmd := exec.Command("docker", append([]string{
		"compose", "-p", composeProject, "-f", composeFile,
	}, "down", "--volumes", "--remove-orphans")...)
	cmd.Env = composeEnv()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker compose down: %w: %s", err, out)
	}

	return nil
}

// habapmEnv is the environment of the habapm processes of this run: the
// configuration and home directories of the user are never touched.
func habapmEnv() []string {
	filtered := make([]string, 0, len(os.Environ()))
	for _, entry := range os.Environ() {
		name, _, ok := strings.Cut(entry, "=")
		if ok && (name == "XDG_CONFIG_HOME" || name == "HOME" || name == "APPDATA") {
			continue
		}

		filtered = append(filtered, entry)
	}

	return append(filtered,
		"XDG_CONFIG_HOME="+configDir,
		"HOME="+homeDir,
		"APPDATA="+homeDir,
	)
}

// habapmAddress is the address of the server for the habapm commands.
func habapmAddress() string {
	return fmt.Sprintf("127.0.0.1:%d", sshPort)
}

// exitCodeOf reports the exit code of a finished command.
func exitCodeOf(err error) int {
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	if err != nil {
		return 1
	}

	return 0
}

// runHabapm runs bin/habapm with the empty configuration directory of the
// run and reports its streams and exit code.
func runHabapm(args ...string) (string, string, int) {
	cmd := exec.Command(habapmBin, args...)
	cmd.Env = habapmEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()

	return stdout.String(), stderr.String(), exitCodeOf(err)
}

// ptyAnswer is one question the terminal answers: when the marker appears in
// the output, the answer is typed.
type ptyAnswer struct {
	marker string
	answer string
	done   bool
}

// runHabapmPTYAnswers runs bin/habapm in a pseudo-terminal and types each
// answer as soon as its marker appears in the output. The answers fire in
// order, one per pass, so a marker that repeats asks for the next answer.
func runHabapmPTYAnswers(t *testing.T, answers []ptyAnswer, args ...string) (string, int) {
	t.Helper()

	cmd := exec.Command(habapmBin, args...)
	cmd.Env = habapmEnv()
	session, err := pty.Start(cmd)
	require.NoError(t, err)
	defer func() { _ = session.Close() }()

	var out bytes.Buffer
	buf := make([]byte, 4096)
	for {
		n, readErr := session.Read(buf)
		if n > 0 {
			out.Write(buf[:n])
			for i := range answers {
				if answers[i].done {
					continue
				}
				if strings.Contains(out.String(), answers[i].marker) {
					answers[i].done = true
					_, _ = session.Write([]byte(answers[i].answer))
					break
				}
			}
		}
		if readErr != nil {
			break
		}
	}

	// The read ends with an error when the child closes its side of the
	// terminal.
	code := exitCodeOf(cmd.Wait())

	return out.String(), code
}

// runHabapmPTY runs bin/habapm in a pseudo-terminal and types the input as
// soon as the fingerprint prompt appears.
func runHabapmPTY(t *testing.T, input string, args ...string) (string, int) {
	t.Helper()

	return runHabapmPTYAnswers(t, []ptyAnswer{{marker: "[y/N]", answer: input}}, args...)
}

// execServer runs a command on the server through docker compose exec, so
// that the assertions do not depend on the code under test.
func execServer(t *testing.T, command string) (string, int) {
	t.Helper()

	cmd := exec.Command("docker", append([]string{
		"compose", "-p", composeProject, "-f", composeFile,
	}, "exec", "-T", "server", "/bin/sh", "-c", command)...)
	cmd.Env = composeEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		t.Fatalf("server command %q failed: %v: %s", command, err, stderr.String())
	}

	return stdout.String(), exitCodeOf(err)
}

// rebuildServer replaces the server: down followed by up is a rebuilt
// server with new host keys.
func rebuildServer(t *testing.T) {
	t.Helper()

	compose(t, "down", "--volumes", "--remove-orphans")
	compose(t, "up", "-d", "--wait")
}

// e2ePassword is the root password of the password state.
const e2ePassword = "e2e-password"

// toPasswordState switches the running server to a fresh VPS with a root
// password and no key: password login is allowed and the authorized key is
// removed. Every test that switches the server restores the key state when
// it ends.
func toPasswordState(t *testing.T) {
	t.Helper()

	_, code := execServer(t, "echo 'root:"+e2ePassword+"' | chpasswd")
	require.Equal(t, 0, code)
	_, code = execServer(t, "printf 'PermitRootLogin yes\\n' > /etc/ssh/sshd_config.d/root.conf && rm -f /root/.ssh/authorized_keys && systemctl restart ssh")
	require.Equal(t, 0, code)
}

// toKeyState switches the running server back to the key state the stack
// starts in: root signs in with the key of the run and never with a
// password.
func toKeyState(t *testing.T) {
	t.Helper()

	_, code := execServer(t, "printf 'PermitRootLogin prohibit-password\\n' > /etc/ssh/sshd_config.d/root.conf && mkdir -p /root/.ssh && chmod 700 /root/.ssh && printf '%s\\n' \"$E2E_SSH_PUBKEY\" > /root/.ssh/authorized_keys && chmod 600 /root/.ssh/authorized_keys && systemctl restart ssh")
	require.Equal(t, 0, code)
}

// restartServer reboots the server: the container and its file system are
// kept and systemd starts again.
func restartServer(t *testing.T) {
	t.Helper()

	compose(t, "restart")
	compose(t, "up", "-d", "--wait")
}

// serverList is the server list file habapm wrote during the run.
func serverList(t *testing.T) []domain.Server {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(configDir, "habapm", "config.json"))
	require.NoError(t, err)

	var state struct {
		Servers []domain.Server `json:"servers"`
	}
	require.NoError(t, json.Unmarshal(data, &state))

	return state.Servers
}

// storedServer returns the entry habapm stored under the given name.
func storedServer(t *testing.T, name string) domain.Server {
	t.Helper()

	for _, server := range serverList(t) {
		if server.Name == name {
			return server
		}
	}

	t.Fatalf("server %s is not in the server list", name)

	return domain.Server{}
}

// agentAnswers reports whether the agent on the server answers echo_ok.
func agentAnswers() bool {
	_, _, code := runHabapm("agent", "exec", "echo_ok")

	return code == 0
}

// ensureAgentInstalled brings the server to the state with the agent
// installed, deploying it once if needed.
func ensureAgentInstalled(t *testing.T) {
	t.Helper()

	if agentAnswers() {
		return
	}

	// The knowledge of a rebuilt server would block the connection, so the
	// deployment starts from an empty list.
	_ = os.Remove(filepath.Join(configDir, "habapm", "config.json"))

	out, code := runHabapmPTY(t, "y\n", "agent", "deploy", serverName,
		"--addr", habapmAddress(), "--user", "root", "--key", privKeyPath)
	require.Equal(t, 0, code, "the deployment failed: %s", out)
}
