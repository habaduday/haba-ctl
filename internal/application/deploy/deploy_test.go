package deploy

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-ctl/internal/agentbin"
	"github.com/habaduday/haba-ctl/internal/application/agentclient/gen"
	"github.com/habaduday/haba-ctl/internal/domain"
)

// fakeRunner records the commands and uploads of a deployment and answers
// commands with scripted output.
type fakeRunner struct {
	mu        sync.Mutex
	responses map[string]string
	runs      [][]string
	uploads   []fakeUpload
	runFn     func(argv []string) (domain.RunResult, error)
	uploadFn  func(u *fakeUpload) error

	// blockOn, when set, is the name of the command that blocks until the
	// context of the deployment is canceled. The start of the command is
	// handed off on blockStarted, so that the test can cancel at that moment.
	blockOn      string
	blockStarted chan struct{}
}

type fakeUpload struct {
	dest    string
	owner   string
	mode    os.FileMode
	content []byte
	size    int64
	readErr error
}

func (f *fakeRunner) Run(ctx context.Context, argv []string) (domain.RunResult, error) {
	joined := strings.Join(argv, " ")

	f.mu.Lock()
	f.runs = append(f.runs, argv)
	block := f.blockOn == joined
	f.mu.Unlock()

	if block {
		if f.blockStarted != nil {
			f.blockStarted <- struct{}{}
		}
		<-ctx.Done()

		return domain.RunResult{}, ctx.Err()
	}

	if f.runFn != nil {
		return f.runFn(argv)
	}

	if out, ok := f.responses[joined]; ok {
		return domain.RunResult{Output: out}, nil
	}

	return domain.RunResult{}, nil
}

func (f *fakeRunner) Upload(_ context.Context, content io.Reader, size int64, dest, owner string, mode os.FileMode) error {
	data, err := io.ReadAll(content)

	f.mu.Lock()
	defer f.mu.Unlock()

	upload := fakeUpload{
		dest:    dest,
		owner:   owner,
		mode:    mode,
		content: data,
		size:    size,
		readErr: err,
	}
	f.uploads = append(f.uploads, upload)

	if f.uploadFn != nil {
		return f.uploadFn(&upload)
	}

	return upload.readErr
}

func (f *fakeRunner) runCalls() [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([][]string(nil), f.runs...)
}

func (f *fakeRunner) uploadCalls() []fakeUpload {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]fakeUpload(nil), f.uploads...)
}

// withoutSystemd makes the fake runner report that the server has no systemd
// directory, the way a failing `test -d` does.
func withoutSystemd(runner *fakeRunner) {
	runner.runFn = func(argv []string) (domain.RunResult, error) {
		if strings.Join(argv, " ") == "test -d /run/systemd/system" {
			return domain.RunResult{Output: ""}, errors.New("exit 1")
		}

		return domain.RunResult{Output: runner.responses[strings.Join(argv, " ")]}, nil
	}
}

// fakeAgent implements the agent side of the final check.
type fakeAgent struct {
	mu       sync.Mutex
	starts   int
	startErr error
	job      *gen.Job
	output   string
}

func newFakeAgent() *fakeAgent {
	return &fakeAgent{
		job: &gen.Job{
			ID:       "job-1",
			Status:   gen.JobStatusSucceeded,
			ExitCode: gen.NewOptNilInt(0),
		},
		output: "OK\n",
	}
}

func (a *fakeAgent) StartOperation(_ context.Context, _ string) (*gen.Job, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.starts++
	if a.startErr != nil {
		return nil, a.startErr
	}

	return a.job, nil
}

func (a *fakeAgent) Wait(_ context.Context, _ string, out io.Writer) (*gen.Job, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	_, _ = io.WriteString(out, a.output)

	return a.job, nil
}

// alwaysAgent returns an agent client factory that returns the given agent.
func alwaysAgent(agent AgentClient) func(string) (AgentClient, error) {
	return func(string) (AgentClient, error) { return agent, nil }
}

