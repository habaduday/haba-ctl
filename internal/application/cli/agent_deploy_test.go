package cli_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-ctl/internal/application/agentclient"
	"github.com/habaduday/haba-ctl/internal/application/agentclient/gen"
	"github.com/habaduday/haba-ctl/internal/application/cli"
	"github.com/habaduday/haba-ctl/internal/domain"
	"github.com/habaduday/haba-ctl/internal/infrastructure/inventory"
	"github.com/habaduday/haba-ctl/internal/infrastructure/keypair"
	"github.com/habaduday/haba-ctl/internal/infrastructure/sshx"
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
		NewSession: func(_ context.Context, server domain.Server, save func(pinnedKey string) error, _ sshx.FingerprintPrompt, _ *sshx.Bootstrap) (*cli.Session, error) {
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

func TestAgentDeploy_DeploysToANewServer(t *testing.T) {
	t.Parallel()

	t.Run("when_the_connection_settings_are_complete_then_the_server_is_added_pinned_and_given_a_token", func(t *testing.T) {
		t.Parallel()

		// Given
		inv := inventory.New(filepath.Join(t.TempDir(), "config.json"))
		runner := &deployRunner{responses: supportedResponses()}
		agent := &deployAgent{}
		opts := deploySessionOpts(inv, runner, agent)
		root, stdout, _ := newTestRoot(t, opts)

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
	})

	t.Run("when_a_step_fails_then_the_error_names_the_server_and_the_deploy_stops", func(t *testing.T) {
		t.Parallel()

		// Given
		inv := inventory.New(filepath.Join(t.TempDir(), "config.json"))
		runner := &deployRunner{responses: supportedResponses(), failOn: "systemctl daemon-reload"}
		agent := &deployAgent{}
		opts := deploySessionOpts(inv, runner, agent)
		root, _, _ := newTestRoot(t, opts)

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
		assert.NotContains(t, runner.runNames(), "systemctl restart habapa")
	})

	t.Run("when_the_connection_settings_are_missing_then_the_error_names_the_missing_flag", func(t *testing.T) {
		t.Parallel()

		// Given
		inv := inventory.New(filepath.Join(t.TempDir(), "config.json"))
		opts := deploySessionOpts(inv, &deployRunner{}, &deployAgent{})
		root, _, _ := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{"agent", "deploy", "srv-1"})

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "--addr")
		servers, listErr := inv.List(context.Background())
		require.NoError(t, listErr)
		assert.Empty(t, servers, "no server must be added without connection settings")
	})

	t.Run("when_the_connection_fails_then_the_server_is_not_added", func(t *testing.T) {
		t.Parallel()

		// Given
		inv := inventory.New(filepath.Join(t.TempDir(), "config.json"))
		opts := cli.Options{
			NewInventory: func() (domain.Inventory, error) { return inv, nil },
			NewSession: func(context.Context, domain.Server, func(pinnedKey string) error, sshx.FingerprintPrompt, *sshx.Bootstrap) (*cli.Session, error) {
				return nil, errors.New("the connection was refused")
			},
		}
		root, _, _ := newTestRoot(t, opts)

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
	})
}

func TestAgentDeploy_UsesTheStoredSettingsOfAKnownServer(t *testing.T) {
	t.Parallel()

	t.Run("when_no_connection_flags_are_given_then_the_stored_settings_and_token_are_used", func(t *testing.T) {
		t.Parallel()

		// Given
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
			NewSession: func(_ context.Context, server domain.Server, _ func(pinnedKey string) error, _ sshx.FingerprintPrompt, _ *sshx.Bootstrap) (*cli.Session, error) {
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
		root, _, _ := newTestRoot(t, opts)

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
	})

	t.Run("when_connection_flags_are_given_then_the_error_names_the_stored_settings_without_connecting", func(t *testing.T) {
		t.Parallel()

		// Given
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
			NewSession: func(context.Context, domain.Server, func(pinnedKey string) error, sshx.FingerprintPrompt, *sshx.Bootstrap) (*cli.Session, error) {
				opened = true

				return &cli.Session{Close: func() error { return nil }}, nil
			},
		}
		root, _, _ := newTestRoot(t, opts)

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
	})
}

// ownKeyStore builds a key pair store next to the server list.
func ownKeyStore(inventoryPath string) domain.KeyStore {
	return keypair.New(inventoryPath)
}

// fingerprintAnswer answers every fingerprint question with yes.
type fingerprintAnswer struct{}

func (fingerprintAnswer) Confirm(string, string) (bool, error) {
	return true, nil
}

