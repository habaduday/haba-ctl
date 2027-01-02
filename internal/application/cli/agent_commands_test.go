package cli_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-ctl/internal/application/agentclient"
	"github.com/habaduday/haba-ctl/internal/application/agentclient/gen"
	"github.com/habaduday/haba-ctl/internal/application/cli"
	"github.com/habaduday/haba-ctl/internal/domain"
	"github.com/habaduday/haba-ctl/internal/infrastructure/inventory"
	"github.com/habaduday/haba-ctl/internal/infrastructure/sshx"
)

// scriptAgent implements agentclient.Agent with scripted answers for the
// command tests.
type scriptAgent struct {
	mu        sync.Mutex
	checkErr  error
	info      *gen.Info
	infoErr   error
	startErr  error
	job       *gen.Job
	waitOut   string
	cancels   int
	waitBegan chan struct{}
	waitHold  chan struct{}
}

func newScriptAgent() *scriptAgent {
	return &scriptAgent{
		info: &gen.Info{
			Version:    domain.Version,
			Hostname:   "proxy-1",
			Os:         "linux",
			Arch:       "amd64",
			Operations: []gen.Operation{{Name: "echo_ok"}},
		},
		job: &gen.Job{ID: "job-1", Status: gen.JobStatusSucceeded, ExitCode: gen.NewOptNilInt(0)},
	}
}

func (a *scriptAgent) CheckVersion(_ context.Context, allowMismatch bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()

	if a.checkErr != nil {
		return a.checkErr
	}

	if a.info.Version != domain.Version && !allowMismatch {
		return &agentclient.VersionMismatchError{Agent: a.info.Version, Manager: domain.Version}
	}

	return nil
}

func (a *scriptAgent) Info(context.Context) (*gen.Info, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	return a.info, a.infoErr
}

func (a *scriptAgent) StartOperation(context.Context, string) (*gen.Job, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	return a.job, a.startErr
}

func (a *scriptAgent) Wait(ctx context.Context, _ string, out io.Writer) (*gen.Job, error) {
	a.mu.Lock()
	if a.waitBegan != nil {
		close(a.waitBegan)
		a.waitBegan = nil
	}
	// Only the first wait holds, so that the wait of the cancel grace
	// returns at once.
	hold := a.waitHold
	a.waitHold = nil
	outText := a.waitOut
	a.mu.Unlock()

	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return nil, fmt.Errorf("waiting for the job was canceled: %w", ctx.Err())
		}
	}

	_, _ = io.WriteString(out, outText)

	return a.job, nil
}

func (a *scriptAgent) Cancel(context.Context, string) (*gen.Job, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.cancels++

	return &gen.Job{ID: "job-1", Status: gen.JobStatusCanceled}, nil
}

func (a *scriptAgent) cancelCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()

	return a.cancels
}

// sessionOptions builds the command options around a scripted agent. The
// opened flag records whether a session was opened, and the server pointer
// the server it was opened for. Every name in extraServers enters the list
// as an additional server.
func sessionOptions(t *testing.T, agent *scriptAgent, extraServers ...string) (cli.Options, *bool, *domain.Server) {
	t.Helper()

	opened := new(bool)
	openedFor := new(domain.Server)
	inv := inventory.New(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, inv.Add(context.Background(), domain.Server{
		Name:      "srv-1",
		Address:   "127.0.0.1",
		Port:      22,
		User:      "root",
		KeyPath:   "/keys/srv-1",
		PinnedKey: "ssh-ed25519 AAAA pinned",
		Token:     "stored-token",
	}))
	for _, name := range extraServers {
		require.NoError(t, inv.Add(context.Background(), domain.Server{
			Name:      name,
			Address:   "127.0.0.2",
			Port:      22,
			User:      "root",
			KeyPath:   "/keys/" + name,
			PinnedKey: "ssh-ed25519 AAAA pinned",
			Token:     "stored-token",
		}))
	}

	opts := cli.Options{
		NewInventory: func() (domain.Inventory, error) { return inv, nil },
		NewSession: func(_ context.Context, server domain.Server, _ func(pinnedKey string) error, _ sshx.FingerprintPrompt, _ *sshx.Bootstrap) (*cli.Session, error) {
			*opened = true
			*openedFor = server

			return &cli.Session{
				Runner:   &deployRunner{},
				NewAgent: func(string) (agentclient.Agent, error) { return agent, nil },
				Close:    func() error { return nil },
			}, nil
		},
	}

	return opts, opened, openedFor
}

