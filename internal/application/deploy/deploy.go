// Package deploy installs and upgrades the habapa agent on a server over an
// SSH connection, and checks that the installed agent works.
package deploy

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/habaduday/haba-proxy/internal/agentbin"
	"github.com/habaduday/haba-proxy/internal/application/agentclient"
	"github.com/habaduday/haba-proxy/internal/application/agentclient/gen"
	"github.com/habaduday/haba-proxy/internal/domain"
)

const (
	// binaryPath is where the agent binary is installed.
	binaryPath = "/usr/local/bin/habapa"
	// envPath is the agent environment file with the listen address and the
	// token.
	envPath = "/etc/habapa/agent.env"
	// unitPath is the systemd unit of the agent service.
	unitPath = "/etc/systemd/system/habapa.service"

	// rootOwner is the owner and group of everything the deployment writes.
	rootOwner = "root:root"

	// defaultAgentWait is how long the final check waits for the agent to
	// answer.
	defaultAgentWait = 30 * time.Second
	// agentProbeInterval is the pause between attempts to reach the agent.
	agentProbeInterval = 500 * time.Millisecond
)

// Runner runs commands and uploads files on the server over SSH.
type Runner interface {
	Run(ctx context.Context, argv []string) (domain.RunResult, error)
	Upload(ctx context.Context, content io.Reader, size int64, dest, owner string, mode os.FileMode) error
}

// AgentClient starts operations on the installed agent and waits for jobs.
type AgentClient interface {
	StartOperation(ctx context.Context, name string) (*gen.Job, error)
	Wait(ctx context.Context, jobID string, out io.Writer) (*gen.Job, error)
}

// Options are the settings of one deployment.
type Options struct {
	// Server is the entry of the server to deploy to, with the token that a
	// previous deployment generated, if any.
	Server domain.Server
	// CustomBinary is the path of an agent binary to install instead of the
	// embedded one. It must be an uncompressed binary.
	CustomBinary string
	// BinaryFor returns the compressed agent binary for an architecture, one
	// of amd64 and arm64. When nil, the binaries embedded in habapm are used.
	BinaryFor func(arch string) (agentbin.AgentBinary, error)
	// AgentWait is how long the final check waits for the agent to answer.
	AgentWait time.Duration
	// Out receives the output of the final check.
	Out io.Writer
}

// Result reports what a deployment used.
type Result struct {
	// Token is the token the agent received on the server. A deployment
	// keeps the token the server already had.
	Token string
}

// agentStream is the agent binary to install: a stream of its uncompressed
// content and the size the upload checks. Both sources are read-and-close
// streams, so no closer that may be nil is needed.
type agentStream struct {
	io.ReadCloser
	size int64
}

// Run performs the deployment: it checks the server, installs the agent
// binary, the environment file and the systemd service, starts the service
// and checks that the agent works. It stops at the first failure. The
// connection to the server must be verified by the caller before Run starts.
// The agent client is built through newAgent once the token is known, so
// that a first deployment can check the agent with its generated token.
func Run(ctx context.Context, runner Runner, newAgent func(token string) (AgentClient, error), opts Options) (Result, error) {
	if opts.AgentWait <= 0 {
		opts.AgentWait = defaultAgentWait
	}
	if opts.BinaryFor == nil {
		opts.BinaryFor = agentbin.AgentForArch
	}

	// Check the server: Linux with systemd.
	if err := checkServer(ctx, runner); err != nil {
		return Result{}, err
	}
	if err := interrupted(ctx); err != nil {
		return Result{}, err
	}

	// Select the agent binary: the embedded one for the server's CPU
	// architecture, or the file given with --agent-bin.
	content, err := selectBinary(ctx, runner, opts.BinaryFor, opts.CustomBinary)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = content.Close() }()
	if err := interrupted(ctx); err != nil {
		return Result{}, err
	}

	// The token is generated on the first deployment and kept afterwards.
	token := opts.Server.Token
	generated := false
	if token == "" {
		token, err = generateToken()
		if err != nil {
			return Result{}, err
		}
		generated = true
	}

	if err := installArtifacts(ctx, runner, content, content.size, token); err != nil {
		return Result{}, err
	}
	if err := startService(ctx, runner); err != nil {
		return Result{}, err
	}

	// Check that the agent works.
	agentClient, err := newAgent(token)
	if err != nil {
		return Result{}, fmt.Errorf("failed to prepare the agent client: %w", err)
	}
	if err := runCheck(ctx, agentClient, domain.EchoOkOperation, opts.AgentWait, opts.Out); err != nil {
		return Result{}, err
	}

	result := Result{}
	if generated {
		result.Token = token
	}

	return result, nil
}