// passwordAnswer answers every password question with the same password.
type passwordAnswer struct {
	password string
	asks     int
}

func (p *passwordAnswer) Ask(string, string) (string, error) {
	p.asks++

	return p.password, nil
}

func TestAgentDeploy_DeploysToANewServerWithoutAKey(t *testing.T) {
	t.Parallel()

	t.Run("when_a_new_server_is_deployed_without_key_then_the_entry_records_the_path_of_the_key_pair", func(t *testing.T) {
		t.Parallel()

		// Given
		invPath := filepath.Join(t.TempDir(), "config.json")
		inv := inventory.New(invPath)
		runner := &deployRunner{responses: supportedResponses()}
		agent := &deployAgent{}
		opts := deploySessionOpts(inv, runner, agent)
		store := ownKeyStore(invPath)
		opts.NewKeyStore = func() (domain.KeyStore, error) { return store, nil }
		root, _, _ := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{
			"agent", "deploy", "srv-1",
			"--addr", "192.0.2.10",
			"--user", "root",
			"--agent-bin", customAgentBin(t),
		})

		// Then
		require.NoError(t, err)
		stored, getErr := inv.Get(context.Background(), "srv-1")
		require.NoError(t, getErr)
		assert.Equal(t, store.Path(), stored.KeyPath, "the entry must record the path of the key pair of habapm")
	})

	t.Run("when_two_servers_are_deployed_without_key_then_both_record_the_same_path", func(t *testing.T) {
		t.Parallel()

		// Given
		invPath := filepath.Join(t.TempDir(), "config.json")
		inv := inventory.New(invPath)
		runner := &deployRunner{responses: supportedResponses()}
		agent := &deployAgent{}
		opts := deploySessionOpts(inv, runner, agent)
		store := ownKeyStore(invPath)
		opts.NewKeyStore = func() (domain.KeyStore, error) { return store, nil }
		root, _, _ := newTestRoot(t, opts)

		// When
		require.NoError(t, cli.Execute(root, []string{
			"agent", "deploy", "srv-1", "--addr", "192.0.2.10", "--user", "root", "--agent-bin", customAgentBin(t),
		}))
		require.NoError(t, cli.Execute(root, []string{
			"agent", "deploy", "srv-2", "--addr", "192.0.2.11", "--user", "root", "--agent-bin", customAgentBin(t),
		}))

		// Then
		ctx := context.Background()
		first, getErr := inv.Get(ctx, "srv-1")
		require.NoError(t, getErr)
		second, getErr := inv.Get(ctx, "srv-2")
		require.NoError(t, getErr)
		assert.Equal(t, first.KeyPath, second.KeyPath, "every server deployed without a key records the same key file")
	})

	t.Run("when_the_pair_is_generated_then_the_notice_names_the_file_and_is_printed_only_then", func(t *testing.T) {
		t.Parallel()

		// Given a key file that does not exist yet and a prompt to ask in, so
		// that the deployment generates the pair
		invPath := filepath.Join(t.TempDir(), "config.json")
		inv := inventory.New(invPath)
		runner := &deployRunner{responses: supportedResponses()}
		agent := &deployAgent{}
		opts := deploySessionOpts(inv, runner, agent)
		store := ownKeyStore(invPath)
		opts.NewKeyStore = func() (domain.KeyStore, error) { return store, nil }
		opts.Prompt = fingerprintAnswer{}
		root, stdout, stderr := newTestRoot(t, opts)

		// When the first deployment generates the pair and the second one
		// reuses it
		require.NoError(t, cli.Execute(root, []string{
			"agent", "deploy", "srv-1", "--addr", "192.0.2.10", "--user", "root", "--agent-bin", customAgentBin(t),
		}))
		first := stderr.String()
		stderr.Reset()
		require.NoError(t, cli.Execute(root, []string{
			"agent", "deploy", "srv-2", "--addr", "192.0.2.11", "--user", "root", "--agent-bin", customAgentBin(t),
		}))

		// Then
		assert.Contains(t, first, "Generated a new key pair in "+store.Path())
		assert.Empty(t, stderr.String(), "an existing pair generates no notice")
		assert.Contains(t, stdout.String(), "OK", "the notice must not go to standard output")
	})

	t.Run("when_a_key_is_given_for_a_known_server_then_it_is_refused_like_every_connection_flag", func(t *testing.T) {
		t.Parallel()

		// Given
		inv := inventory.New(filepath.Join(t.TempDir(), "config.json"))
		ctx := context.Background()
		require.NoError(t, inv.Add(ctx, domain.Server{
			Name:    "srv-1",
			Address: "192.0.2.10",
			Port:    22,
			User:    "root",
			KeyPath: "/keys/srv-1",
		}))
		opened := false
		opts := cli.Options{
			NewInventory: func() (domain.Inventory, error) { return inv, nil },
			NewSession: func(context.Context, domain.Server, func(pinnedKey string) error, sshx.FingerprintPrompt, *sshx.Bootstrap) (*cli.Session, error) {
				opened = true

				return &cli.Session{Close: func() error { return nil }}, nil
			},
		}
		root, _, _ := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{"agent", "deploy", "srv-1", "--key", "/keys/other"})

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "stored settings")
		assert.False(t, opened, "no session must be opened for a server with connection flags")
	})

	t.Run("when_the_password_option_is_given_then_it_is_rejected_as_unknown_with_no_connection", func(t *testing.T) {
		t.Parallel()

		// Given
		invPath := filepath.Join(t.TempDir(), "config.json")
		inv := inventory.New(invPath)
		opts := deploySessionOpts(inv, &deployRunner{}, &deployAgent{})
		store := ownKeyStore(invPath)
		opts.NewKeyStore = func() (domain.KeyStore, error) { return store, nil }
		opened := false
		inner := opts.NewSession
		opts.NewSession = func(ctx context.Context, server domain.Server, save func(pinnedKey string) error, prompt sshx.FingerprintPrompt, bootstrap *sshx.Bootstrap) (*cli.Session, error) {
			opened = true

			return inner(ctx, server, save, prompt, bootstrap)
		}
		root, _, _ := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{
			"agent", "deploy", "srv-1", "--addr", "192.0.2.10", "--user", "root", "--password", "secret",
		})

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "unknown")
		assert.False(t, opened, "no connection may be made with a password option")
	})
}