// supportedServerResponses makes the fake runner answer like a supported
// server.
func supportedServerResponses(arch string) map[string]string {
	return map[string]string{
		"uname -s":                    "Linux\n",
		"test -d /run/systemd/system": "",
		"uname -m":                    arch + "\n",
		"systemctl daemon-reload":     "",
		"systemctl enable habapa":     "",
		"systemctl restart habapa":    "",
	}
}

// fakeBinaries supplies a small compressed agent binary per architecture, so
// that the tests need neither the embedded binaries nor a 19 MB
// decompression.
func fakeBinaries() func(arch string) (agentbin.AgentBinary, error) {
	fixtures := make(map[string]agentbin.AgentBinary, 2)
	for _, arch := range []string{"amd64", "arm64"} {
		content := []byte("fake agent binary for " + arch)
		fixtures[arch] = agentbin.AgentBinary{Data: gzipContent(content), Size: int64(len(content))}
	}

	return func(arch string) (agentbin.AgentBinary, error) {
		binary, ok := fixtures[arch]
		if !ok {
			return agentbin.AgentBinary{}, fmt.Errorf("no fake agent binary for the architecture %s", arch)
		}

		return binary, nil
	}
}

// gzipContent compresses the given content, as the agent binaries are
// stored.
func gzipContent(content []byte) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	_, _ = gz.Write(content)
	_ = gz.Close()

	return buf.Bytes()
}

// runDeployment runs a full deployment against a supported fake server.
func runDeployment(t *testing.T, opts Options) (Result, *fakeRunner, *fakeAgent, error) {
	t.Helper()

	if opts.BinaryFor == nil {
		opts.BinaryFor = fakeBinaries()
	}

	runner := &fakeRunner{responses: supportedServerResponses("x86_64")}
	agent := newFakeAgent()

	res, err := Run(context.Background(), runner, alwaysAgent(agent), opts)

	return res, runner, agent, err
}

func TestRun_WhenServerSupported_ThenStepsRunInOrder(t *testing.T) {
	t.Parallel()

	// Given
	opts := Options{Server: domain.Server{Name: "srv", Token: "stored-token"}}

	// When
	res, runner, agent, err := runDeployment(t, opts)

	// Then
	require.NoError(t, err)
	assert.Empty(t, res.Token, "an existing token is kept and not reported as new")
	assert.Equal(t, "stored-token", agentTokenUploaded(t, runner.uploadCalls()))

	names := runNames(runner)
	assert.Contains(t, names, "uname -s")
	assert.Contains(t, names, "test -d /run/systemd/system")
	assert.Contains(t, names, "uname -m")

	// The service commands run in order and after the uploads.
	assert.GreaterOrEqual(t, indexOf(names, "systemctl daemon-reload"), lastUploadIndex(t, runner.uploadCalls()), "daemon-reload must run after the uploads")
	require.Len(t, names, 6)
	assert.Equal(t, "systemctl daemon-reload", names[3])
	assert.Equal(t, "systemctl enable habapa", names[4])
	assert.Equal(t, "systemctl restart habapa", names[5])

	// The final check ran.
	assert.Equal(t, 1, agent.starts)
}

func TestRun_RejectsUnsupportedServers(t *testing.T) {
	t.Parallel()

	t.Run("when_the_server_is_not_linux_then_nothing_is_installed", func(t *testing.T) {
		t.Parallel()

		// Given
		runner := &fakeRunner{responses: supportedServerResponses("x86_64")}
		runner.responses["uname -s"] = "Darwin\n"
		agent := newFakeAgent()

		// When
		_, err := Run(context.Background(), runner, alwaysAgent(agent), Options{})

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "Darwin")
		assert.Empty(t, runner.uploadCalls(), "nothing must be installed on an unsupported server")
		assert.NotContains(t, runNames(runner), "systemctl restart habapa")
	})

	t.Run("when_the_server_has_no_systemd_then_nothing_is_installed", func(t *testing.T) {
		t.Parallel()

		// Given
		runner := &fakeRunner{responses: supportedServerResponses("x86_64")}
		withoutSystemd(runner)
		agent := newFakeAgent()

		// When
		_, err := Run(context.Background(), runner, alwaysAgent(agent), Options{})

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "systemd")
		assert.Empty(t, runner.uploadCalls())
	})

	t.Run("when_the_architecture_is_unsupported_then_nothing_is_installed", func(t *testing.T) {
		t.Parallel()

		// Given
		runner := &fakeRunner{responses: supportedServerResponses("armv7l")}
		agent := newFakeAgent()

		// When
		_, err := Run(context.Background(), runner, alwaysAgent(agent), Options{})

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "armv7l")
		assert.Empty(t, runner.uploadCalls())
	})
}

