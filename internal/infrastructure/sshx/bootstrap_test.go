package sshx_test

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-ctl/internal/domain"
	"github.com/habaduday/haba-ctl/internal/infrastructure/sshx"
	"github.com/habaduday/haba-ctl/internal/infrastructure/sshx/sshxtest"
)

// fakePasswordPrompt answers with a canned password and records the asks.
type fakePasswordPrompt struct {
	password string
	failWith error
	asks     int
	users    []string
	hosts    []string
}

func (p *fakePasswordPrompt) Ask(user, host string) (string, error) {
	p.asks++
	p.users = append(p.users, user)
	p.hosts = append(p.hosts, host)

	if p.failWith != nil {
		return "", p.failWith
	}

	return p.password, nil
}

// keyFromOtherServer returns a key path the test server does not accept: the
// client key of a second server.
func keyFromOtherServer(t *testing.T, s *sshxtest.Server) string {
	t.Helper()

	other := sshxtest.New(t, nil)

	return other.ClientKeyFile()
}

// noticeBuffer collects the notices of the bootstrap.
type noticeBuffer struct {
	lines []string
}

func (n *noticeBuffer) Write(p []byte) (int, error) {
	n.lines = append(n.lines, string(p))

	return len(p), nil
}

// connectOptions returns options for the entry with a bootstrap that uses
// the prompt and reports notices.
func connectOptions(entry domain.Server, prompt sshx.PasswordPrompt, notices io.Writer) sshx.Options {
	return sshx.Options{
		Server: entry,
		Prompt: &fakePrompt{answer: true},
		Bootstrap: &sshx.Bootstrap{
			Password:      prompt,
			PublicKeyLine: "ssh-ed25519 AAAA bootstrap",
			Notices:       notices,
		},
	}
}

// passwordServer returns a pinned server that refuses the entry's key and
// accepts the given password for root.
func passwordServer(t *testing.T, methods ...sshxtest.Option) (*sshxtest.Server, domain.Server) {
	t.Helper()

	s := sshxtest.New(t, nil, methods...)
	entry := serverEntry(t, s, "root")
	entry.PinnedKey = s.HostKeyLine()
	entry.KeyPath = keyFromOtherServer(t, s)

	return s, entry
}