// deployBootstrapRecord records what the fake session received.
type deployBootstrapRecord struct {
	bootstrap *sshx.Bootstrap
	server    domain.Server
}

// bootstrapSessionOpts builds the command options whose fake session records
// the bootstrap it received.
func bootstrapSessionOpts(inv domain.Inventory, store domain.KeyStore) (cli.Options, *deployBootstrapRecord) {
	record := &deployBootstrapRecord{}

	opts := cli.Options{
		NewInventory:   func() (domain.Inventory, error) { return inv, nil },
		NewKeyStore:    func() (domain.KeyStore, error) { return store, nil },
		Prompt:         fingerprintAnswer{},
		PasswordPrompt: &passwordAnswer{password: "secret"},
		NewSession: func(_ context.Context, server domain.Server, save func(pinnedKey string) error, _ sshx.FingerprintPrompt, bootstrap *sshx.Bootstrap) (*cli.Session, error) {
			if save != nil {
				_ = save("ssh-ed25519 AAAA pinned")
			}
			record.server = server
			record.bootstrap = bootstrap

			return &cli.Session{
				Runner: &deployRunner{responses: supportedResponses()},
				NewAgent: func(token string) (agentclient.Agent, error) {
					return &deployAgent{token: token}, nil
				},
				Close: func() error { return nil },
			}, nil
		},
	}

	return opts, record
}