func TestRun_UploadsTheMatchingEmbeddedBinary(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		machine string
		goArch  string
	}{
		{name: "when_the_server_is_x86_64_then_the_amd64_binary_is_uploaded", machine: "x86_64", goArch: "amd64"},
		{name: "when_the_server_is_aarch64_then_the_arm64_binary_is_uploaded", machine: "aarch64", goArch: "arm64"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// Given
			runner := &fakeRunner{responses: supportedServerResponses(tt.machine)}
			agent := newFakeAgent()

			// When
			_, err := Run(context.Background(), runner, alwaysAgent(agent), Options{BinaryFor: fakeBinaries()})

			// Then
			require.NoError(t, err)
			upload := uploadedTo(t, runner.uploadCalls(), binaryPath)
			fixture, fixtureErr := fakeBinaries()(tt.goArch)
			require.NoError(t, fixtureErr)
			want, gunzipErr := gunzip(t, fixture.Data)
			require.NoError(t, gunzipErr)
			assert.Equal(t, want, upload.content, "the decompressed upload must be the fixture of the architecture")
			assert.Equal(t, fixture.Size, upload.size)
			assert.Equal(t, os.FileMode(0o755), upload.mode)
			assert.Equal(t, "root:root", upload.owner)
		})
	}
}

func TestRun_UploadsTheCustomBinary(t *testing.T) {
	t.Parallel()

	t.Run("when_the_custom_binary_is_a_plain_file_then_it_is_uploaded_without_an_architecture_check", func(t *testing.T) {
		t.Parallel()

		// Given a server of an unsupported architecture and an override binary
		runner := &fakeRunner{responses: supportedServerResponses("mips")}
		agent := newFakeAgent()
		path := filepath.Join(t.TempDir(), "habapa-custom")
		content := []byte("custom agent binary")
		require.NoError(t, os.WriteFile(path, content, 0o755))

		// When
		_, err := Run(context.Background(), runner, alwaysAgent(agent), Options{CustomBinary: path})

		// Then
		require.NoError(t, err)
		upload := uploadedTo(t, runner.uploadCalls(), binaryPath)
		assert.Equal(t, content, upload.content)
		assert.Equal(t, int64(len(content)), upload.size)
		assert.NotContains(t, runNames(runner), "uname -m", "the architecture check must be skipped")
	})

	t.Run("when_the_custom_binary_is_gzip_then_it_is_rejected_and_nothing_is_installed", func(t *testing.T) {
		t.Parallel()

		// Given
		runner := &fakeRunner{responses: supportedServerResponses("x86_64")}
		agent := newFakeAgent()
		path := filepath.Join(t.TempDir(), "habapa.gz")
		require.NoError(t, os.WriteFile(path, gzipContent([]byte("agent")), 0o644))

		// When
		_, err := Run(context.Background(), runner, alwaysAgent(agent), Options{CustomBinary: path})

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "uncompressed")
		assert.Empty(t, runner.uploadCalls())
	})
}

func TestRun_ManagesTheAgentToken(t *testing.T) {
	t.Parallel()

	t.Run("when_the_server_has_no_token_then_a_new_token_is_generated_and_uploaded", func(t *testing.T) {
		t.Parallel()

		// Given
		opts := Options{Server: domain.Server{Name: "srv"}}

		// When
		res, runner, _, err := runDeployment(t, opts)

		// Then
		require.NoError(t, err)
		require.NotEmpty(t, res.Token, "a first deployment generates a token")
		assert.Equal(t, res.Token, agentTokenUploaded(t, runner.uploadCalls()))
	})

	t.Run("when_the_server_has_a_token_then_it_is_kept_and_reused", func(t *testing.T) {
		t.Parallel()

		// Given
		opts := Options{Server: domain.Server{Name: "srv", Token: "kept-token"}}

		// When
		res, runner, _, err := runDeployment(t, opts)

		// Then
		require.NoError(t, err)
		assert.Empty(t, res.Token)
		assert.Equal(t, "kept-token", agentTokenUploaded(t, runner.uploadCalls()))
	})
}