// installArtifacts writes the environment file with the token, uploads the
// agent binary and writes the systemd unit.
func installArtifacts(ctx context.Context, runner Runner, content io.Reader, size int64, token string) error {
	envText := envFileText(token)
	if err := runner.Upload(ctx, strings.NewReader(envText), int64(len(envText)), envPath, rootOwner, 0o600); err != nil {
		return fmt.Errorf("failed to write %s: %w", envPath, err)
	}
	if err := interrupted(ctx); err != nil {
		return err
	}

	if err := runner.Upload(ctx, content, size, binaryPath, rootOwner, 0o755); err != nil {
		return fmt.Errorf("failed to upload the agent binary: %w", err)
	}
	if err := interrupted(ctx); err != nil {
		return err
	}

	if err := runner.Upload(ctx, strings.NewReader(UnitText), int64(len(UnitText)), unitPath, rootOwner, 0o644); err != nil {
		return fmt.Errorf("failed to write %s: %w", unitPath, err)
	}

	return interrupted(ctx)
}

// startService reloads systemd, enables the agent service and restarts it.
func startService(ctx context.Context, runner Runner) error {
	for _, argv := range [][]string{
		{"systemctl", "daemon-reload"},
		{"systemctl", "enable", "habapa"},
		{"systemctl", "restart", "habapa"},
	} {
		if _, err := runner.Run(ctx, argv); err != nil {
			return fmt.Errorf("failed to run %s: %w", strings.Join(argv, " "), err)
		}
	}

	return interrupted(ctx)
}

// interrupted reports an error when the context was canceled, so that no
// further step runs after an interruption.
func interrupted(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("the deployment was interrupted: %w", err)
	}

	return nil
}

// checkServer verifies that the server runs Linux with systemd.
func checkServer(ctx context.Context, runner Runner) error {
	res, err := runner.Run(ctx, []string{"uname", "-s"})
	if err != nil {
		return fmt.Errorf("failed to read the operating system of the server: %w", err)
	}

	osName := strings.TrimSpace(res.Output)
	if osName != "Linux" {
		return fmt.Errorf("the server runs %s, but habapm only supports Linux servers", osName)
	}

	if _, err := runner.Run(ctx, []string{"test", "-d", "/run/systemd/system"}); err != nil {
		return fmt.Errorf("the server does not run systemd as its service manager")
	}

	return nil
}

// selectBinary returns the agent binary to install: the file given with
// --agent-bin, or the embedded binary for the server's CPU architecture,
// decompressed while it streams.
func selectBinary(ctx context.Context, runner Runner, binaryFor func(arch string) (agentbin.AgentBinary, error), customPath string) (agentStream, error) {
	if customPath != "" {
		return selectCustomBinary(customPath)
	}

	res, err := runner.Run(ctx, []string{"uname", "-m"})
	if err != nil {
		return agentStream{}, fmt.Errorf("failed to read the CPU architecture of the server: %w", err)
	}

	arch, err := machineArch(strings.TrimSpace(res.Output))
	if err != nil {
		return agentStream{}, err
	}

	binary, err := binaryFor(arch)
	if err != nil {
		return agentStream{}, err
	}

	gz, err := gzip.NewReader(bytes.NewReader(binary.Data))
	if err != nil {
		return agentStream{}, fmt.Errorf("failed to decompress the embedded agent: %w", err)
	}

	return agentStream{ReadCloser: gz, size: binary.Size}, nil
}

