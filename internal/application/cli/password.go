package cli

import (
	"fmt"
	"io"
	"os"

	"golang.org/x/term"

	"github.com/habaduday/haba-ctl/internal/infrastructure/sshx"
)

// terminalPasswordPrompt asks for the password of the SSH user on the
// terminal. The typed characters are not echoed; the question goes to the
// error stream, so that standard output carries command output only. An
// ended input or a failed read is a canceled prompt.
type terminalPasswordPrompt struct {
	out io.Writer
}

// NewTerminalPasswordPrompt returns the password prompt that asks on the
// given writer and reads the answer from the terminal.
func NewTerminalPasswordPrompt(out io.Writer) sshx.PasswordPrompt {
	return terminalPasswordPrompt{out: out}
}

func (p terminalPasswordPrompt) Ask(user, host string) (string, error) {
	if _, err := fmt.Fprintf(p.out, "Password for %s@%s: ", user, host); err != nil {
		return "", fmt.Errorf("failed to show the password prompt: %w", err)
	}

	// The password is read from the terminal with the echo turned off, not
	// from the command's input: a terminal has no way to turn its echo off.
	password, err := term.ReadPassword(int(os.Stdin.Fd()))
	if err != nil {
		return "", fmt.Errorf("failed to read the password: %w", err)
	}

	if _, err := fmt.Fprintln(p.out); err != nil {
		return "", fmt.Errorf("failed to end the password prompt: %w", err)
	}

	// The password leaves this function only through the return value, which
	// the connection keeps for the time of one attempt.
	return string(password), nil
}
