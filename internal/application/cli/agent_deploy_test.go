package cli_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-proxy/internal/application/agentclient"
	"github.com/habaduday/haba-proxy/internal/application/agentclient/gen"
	"github.com/habaduday/haba-proxy/internal/application/cli"
	"github.com/habaduday/haba-proxy/internal/domain"
	"github.com/habaduday/haba-proxy/internal/infrastructure/inventory"
	"github.com/habaduday/haba-proxy/internal/infrastructure/sshx"
)

// deployRunner implements deploy.Runner, records what a deployment did and
// answers commands with scripted output.
type deployRunner struct {
	mu        sync.Mutex
	responses map[string]string
	failOn    string
	runs      [][]string
	uploads   []string
}

func (r *deployRunner) Run(_ context.Context, argv []string) (domain.RunResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.runs = append(r.runs, argv)

	joined := strings.Join(argv, " ")
	if r.failOn == joined {
		return domain.RunResult{}, errors.New("the command failed")
	}

	if out, ok := r.responses[joined]; ok {
		return domain.RunResult{Output: out}, nil
	}

	return domain.RunResult{}, nil
}

func (r *deployRunner) Upload(_ context.Context, content io.Reader, _ int64, dest, _ string, _ os.FileMode) error {
	_, _ = io.Copy(io.Discard, content)

	r.mu.Lock()
	defer r.mu.Unlock()

	r.uploads = append(r.uploads, dest)

	return nil
}

func (r *deployRunner) runNames() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	names := make([]string, len(r.runs))
	for i, argv := range r.runs {
		names[i] = strings.Join(argv, " ")
	}

	return names
}

// deployAgent implements agentclient.Agent and records the token it got.
type deployAgent struct {
	token string
}

func (a *deployAgent) CheckVersion(context.Context, bool) error {
	return nil
}

func (a *deployAgent) Info(context.Context) (*gen.Info, error) {
	return &gen.Info{
		Version:    domain.Version,
		Hostname:   "srv-1",
		Os:         "linux",
		Arch:       "amd64",
		Operations: []gen.Operation{{Name: "echo_ok"}},
	}, nil
}

func (a *deployAgent) StartOperation(context.Context, string) (*gen.Job, error) {
	return &gen.Job{ID: "job-1", Status: gen.JobStatusSucceeded, ExitCode: gen.NewOptNilInt(0)}, nil
}

func (a *deployAgent) Wait(_ context.Context, _ string, out io.Writer) (*gen.Job, error) {
	_, _ = io.WriteString(out, "OK\n")

	return &gen.Job{ID: "job-1", Status: gen.JobStatusSucceeded, ExitCode: gen.NewOptNilInt(0)}, nil
}

func (a *deployAgent) Cancel(context.Context, string) (*gen.Job, error) {
	return &gen.Job{ID: "job-1", Status: gen.JobStatusCanceled}, nil
}

// deploySessionOpts builds the command options around a fake session.
func deploySessionOpts(inv domain.Inventory, runner *deployRunner, agent *deployAgent) cli.Options {
	return cli.Options{
		NewInventory: func() (domain.Inventory, error) { return inv, nil },
		NewSession: func(_ context.Context, server domain.Server, save func(pinnedKey string) error, _ sshx.FingerprintPrompt) (*cli.Session, error) {
			if save != nil {
				_ = save("ssh-ed25519 AAAA pinned")
			}

			return &cli.Session{
				Runner: runner,
				NewAgent: func(token string) (agentclient.Agent, error) {
					agent.token = token

					return agent, nil
				},
				Close: func() error { return nil },
			}, nil
		},
	}
}

// supportedResponses makes the fake runner answer like a supported server.
func supportedResponses() map[string]string {
	return map[string]string{
		"uname -s":                    "Linux\n",
		"test -d /run/systemd/system": "",
		"uname -m":                    "x86_64\n",
	}
}

// customAgentBin writes a small uncompressed agent binary and returns its
// path, so that the tests need no embedded binaries: the CLI has no seam for
// the binary source, and these tests are about the server list, not about
// the binary.
func customAgentBin(t *testing.T) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "habapa")
	require.NoError(t, os.WriteFile(path, []byte("custom agent binary"), 0o755))

	return path
}