// selectCustomBinary opens the given file as the agent binary to install.
// A file in gzip format is rejected, because the compressed agent binaries
// in dist are the files a developer is most likely to pass by mistake.
func selectCustomBinary(path string) (agentStream, error) {
	file, err := os.Open(path)
	if err != nil {
		return agentStream{}, fmt.Errorf("failed to open the custom agent binary %s: %w", path, err)
	}

	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return agentStream{}, fmt.Errorf("failed to stat the custom agent binary %s: %w", path, err)
	}

	var magic [2]byte
	if _, err := io.ReadFull(file, magic[:]); err != nil {
		_ = file.Close()
		return agentStream{}, fmt.Errorf("failed to read the custom agent binary %s: %w", path, err)
	}
	if magic[0] == 0x1f && magic[1] == 0x8b {
		_ = file.Close()
		return agentStream{}, fmt.Errorf("the custom agent binary must be an uncompressed binary, but %s is gzip-compressed", path)
	}

	if _, err := file.Seek(0, io.SeekStart); err != nil {
		_ = file.Close()
		return agentStream{}, fmt.Errorf("failed to rewind the custom agent binary %s: %w", path, err)
	}

	return agentStream{ReadCloser: file, size: info.Size()}, nil
}

// machineArch maps the machine name uname -m reports to the architecture
// name of the embedded binaries.
func machineArch(machine string) (string, error) {
	switch machine {
	case "x86_64":
		return "amd64", nil
	case "aarch64":
		return "arm64", nil
	default:
		return "", fmt.Errorf("the CPU architecture %s is not supported; habapm provides agent binaries for amd64 and arm64", machine)
	}
}

// envFileText renders the agent environment file for the token.
func envFileText(token string) string {
	return fmt.Sprintf("HABAPA_LISTEN_ADDR=%s\nHABAPA_API_TOKEN=%s\n", agentclient.AgentAddr, token)
}

// generateToken returns a random token for the agent API.
func generateToken() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("failed to generate an agent token: %w", err)
	}

	return hex.EncodeToString(buf), nil
}

// runCheck waits for the agent to answer, starts the given operation and
// requires the job to succeed with exit status 0 and the output OK. The job
// output is printed to userOut as it arrives.
func runCheck(ctx context.Context, agent AgentClient, operation string, wait time.Duration, userOut io.Writer) error {
	var job *gen.Job

	deadline := time.Now().Add(wait)
	for {
		var err error
		job, err = agent.StartOperation(ctx, operation)
		if err == nil {
			break
		}

		if time.Now().After(deadline) {
			return fmt.Errorf("the agent did not answer within %s: %w", wait, err)
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("interrupted while waiting for the agent: %w", ctx.Err())
		case <-time.After(agentProbeInterval):
		}
	}

	if userOut == nil {
		userOut = io.Discard
	}

	var out bytes.Buffer
	finished, err := agent.Wait(ctx, job.ID, io.MultiWriter(userOut, &out))
	if err != nil {
		return fmt.Errorf("failed to wait for the check job: %w", err)
	}

	if finished.Status != gen.JobStatusSucceeded {
		return fmt.Errorf("the check job did not succeed, its status is %s and its output is: %s", finished.Status, out.String())
	}

	if code, ok := finished.ExitCode.Get(); !ok || code != 0 {
		return fmt.Errorf("the check job did not exit with status 0, its output is: %s", out.String())
	}

	if strings.TrimSpace(out.String()) != "OK" {
		return fmt.Errorf("the check job did not print OK, its output is: %s", out.String())
	}

	return nil
}