func TestRun_WritesTheDeploymentFiles(t *testing.T) {
	t.Parallel()

	t.Run("when_the_embedded_binary_is_uploaded_then_the_stream_is_the_decompressed_content", func(t *testing.T) {
		t.Parallel()

		// Given
		opts := Options{Server: domain.Server{Name: "srv"}}

		// When
		res, runner, _, err := runDeployment(t, opts)

		// Then
		require.NoError(t, err)
		assert.NotEmpty(t, res.Token)

		// The runner received the decompressed stream.
		upload := uploadedTo(t, runner.uploadCalls(), binaryPath)
		fixture, fixtureErr := fakeBinaries()("amd64")
		require.NoError(t, fixtureErr)
		want, gunzipErr := gunzip(t, fixture.Data)
		require.NoError(t, gunzipErr)
		assert.Equal(t, want, upload.content)
		assert.Equal(t, fixture.Size, int64(len(upload.content)))
	})

	t.Run("when_the_env_file_is_written_then_it_has_the_listen_address_token_mode_0600_and_owner", func(t *testing.T) {
		t.Parallel()

		// Given
		opts := Options{Server: domain.Server{Name: "srv", Token: "t0k3n"}}

		// When
		_, runner, _, err := runDeployment(t, opts)

		// Then
		require.NoError(t, err)
		env := uploadedTo(t, runner.uploadCalls(), envPath)
		assert.Equal(t, "HABAPA_LISTEN_ADDR=127.0.0.1:7700\nHABAPA_API_TOKEN=t0k3n\n", string(env.content))
		assert.Equal(t, os.FileMode(0o600), env.mode)
		assert.Equal(t, "root:root", env.owner)
	})

	t.Run("when_the_unit_file_is_written_then_its_text_is_unit_text_with_mode_0644", func(t *testing.T) {
		t.Parallel()

		// Given
		opts := Options{Server: domain.Server{Name: "srv", Token: "t0k3n"}}

		// When
		_, runner, _, err := runDeployment(t, opts)

		// Then
		require.NoError(t, err)
		unit := uploadedTo(t, runner.uploadCalls(), unitPath)
		assert.Equal(t, UnitText, string(unit.content))
		assert.Equal(t, os.FileMode(0o644), unit.mode)
	})
}

func TestRun_WhenEmbeddedStreamTruncated_ThenUploadFails(t *testing.T) {
	t.Parallel()

	// Given a compressed binary that ends early
	fixture, fixtureErr := fakeBinaries()("amd64")
	require.NoError(t, fixtureErr)
	truncated := fixture.Data[:len(fixture.Data)/2]

	runner := &fakeRunner{responses: supportedServerResponses("x86_64")}
	agent := newFakeAgent()

	// When
	_, err := Run(context.Background(), runner, alwaysAgent(agent), Options{
		BinaryFor: func(string) (agentbin.AgentBinary, error) {
			return agentbin.AgentBinary{Data: truncated, Size: fixture.Size}, nil
		},
	})

	// Then
	require.Error(t, err)
	assert.ErrorContains(t, err, "upload")
	assert.NotContains(t, runNames(runner), "systemctl restart habapa", "a broken upload must stop the deployment")
}

