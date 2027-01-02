package sshx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	gossh "golang.org/x/crypto/ssh"

	"github.com/habaduday/haba-ctl/internal/domain"
)

// ErrRootAccessRequired is reported when sudo refuses to run a command
// without a password.
var ErrRootAccessRequired = errors.New("root or passwordless sudo access is required")

// sudoRefusalMarkers are fragments sudo prints when it refuses to run
// without a password.
var sudoRefusalMarkers = []string{
	"a password is required",
	"no tty present and no askpass program specified",
}

// Run runs one command on the server. The command is given as an argument
// list; every argument is quoted so that the remote shell passes it through
// unchanged. When the SSH user is not root, the command is raised with sudo,
// which never prompts for a password; buildCommand has the exact prefix.
func (c *Client) Run(ctx context.Context, argv []string) (domain.RunResult, error) {
	command := buildCommand(c.user, argv)

	output, ended, err := c.exec(ctx, command, nil)
	if err != nil {
		return domain.RunResult{}, err
	}

	result, runErr := reportResult(output, ended)
	if runErr != nil && isSudoRefusal(c.user, output) {
		return result, fmt.Errorf("%w: %s", ErrRootAccessRequired, output)
	}

	return result, runErr
}

// RunAsUser runs one command as the SSH user, without raising it with sudo.
// It is the only command that runs without sudo: the installation of a
// public key has to act as the user itself, because sudo may ask for a
// password on the server and authorized_keys has to belong to that user.
func (c *Client) RunAsUser(ctx context.Context, argv []string) (domain.RunResult, error) {
	output, ended, err := c.exec(ctx, quoteArgs(argv), nil)
	if err != nil {
		return domain.RunResult{}, err
	}

	return reportResult(output, ended)
}

// buildCommand renders the argument list as one command string for the
// remote shell. The decision to raise privileges is made for every command.
// A command of a non-root user is prefixed with env LC_ALL=C sudo -n --. The
// locale is forced because servers pass LANG and LC_* on to the session, and
// sudo answers in the language of the server unless it is forced to C, which
// would hide the refusal markers the client looks for. env is used because an
// assignment in front of a command is not portable to every login shell.
func buildCommand(user string, argv []string) string {
	command := quoteArgs(argv)
	if user != "root" {
		command = "env LC_ALL=C sudo -n -- " + command
	}

	return command
}

// quoteArgs quotes every argument for the remote shell, so that the shell
// passes the argument list to the program unchanged.
func quoteArgs(argv []string) string {
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		quoted[i] = shellQuote(arg)
	}

	return strings.Join(quoted, " ")
}

// reportResult turns the way the remote command ended into the result or an
// error.
func reportResult(output string, ended error) (domain.RunResult, error) {
	return domain.RunResult{Output: output, ExitCode: exitCodeOf(ended), Signal: signalOf(ended)}, reportError(output, ended)
}

// reportError renders the way a command ended as an error, or nil on
// success.
func reportError(output string, ended error) error {
	if ended == nil {
		return nil
	}

	var exitErr *gossh.ExitError
	if errors.As(ended, &exitErr) {
		if signal := exitErr.Signal(); signal != "" {
			return fmt.Errorf("the command was terminated by the signal SIG%s: %s", signal, output)
		}

		code := exitErr.ExitStatus()
		return fmt.Errorf("the command exited with status %d: %s", code, output)
	}

	var missing *gossh.ExitMissingError
	if errors.As(ended, &missing) {
		return fmt.Errorf("the command ended without an exit status: %s", output)
	}

	return ended
}

// exitCodeOf reports the exit status a command ended with, or 0 when it does
// not apply.
func exitCodeOf(ended error) int {
	var exitErr *gossh.ExitError
	if ended != nil && errors.As(ended, &exitErr) && exitErr.Signal() == "" {
		return exitErr.ExitStatus()
	}

	return 0
}

// signalOf reports the signal that terminated a command, or an empty string
// when it ended with an exit status.
func signalOf(ended error) string {
	var exitErr *gossh.ExitError
	if ended != nil && errors.As(ended, &exitErr) {
		return exitErr.Signal()
	}

	return ""
}

// exec runs one command string on the server and returns its combined output
// and how the command ended, as the session reports it. stdin, when it is not
// nil, is streamed to the command's standard input; otherwise the input is
// closed at once, so that a command that reads it sees the end of the file.
// The error is set when the command could not be run or the context was
// canceled, and no output is returned then, because the session may still be
// writing to its buffers. It is also set when stdin could not be read, together
// with the output and the exit of the command.
func (c *Client) exec(ctx context.Context, command string, stdin io.Reader) (output string, ended error, err error) {
	session, err := c.client.NewSession()
	if err != nil {
		return "", nil, fmt.Errorf("failed to open a session: %w", err)
	}
	defer session.Close()

	var stdout, stderr bytes.Buffer
	session.Stdout = &stdout
	session.Stderr = &stderr

	in, err := session.StdinPipe()
	if err != nil {
		return "", nil, fmt.Errorf("failed to open the command input: %w", err)
	}

	if err := session.Start(command); err != nil {
		return "", nil, fmt.Errorf("failed to start the command: %w", err)
	}

	// Wait joins the goroutines that copy the two output streams. Only after
	// it returned may the buffers be read.
	waited := make(chan error, 1)
	go func() {
		waited <- session.Wait()
	}()

	streamErr := streamInput(ctx, in, stdin)

	select {
	case ended = <-waited:
	case <-ctx.Done():
		_ = session.Close()
		return "", nil, fmt.Errorf("the command was canceled: %w", ctx.Err())
	}

	return combineOutput(&stdout, &stderr), ended, streamErr
}

// streamInput sends the content to the command's standard input and closes
// it. Without content the input is closed at once. A failure to write is not
// reported: it means that the remote command stopped reading, and the exit of
// the command says why. The context is checked between chunks, so that an
// interrupted upload stops sending.
func streamInput(ctx context.Context, in io.WriteCloser, content io.Reader) error {
	defer func() { _ = in.Close() }()

	if content == nil {
		return nil
	}

	buf := make([]byte, 32*1024)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		n, readErr := content.Read(buf)
		if n > 0 {
			if _, err := in.Write(buf[:n]); err != nil {
				return nil
			}
		}
		if errors.Is(readErr, io.EOF) {
			return nil
		}
		if readErr != nil {
			return fmt.Errorf("failed to read the content to upload: %w", readErr)
		}
	}
}

// combineOutput joins the two output streams of a command.
func combineOutput(stdout, stderr *bytes.Buffer) string {
	output := stdout.String()
	if stderr.Len() > 0 {
		if len(output) > 0 {
			output += "\n"
		}
		output += stderr.String()
	}

	return output
}

// shellQuote quotes a single argument for a POSIX shell, so that the shell
// passes it to the program unchanged.
func shellQuote(arg string) string {
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

// isSudoRefusal reports whether the output of a failed command looks like
// sudo refusing to run without a password.
func isSudoRefusal(user string, output string) bool {
	if user == "root" {
		return false
	}

	for _, marker := range sudoRefusalMarkers {
		if strings.Contains(output, marker) {
			return true
		}
	}

	return false
}