func TestAgentExec_ReportsTheOperationOutcome(t *testing.T) {
	t.Parallel()

	t.Run("when_the_job_succeeds_then_its_output_is_printed_and_the_exit_status_is_zero", func(t *testing.T) {
		t.Parallel()

		// Given
		agent := newScriptAgent()
		agent.waitOut = "OK\n"
		opts, _, _ := sessionOptions(t, agent)
		root, stdout, stderr := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{"agent", "exec", "echo_ok"})

		// Then
		require.NoError(t, err)
		assert.Equal(t, "OK\n", stdout.String())
		assert.Empty(t, stderr.String())
	})

	t.Run("when_the_job_fails_then_the_error_names_the_exit_status_and_the_output_is_printed", func(t *testing.T) {
		t.Parallel()

		// Given
		agent := newScriptAgent()
		agent.job = &gen.Job{ID: "job-1", Status: gen.JobStatusFailed, ExitCode: gen.NewOptNilInt(2), Error: gen.NewOptNilString("the command broke")}
		agent.waitOut = "partial output\n"
		opts, _, _ := sessionOptions(t, agent)
		root, stdout, _ := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{"agent", "exec", "echo_ok"})

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "exit status 2")
		assert.Contains(t, stdout.String(), "partial output")
	})

	t.Run("when_the_operation_is_unknown_to_habapm_then_the_error_is_reported_without_a_connection", func(t *testing.T) {
		t.Parallel()

		// Given
		agent := newScriptAgent()
		opts, opened, _ := sessionOptions(t, agent)
		root, _, _ := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{"agent", "exec", "install_docker"})

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "install_docker")
		assert.ErrorContains(t, err, "echo_ok")
		assert.False(t, *opened, "no session must be opened for an unknown operation")
	})

	t.Run("when_the_agent_lacks_the_operation_then_the_agent_error_names_the_server", func(t *testing.T) {
		t.Parallel()

		// Given
		agent := newScriptAgent()
		agent.startErr = fmt.Errorf("%w: the operation is not supported", agentclient.ErrAgentError)
		opts, _, _ := sessionOptions(t, agent)
		root, _, _ := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{"agent", "exec", "echo_ok"})

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "srv-1")
		assert.ErrorContains(t, err, "not supported")
	})

	t.Run("when_the_command_is_interrupted_before_the_job_starts_then_it_is_reported_as_interrupted", func(t *testing.T) {
		t.Parallel()

		// Given
		agent := newScriptAgent()
		agent.checkErr = fmt.Errorf("asking the agent failed: %w", context.Canceled)
		opts, opened, _ := sessionOptions(t, agent)
		root, _, _ := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{"agent", "exec", "echo_ok"})

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "interrupted")
		assert.NotContains(t, err.Error(), "not reachable", "an interrupt is not a missing agent")
		assert.True(t, *opened, "the session was open when the command was interrupted")
	})
}

func TestAgentExec_WhenInterrupted_ThenCancelRequestSent(t *testing.T) {
	t.Parallel()

	// Given
	agent := newScriptAgent()
	agent.waitBegan = make(chan struct{})
	agent.waitHold = make(chan struct{})
	opts, _, _ := sessionOptions(t, agent)
	root, _, _ := newTestRoot(t, opts)

	ctx, cancel := context.WithCancel(context.Background())
	root.SetContext(ctx)

	// The field is read once, before the command runs: the agent clears it
	// under its mutex when its wait begins.
	waitBegan := agent.waitBegan

	done := make(chan error, 1)
	go func() {
		done <- cli.Execute(root, []string{"agent", "exec", "echo_ok"})
	}()

	<-waitBegan
	cancel()

	// When
	err := <-done

	// Then
	require.Error(t, err)
	assert.ErrorContains(t, err, "interrupted")
	assert.Equal(t, 1, agent.cancelCount(), "the agent must be asked to cancel the job")
}