func TestRun_WhenInterruptedDuringStep_ThenLaterStepsDoNotRun(t *testing.T) {
	t.Parallel()

	// Given a command that blocks until the deployment is interrupted
	runner := &fakeRunner{
		responses:    supportedServerResponses("x86_64"),
		blockOn:      "uname -s",
		blockStarted: make(chan struct{}, 1),
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	agent := newFakeAgent()

	go func() {
		<-runner.blockStarted
		cancel()
	}()

	// When
	_, err := Run(ctx, runner, alwaysAgent(agent), Options{})

	// Then
	require.Error(t, err)
	assert.True(t, errors.Is(err, context.Canceled) || strings.Contains(err.Error(), "interrupted"),
		"the error must report the interruption, but was: %v", err)
	assert.Empty(t, runner.uploadCalls(), "no step must run after the interruption")
	assert.NotContains(t, runNames(runner), "systemctl restart habapa")
}

func TestRun_FailsWhenTheFinalCheckFails(t *testing.T) {
	t.Parallel()

	t.Run("when_the_agent_never_answers_then_the_deployment_fails_after_the_wait", func(t *testing.T) {
		t.Parallel()

		// Given
		opts := Options{
			Server:    domain.Server{Name: "srv"},
			BinaryFor: fakeBinaries(),
			AgentWait: 300 * time.Millisecond,
		}
		runner := &fakeRunner{responses: supportedServerResponses("x86_64")}
		agent := newFakeAgent()
		agent.mu.Lock()
		agent.startErr = errors.New("connection refused")
		agent.mu.Unlock()

		// When
		start := time.Now()
		_, err := Run(context.Background(), runner, alwaysAgent(agent), opts)

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "did not answer")
		assert.GreaterOrEqual(t, time.Since(start), 250*time.Millisecond, "the check must wait for the agent")
	})

	t.Run("when_the_check_job_fails_then_the_deployment_fails", func(t *testing.T) {
		t.Parallel()

		// Given
		runner := &fakeRunner{responses: supportedServerResponses("x86_64")}
		agent := newFakeAgent()
		agent.mu.Lock()
		agent.job = &gen.Job{ID: "job-1", Status: gen.JobStatusFailed}
		agent.output = "boom\n"
		agent.mu.Unlock()

		// When
		_, err := Run(context.Background(), runner, alwaysAgent(agent), Options{BinaryFor: fakeBinaries()})

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "did not succeed")
		assert.ErrorContains(t, err, "boom")
	})

	t.Run("when_the_check_output_is_not_ok_then_the_deployment_fails", func(t *testing.T) {
		t.Parallel()

		// Given
		runner := &fakeRunner{responses: supportedServerResponses("x86_64")}
		agent := newFakeAgent()
		agent.mu.Lock()
		agent.output = "NOPE\n"
		agent.mu.Unlock()

		// When
		_, err := Run(context.Background(), runner, alwaysAgent(agent), Options{BinaryFor: fakeBinaries()})

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "OK")
	})
}

// runNames joins the recorded commands for assertions.
func runNames(runner *fakeRunner) []string {
	runs := runner.runCalls()
	names := make([]string, len(runs))
	for i, argv := range runs {
		names[i] = strings.Join(argv, " ")
	}

	return names
}

func indexOf(names []string, name string) int {
	for i, n := range names {
		if n == name {
			return i
		}
	}

	return -1
}

func lastUploadIndex(t *testing.T, uploads []fakeUpload) int {
	t.Helper()

	require.NotEmpty(t, uploads)

	return len(uploads) - 1
}

// agentTokenUploaded returns the token of the uploaded environment file.
func agentTokenUploaded(t *testing.T, uploads []fakeUpload) string {
	t.Helper()

	env := uploadedTo(t, uploads, envPath)
	for _, line := range strings.Split(string(env.content), "\n") {
		if token, found := strings.CutPrefix(line, "HABAPA_API_TOKEN="); found {
			return token
		}
	}

	return ""
}

// uploadedTo returns the upload recorded for the destination path.
func uploadedTo(t *testing.T, uploads []fakeUpload, dest string) fakeUpload {
	t.Helper()

	for _, upload := range uploads {
		if upload.dest == dest {
			return upload
		}
	}

	t.Fatalf("no upload to %s was recorded", dest)

	return fakeUpload{}
}

// gunzip decompresses the given gzip content.
func gunzip(t *testing.T, data []byte) ([]byte, error) {
	t.Helper()

	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}

	return io.ReadAll(gz)
}