func TestConnect_BootstrapsWithThePassword(t *testing.T) {
	t.Parallel()

	t.Run("when_the_server_has_the_key_then_the_connection_authenticates_and_nothing_calls_the_prompt", func(t *testing.T) {
		t.Parallel()

		// Given a server whose host key is pinned and that accepts the key of
		// the entry, with a bootstrap enabled
		s := sshxtest.New(t, nil,
			sshxtest.WithPassword("root", "secret"),
			sshxtest.WithKeyboardInteractive("root", "secret"))
		entry := serverEntry(t, s, "root")
		entry.PinnedKey = s.HostKeyLine()
		prompt := &fakePasswordPrompt{password: "secret"}

		// When
		client, err := sshx.Connect(context.Background(), connectOptions(entry, prompt, io.Discard))
		require.NoError(t, err)
		t.Cleanup(func() { _ = client.Close() })

		// Then
		assert.Zero(t, prompt.asks, "the server has the key, so no password is asked")
		assert.Zero(t, s.PasswordSubmissions(), "no password is sent")
		res, runErr := client.Run(context.Background(), []string{"echo", "hello"})
		require.NoError(t, runErr)
		assert.Equal(t, "hello\n", res.Output)
	})

	t.Run("when_the_password_is_refused_then_it_is_asked_again_three_times_in_total_and_reported", func(t *testing.T) {
		t.Parallel()

		// Given a server that refuses every password
		s, entry := passwordServer(t, sshxtest.WithPassword("root", "secret"))
		prompt := &fakePasswordPrompt{password: "wrong"}

		// When
		client, err := sshx.Connect(context.Background(), connectOptions(entry, prompt, io.Discard))

		// Then
		require.Error(t, err)
		assert.Nil(t, client)
		assert.ErrorIs(t, err, sshx.ErrPasswordNotAccepted)
		assert.Equal(t, 3, prompt.asks, "each attempt is a new connection, and there are three attempts")
		assert.Equal(t, 3, s.PasswordSubmissions())
	})

	t.Run("when_the_server_offers_neither_method_then_it_is_reported_and_nothing_is_asked", func(t *testing.T) {
		t.Parallel()

		// Given a server that accepts no password authentication for the user
		s, entry := passwordServer(t)
		prompt := &fakePasswordPrompt{password: "secret"}

		// When
		client, err := sshx.Connect(context.Background(), connectOptions(entry, prompt, io.Discard))

		// Then
		require.Error(t, err)
		assert.Nil(t, client)
		assert.ErrorIs(t, err, sshx.ErrKeyNotAccepted)
		assert.ErrorContains(t, err, "neither a key nor a password login")
		assert.Zero(t, prompt.asks, "no password may be asked when the server offers none")
		assert.Zero(t, s.PasswordSubmissions())
	})

	t.Run("when_the_prompt_is_canceled_then_the_connection_stops_and_nothing_is_asked_more", func(t *testing.T) {
		t.Parallel()

		// Given a server that allows a password login and a prompt whose input
		// ended
		s, entry := passwordServer(t, sshxtest.WithPassword("root", "secret"))
		prompt := &fakePasswordPrompt{failWith: errors.New("the input ended")}

		// When
		client, err := sshx.Connect(context.Background(), connectOptions(entry, prompt, io.Discard))

		// Then
		require.Error(t, err)
		assert.Nil(t, client)
		assert.ErrorIs(t, err, sshx.ErrPasswordCanceled)
		assert.Equal(t, 1, prompt.asks, "a canceled question ends the attempt at once")
		assert.Zero(t, s.PasswordSubmissions(), "the canceled password is never sent")
	})

	t.Run("when_the_bootstrap_is_absent_then_a_refused_key_is_an_error_that_names_the_key_file", func(t *testing.T) {
		t.Parallel()

		// Given a server that does not accept the key, without a bootstrap
		s, entry := passwordServer(t, sshxtest.WithPassword("root", "secret"))

		// When
		client, err := sshx.Connect(context.Background(), sshx.Options{Server: entry})

		// Then
		require.Error(t, err)
		assert.Nil(t, client)
		assert.ErrorIs(t, err, sshx.ErrKeyNotAccepted)
		assert.ErrorContains(t, err, entry.KeyPath)
		assert.Zero(t, s.PasswordSubmissions(), "no password is sent without a bootstrap")
	})
}