func TestAgentDeploy_WhenNewServer_ThenAddedToInventoryAndDeployed(t *testing.T) {
	// Given
	var stdout, stderr bytes.Buffer
	inv := inventory.New(filepath.Join(t.TempDir(), "config.json"))
	runner := &deployRunner{responses: supportedResponses()}
	agent := &deployAgent{}
	opts := deploySessionOpts(inv, runner, agent)
	root := cli.NewRootCommand(opts)
	root.SetOut(&stdout)
	root.SetErr(&stderr)

	// When
	err := cli.Execute(root, []string{
		"agent", "deploy", "srv-1",
		"--addr", "192.0.2.10:2222",
		"--user", "root",
		"--key", "/keys/srv-1",
		"--agent-bin", customAgentBin(t),
	})

	// Then
	require.NoError(t, err)

	stored, getErr := inv.Get(context.Background(), "srv-1")
	require.NoError(t, getErr)
	assert.Equal(t, "192.0.2.10", stored.Address)
	assert.Equal(t, 2222, stored.Port)
	assert.Equal(t, "root", stored.User)
	assert.Equal(t, "/keys/srv-1", stored.KeyPath)
	assert.Equal(t, "ssh-ed25519 AAAA pinned", stored.PinnedKey, "the confirmed key is pinned")
	require.NotEmpty(t, stored.Token, "the generated token is stored")
	assert.Equal(t, stored.Token, agent.token, "the agent received the stored token")

	assert.Contains(t, stdout.String(), "OK")
	assert.Contains(t, runner.runNames(), "uname -s")
}

func TestAgentDeploy_WhenKnownServer_ThenStoredSettingsUsedAndTokenKept(t *testing.T) {
	// Given
	var stdout, stderr bytes.Buffer
	inv := inventory.New(filepath.Join(t.TempDir(), "config.json"))
	ctx := context.Background()
	require.NoError(t, inv.Add(ctx, domain.Server{
		Name:      "srv-1",
		Address:   "192.0.2.10",
		Port:      22,
		User:      "root",
		KeyPath:   "/keys/srv-1",
		PinnedKey: "ssh-ed25519 AAAA stored",
		Token:     "stored-token",
	}))
	runner := &deployRunner{responses: supportedResponses()}
	agent := &deployAgent{}
	var opened domain.Server
	opts := cli.Options{
		NewInventory: func() (domain.Inventory, error) { return inv, nil },
		NewSession: func(_ context.Context, server domain.Server, _ func(pinnedKey string) error, _ sshx.FingerprintPrompt) (*cli.Session, error) {
			opened = server

			return &cli.Session{
				Runner: runner,
				NewAgent: func(token string) (agentclient.Agent, error) {
					agent.token = token

					return agent, nil
				},
				Close: func() error { return nil },
			}, nil
		},
	}
	root := cli.NewRootCommand(opts)
	root.SetOut(&stdout)
	root.SetErr(&stderr)

	// When
	err := cli.Execute(root, []string{"agent", "deploy", "srv-1", "--agent-bin", customAgentBin(t)})

	// Then
	require.NoError(t, err)
	assert.Equal(t, "192.0.2.10", opened.Address)
	assert.Equal(t, "root", opened.User)
	assert.Equal(t, "stored-token", agent.token, "the stored token is kept")

	stored, getErr := inv.Get(ctx, "srv-1")
	require.NoError(t, getErr)
	assert.Equal(t, "stored-token", stored.Token)
	assert.Equal(t, "ssh-ed25519 AAAA stored", stored.PinnedKey)
}