func TestAgentStatus_ShowsTheAgentInformation(t *testing.T) {
	t.Parallel()

	t.Run("when_the_agent_answers_then_its_fields_are_printed", func(t *testing.T) {
		t.Parallel()

		// Given
		agent := newScriptAgent()
		opts, _, _ := sessionOptions(t, agent)
		root, stdout, _ := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{"agent", "status"})

		// Then
		require.NoError(t, err)
		out := stdout.String()
		assert.Contains(t, out, domain.Version)
		assert.Contains(t, out, "proxy-1")
		assert.Contains(t, out, "linux")
		assert.Contains(t, out, "amd64")
		assert.Contains(t, out, "echo_ok")
	})

	t.Run("when_the_version_mismatch_is_allowed_then_the_status_is_still_printed", func(t *testing.T) {
		t.Parallel()

		// Given
		agent := newScriptAgent()
		agent.info.Version = "9.9.9"
		opts, _, _ := sessionOptions(t, agent)
		root, stdout, _ := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{"agent", "status", "--allow-version-mismatch"})

		// Then
		require.NoError(t, err)
		assert.Contains(t, stdout.String(), "9.9.9")
	})

	t.Run("when_a_server_is_named_then_that_server_is_used", func(t *testing.T) {
		t.Parallel()

		// Given
		agent := newScriptAgent()
		opts, _, openedFor := sessionOptions(t, agent, "srv-2")
		root, stdout, _ := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{"agent", "status", "srv-2"})

		// Then
		require.NoError(t, err)
		require.NotNil(t, openedFor)
		assert.Equal(t, "srv-2", openedFor.Name, "the named server must be used")
		assert.Contains(t, stdout.String(), "proxy-1")
	})
}

func TestAgentCommands_ReportsAgentRequestFailures(t *testing.T) {
	t.Parallel()

	t.Run("when_the_agent_reports_an_error_then_the_server_name_and_message_are_printed", func(t *testing.T) {
		t.Parallel()

		// Given
		agent := newScriptAgent()
		agent.infoErr = fmt.Errorf("%w: internal failure", agentclient.ErrAgentError)
		opts, _, _ := sessionOptions(t, agent)
		root, _, stderr := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{"agent", "status"})

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "srv-1")
		assert.ErrorContains(t, err, "internal failure")
		assert.NotContains(t, stderr.String(), "goroutine", "no stack trace is printed")
	})

	t.Run("when_the_agent_is_not_reachable_then_the_error_hints_to_deploy", func(t *testing.T) {
		t.Parallel()

		// Given
		agent := newScriptAgent()
		agent.infoErr = errors.New("connection refused")
		opts, _, _ := sessionOptions(t, agent)
		root, _, _ := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{"agent", "status"})

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "srv-1")
		assert.ErrorContains(t, err, "not reachable")
		assert.ErrorContains(t, err, "habapm agent deploy srv-1")
	})

	t.Run("when_the_token_is_rejected_then_the_error_hints_to_deploy_again", func(t *testing.T) {
		t.Parallel()

		// Given
		agent := newScriptAgent()
		agent.infoErr = fmt.Errorf("%w; deploy the agent again", agentclient.ErrTokenRejected)
		opts, _, _ := sessionOptions(t, agent)
		root, _, _ := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{"agent", "status"})

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "srv-1")
		assert.ErrorContains(t, err, "token was not accepted")
		assert.ErrorContains(t, err, "habapm agent deploy srv-1")
	})
}

func TestAgentExec_ResolvesTheServerFromTheArguments(t *testing.T) {
	t.Parallel()

	t.Run("when_a_server_is_named_then_that_server_is_used", func(t *testing.T) {
		t.Parallel()

		// Given
		agent := newScriptAgent()
		agent.waitOut = "OK\n"
		opts, _, openedFor := sessionOptions(t, agent, "srv-2")
		root, stdout, _ := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{"agent", "exec", "echo_ok", "srv-2"})

		// Then
		require.NoError(t, err)
		require.NotNil(t, openedFor)
		assert.Equal(t, "srv-2", openedFor.Name, "the named server must be used")
		assert.Equal(t, "OK\n", stdout.String())
	})

	t.Run("when_the_name_is_omitted_and_several_servers_exist_then_the_error_names_them", func(t *testing.T) {
		t.Parallel()

		// Given
		agent := newScriptAgent()
		opts, opened, _ := sessionOptions(t, agent, "srv-2")
		root, _, _ := newTestRoot(t, opts)

		// When
		err := cli.Execute(root, []string{"agent", "exec", "echo_ok"})

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "srv-1")
		assert.ErrorContains(t, err, "srv-2")
		assert.False(t, *opened, "no session must be opened without a server name")
	})
}