func TestAgentDeploy_EnablesTheBootstrapOnlyForItsOwnKey(t *testing.T) {
	t.Parallel()

	t.Run("when_a_known_server_deploys_with_the_key_of_habapm_then_the_bootstrap_is_passed", func(t *testing.T) {
		t.Parallel()

		// Given a known server whose key path is the path of the key pair
		invPath := filepath.Join(t.TempDir(), "config.json")
		inv := inventory.New(invPath)
		ctx := context.Background()
		store := ownKeyStore(invPath)
		require.NoError(t, inv.Add(ctx, domain.Server{
			Name:      "srv-1",
			Address:   "192.0.2.10",
			Port:      22,
			User:      "root",
			KeyPath:   store.Path(),
			PinnedKey: "ssh-ed25519 AAAA stored",
		}))
		opts, record := bootstrapSessionOpts(inv, store)
		root, _, _ := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{"agent", "deploy", "srv-1", "--agent-bin", customAgentBin(t)})

		// Then
		require.NoError(t, err)
		require.NotNil(t, record.bootstrap, "the deployment must bootstrap its own key")
		assert.Equal(t, "secret", record.bootstrap.Password.(*passwordAnswer).password)
		assert.NotEmpty(t, record.bootstrap.PublicKeyLine, "the bootstrap must carry the public key line")
	})

	t.Run("when_a_server_deploys_with_a_key_of_the_user_then_no_bootstrap_is_passed", func(t *testing.T) {
		t.Parallel()

		// Given a known server with a key the user chose
		invPath := filepath.Join(t.TempDir(), "config.json")
		inv := inventory.New(invPath)
		ctx := context.Background()
		store := ownKeyStore(invPath)
		require.NoError(t, inv.Add(ctx, domain.Server{
			Name:      "srv-1",
			Address:   "192.0.2.10",
			Port:      22,
			User:      "root",
			KeyPath:   "/keys/srv-1",
			PinnedKey: "ssh-ed25519 AAAA stored",
		}))
		opts, record := bootstrapSessionOpts(inv, store)
		root, _, _ := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{"agent", "deploy", "srv-1", "--agent-bin", customAgentBin(t)})

		// Then
		require.NoError(t, err)
		assert.Nil(t, record.bootstrap, "a user key must not bootstrap")
	})

	t.Run("when_the_key_file_of_a_known_server_is_missing_then_a_new_pair_is_generated_before_connecting", func(t *testing.T) {
		t.Parallel()

		// Given a known server whose key file was removed
		invPath := filepath.Join(t.TempDir(), "config.json")
		inv := inventory.New(invPath)
		ctx := context.Background()
		store := ownKeyStore(invPath)
		require.NoError(t, inv.Add(ctx, domain.Server{
			Name:      "srv-1",
			Address:   "192.0.2.10",
			Port:      22,
			User:      "root",
			KeyPath:   store.Path(),
			PinnedKey: "ssh-ed25519 AAAA stored",
		}))
		opts, record := bootstrapSessionOpts(inv, store)
		root, _, stderr := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{"agent", "deploy", "srv-1", "--agent-bin", customAgentBin(t)})

		// Then
		require.NoError(t, err)
		require.NotNil(t, record.bootstrap)
		_, statErr := os.Stat(store.Path())
		require.NoError(t, statErr, "the pair must exist again before the connection")
		assert.Contains(t, stderr.String(), "Generated a new key pair in "+store.Path())
	})

	t.Run("when_a_key_is_chosen_then_no_bootstrap_is_passed", func(t *testing.T) {
		t.Parallel()

		// Given a new server deployed with --key
		invPath := filepath.Join(t.TempDir(), "config.json")
		inv := inventory.New(invPath)
		store := ownKeyStore(invPath)
		opts, record := bootstrapSessionOpts(inv, store)
		root, _, _ := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{
			"agent", "deploy", "srv-1", "--addr", "192.0.2.10", "--user", "root", "--key", "/keys/srv-1", "--agent-bin", customAgentBin(t),
		})

		// Then
		require.NoError(t, err)
		assert.Nil(t, record.bootstrap, "a key chosen with --key must not bootstrap")
	})

	t.Run("when_there_is_no_terminal_then_no_bootstrap_is_passed", func(t *testing.T) {
		t.Parallel()

		// Given a known server with the key of habapm and no prompt: the
		// standard input of a test is not a terminal
		invPath := filepath.Join(t.TempDir(), "config.json")
		inv := inventory.New(invPath)
		ctx := context.Background()
		store := ownKeyStore(invPath)
		require.NoError(t, inv.Add(ctx, domain.Server{
			Name:      "srv-1",
			Address:   "192.0.2.10",
			Port:      22,
			User:      "root",
			KeyPath:   store.Path(),
			PinnedKey: "ssh-ed25519 AAAA stored",
		}))
		opts, record := bootstrapSessionOpts(inv, store)
		opts.Prompt = nil
		root, _, _ := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{"agent", "deploy", "srv-1", "--agent-bin", customAgentBin(t)})

		// Then
		require.NoError(t, err)
		assert.Nil(t, record.bootstrap, "without a terminal there is nobody to ask for the password")
	})

	t.Run("when_an_agent_command_gets_a_refused_key_then_the_error_hints_to_deploy_again", func(t *testing.T) {
		t.Parallel()

		// Given a known server whose session fails because the server refused
		// the key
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
		opts := cli.Options{
			NewInventory: func() (domain.Inventory, error) { return inv, nil },
			NewSession: func(context.Context, domain.Server, func(pinnedKey string) error, sshx.FingerprintPrompt, *sshx.Bootstrap) (*cli.Session, error) {
				return nil, fmt.Errorf("%w /keys/srv-1", sshx.ErrKeyNotAccepted)
			},
		}
		root, _, _ := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{"agent", "status", "srv-1"})

		// Then
		require.Error(t, err)
		assert.ErrorIs(t, err, sshx.ErrKeyNotAccepted)
		assert.ErrorContains(t, err, "deploy the agent again")
		assert.ErrorContains(t, err, "habapm agent deploy srv-1")
	})
}