func TestAgentDeploy_WhenStepFails_ThenErrorCarriesServerNameAndDeployStops(t *testing.T) {
	// Given
	var stdout, stderr bytes.Buffer
	inv := inventory.New(filepath.Join(t.TempDir(), "config.json"))
	runner := &deployRunner{responses: supportedResponses(), failOn: "systemctl daemon-reload"}
	agent := &deployAgent{}
	opts := deploySessionOpts(inv, runner, agent)
	root := cli.NewRootCommand(opts)
	root.SetOut(&stdout)
	root.SetErr(&stderr)

	// When
	err := cli.Execute(root, []string{
		"agent", "deploy", "srv-1",
		"--addr", "192.0.2.10",
		"--user", "root",
		"--key", "/keys/srv-1",
		"--agent-bin", customAgentBin(t),
	})

	// Then
	require.Error(t, err)
	assert.ErrorContains(t, err, "srv-1")
	assert.NotContains(t, runner.runNames(), []string{"systemctl", "restart", "habapa"})
}

func TestAgentDeploy_WhenNewServerWithoutSettings_ThenError(t *testing.T) {
	// Given
	var stdout, stderr bytes.Buffer
	inv := inventory.New(filepath.Join(t.TempDir(), "config.json"))
	opts := deploySessionOpts(inv, &deployRunner{}, &deployAgent{})
	root := cli.NewRootCommand(opts)
	root.SetOut(&stdout)
	root.SetErr(&stderr)

	// When
	err := cli.Execute(root, []string{"agent", "deploy", "srv-1"})

	// Then
	require.Error(t, err)
	assert.ErrorContains(t, err, "--addr")
	servers, listErr := inv.List(context.Background())
	require.NoError(t, listErr)
	assert.Empty(t, servers, "no server must be added without connection settings")
}

func TestAgentDeploy_WhenKnownServerAndConnectionFlagsGiven_ThenErrorWithoutConnection(t *testing.T) {
	// Given
	var stdout, stderr bytes.Buffer
	inv := inventory.New(filepath.Join(t.TempDir(), "config.json"))
	ctx := context.Background()
	stored := domain.Server{
		Name:    "srv-1",
		Address: "192.0.2.10",
		Port:    22,
		User:    "root",
		KeyPath: "/keys/srv-1",
	}
	require.NoError(t, inv.Add(ctx, stored))
	opened := false
	opts := cli.Options{
		NewInventory: func() (domain.Inventory, error) { return inv, nil },
		NewSession: func(context.Context, domain.Server, func(pinnedKey string) error, sshx.FingerprintPrompt) (*cli.Session, error) {
			opened = true

			return &cli.Session{Close: func() error { return nil }}, nil
		},
	}
	root := cli.NewRootCommand(opts)
	root.SetOut(&stdout)
	root.SetErr(&stderr)

	// When
	err := cli.Execute(root, []string{"agent", "deploy", "srv-1", "--addr", "10.0.0.9"})

	// Then
	require.Error(t, err)
	assert.ErrorContains(t, err, "root@192.0.2.10:22", "the error must name the stored settings")
	assert.ErrorContains(t, err, "habapm server remove srv-1")
	assert.False(t, opened, "no session must be opened for a server with connection flags")
	got, getErr := inv.Get(ctx, "srv-1")
	require.NoError(t, getErr)
	assert.Equal(t, stored, got, "the entry must be unchanged")
}

func TestAgentDeploy_WhenConnectionToFailsOnNewServer_ThenServerNotAdded(t *testing.T) {
	// Given
	var stdout, stderr bytes.Buffer
	inv := inventory.New(filepath.Join(t.TempDir(), "config.json"))
	opts := cli.Options{
		NewInventory: func() (domain.Inventory, error) { return inv, nil },
		NewSession: func(context.Context, domain.Server, func(pinnedKey string) error, sshx.FingerprintPrompt) (*cli.Session, error) {
			return nil, errors.New("the connection was refused")
		},
	}
	root := cli.NewRootCommand(opts)
	root.SetOut(&stdout)
	root.SetErr(&stderr)

	// When
	err := cli.Execute(root, []string{
		"agent", "deploy", "srv-1",
		"--addr", "192.0.2.10",
		"--user", "root",
		"--key", "/keys/srv-1",
	})

	// Then
	require.Error(t, err)
	assert.ErrorContains(t, err, "srv-1")
	assert.ErrorContains(t, err, "the connection was refused")
	servers, listErr := inv.List(context.Background())
	require.NoError(t, listErr)
	assert.Empty(t, servers, "a server whose connection failed must not enter the list")
}