// The tests of the installation run the install command for real on the
// local shell, so they point HOME at a temporary directory and cannot run in
// parallel; this is the paralleltest linter exception.
func TestConnect_WhenThePasswordAuthenticates_ThenTheKeyIsInstalled(t *testing.T) {
	t.Run("when_the_server_offers_the_password_alone_then_it_is_asked_once_and_the_key_is_installed", func(t *testing.T) {
		// Given
		home := t.TempDir()
		t.Setenv("HOME", home)
		s, entry := passwordServer(t, sshxtest.WithPassword("root", "secret"))
		prompt := &fakePasswordPrompt{password: "secret"}
		notices := &noticeBuffer{}

		// When the server keeps refusing the key after the installation
		client, err := sshx.Connect(context.Background(), connectOptions(entry, prompt, notices))

		// Then the failure names the key file and its possible causes
		require.Error(t, err)
		assert.Nil(t, client)
		assert.ErrorIs(t, err, sshx.ErrKeyNotAccepted)
		assert.ErrorContains(t, err, entry.KeyPath)
		assert.ErrorContains(t, err, "PubkeyAuthentication no")
		assert.ErrorContains(t, err, "PermitRootLogin no")

		assert.Equal(t, 1, prompt.asks, "the password is asked once per connection")
		assert.Equal(t, 1, s.PasswordSubmissions())
		require.Len(t, notices.lines, 2, "one notice before the question and one when the key is installed")
		assert.Contains(t, notices.lines[0], "did not accept the key")
		assert.Contains(t, notices.lines[1], "Installed the public key")

		// And the key is in the authorized keys with the right modes
		info, statErr := os.Stat(filepath.Join(home, ".ssh"))
		require.NoError(t, statErr)
		assert.Equal(t, os.FileMode(0o700), info.Mode().Perm(), "a missing .ssh directory is created with mode 0700")
		info, statErr = os.Stat(filepath.Join(home, ".ssh", "authorized_keys"))
		require.NoError(t, statErr)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "a new authorized_keys gets mode 0600")
		data, readErr := os.ReadFile(filepath.Join(home, ".ssh", "authorized_keys"))
		require.NoError(t, readErr)
		assert.Equal(t, "ssh-ed25519 AAAA bootstrap\n", string(data))
	})

	t.Run("when_the_server_offers_only_keyboard_interactive_then_the_password_answers_its_question", func(t *testing.T) {
		// Given
		home := t.TempDir()
		t.Setenv("HOME", home)
		_, entry := passwordServer(t, sshxtest.WithKeyboardInteractive("root", "secret"))
		prompt := &fakePasswordPrompt{password: "secret"}

		// When
		_, err := sshx.Connect(context.Background(), connectOptions(entry, prompt, io.Discard))
		require.Error(t, err, "the test server keeps refusing the key after the installation")

		// Then
		assert.Equal(t, 1, prompt.asks)
		data, readErr := os.ReadFile(filepath.Join(home, ".ssh", "authorized_keys"))
		require.NoError(t, readErr)
		assert.Equal(t, "ssh-ed25519 AAAA bootstrap\n", string(data))
	})

	t.Run("when_the_server_offers_both_methods_then_it_receives_the_password_once", func(t *testing.T) {
		// Given a server that offers both password methods, so that the
		// password method is asked first
		home := t.TempDir()
		t.Setenv("HOME", home)
		s, entry := passwordServer(t,
			sshxtest.WithPassword("root", "secret"),
			sshxtest.WithKeyboardInteractive("root", "secret"))
		prompt := &fakePasswordPrompt{password: "secret"}

		// When
		_, err := sshx.Connect(context.Background(), connectOptions(entry, prompt, io.Discard))
		require.Error(t, err, "the test server keeps refusing the key after the installation")

		// Then
		assert.Equal(t, 1, prompt.asks, "the source answers the first method that asks")
		assert.Equal(t, 1, s.PasswordSubmissions(), "the password method authenticated, so keyboard-interactive never asks")
		assert.Equal(t, 2, s.AuthAttempts(), "the connection after the installation offers the key only")
	})

	t.Run("when_the_installation_runs_again_then_no_second_line_is_added", func(t *testing.T) {
		// Given a deployment that installed the key already
		home := t.TempDir()
		t.Setenv("HOME", home)
		_, entry := passwordServer(t, sshxtest.WithPassword("root", "secret"))
		prompt := &fakePasswordPrompt{password: "secret"}
		_, err := sshx.Connect(context.Background(), connectOptions(entry, prompt, io.Discard))
		require.Error(t, err)

		// When the installation runs again
		_, err = sshx.Connect(context.Background(), connectOptions(entry, prompt, io.Discard))
		require.Error(t, err)

		// Then
		data, readErr := os.ReadFile(filepath.Join(home, ".ssh", "authorized_keys"))
		require.NoError(t, readErr)
		assert.Equal(t, "ssh-ed25519 AAAA bootstrap\n", string(data), "the whole-line check adds the key only once")
	})

	t.Run("when_an_authorized_keys_exists_then_it_keeps_its_mode_and_gains_the_line", func(t *testing.T) {
		// Given
		home := t.TempDir()
		t.Setenv("HOME", home)
		require.NoError(t, os.MkdirAll(filepath.Join(home, ".ssh"), 0o700))
		existing := "ssh-ed25519 AAAA existing\n"
		require.NoError(t, os.WriteFile(filepath.Join(home, ".ssh", "authorized_keys"), []byte(existing), 0o644))
		_, entry := passwordServer(t, sshxtest.WithPassword("root", "secret"))
		prompt := &fakePasswordPrompt{password: "secret"}

		// When
		_, err := sshx.Connect(context.Background(), connectOptions(entry, prompt, io.Discard))
		require.Error(t, err)

		// Then
		info, statErr := os.Stat(filepath.Join(home, ".ssh", "authorized_keys"))
		require.NoError(t, statErr)
		assert.Equal(t, os.FileMode(0o644), info.Mode().Perm(), "an existing file keeps its mode")
		data, readErr := os.ReadFile(filepath.Join(home, ".ssh", "authorized_keys"))
		require.NoError(t, readErr)
		assert.Equal(t, existing+"ssh-ed25519 AAAA bootstrap\n", string(data))
	})
}
