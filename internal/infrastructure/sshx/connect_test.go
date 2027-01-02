package sshx_test

import (
	"context"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gossh "golang.org/x/crypto/ssh"

	"github.com/habaduday/haba-ctl/internal/domain"
	"github.com/habaduday/haba-ctl/internal/infrastructure/sshx"
	"github.com/habaduday/haba-ctl/internal/infrastructure/sshx/sshxtest"
)

// privilegePrefix is the prefix a command of a non-root user is raised with.
const privilegePrefix = "env LC_ALL=C sudo -n -- "

// fakePrompt is a fingerprint prompt that answers with a canned value and
// records what it was asked. onConfirm, when set, runs when the question is
// asked, so that a test can inspect the server at the moment of the question.
type fakePrompt struct {
	answer       bool
	onConfirm    func()
	hosts        []string
	fingerprints []string
}

func (p *fakePrompt) Confirm(host, fingerprint string) (bool, error) {
	if p.onConfirm != nil {
		p.onConfirm()
	}

	p.hosts = append(p.hosts, host)
	p.fingerprints = append(p.fingerprints, fingerprint)

	return p.answer, nil
}

// sudoSession returns a session function that records the command it
// receives and runs it as the local user, the way a server runs a command
// that sudo has raised.
func sudoSession(seen *string) sshxtest.SessionFunc {
	return func(ctx context.Context, user, command string, stdin io.Reader, stdout, stderr io.Writer) sshxtest.Result {
		*seen = command

		return sshxtest.ExecSession(ctx, user, strings.TrimPrefix(command, privilegePrefix), stdin, stdout, stderr)
	}
}

// serverEntry returns a server entry for the test server using its client
// key.
func serverEntry(t *testing.T, s *sshxtest.Server, user string) domain.Server {
	t.Helper()

	return domain.Server{
		Name:    "test",
		Address: "127.0.0.1",
		Port:    s.Port(),
		User:    user,
		KeyPath: s.ClientKeyFile(),
	}
}

// connectTest opens a verified connection to the test server as the given
// user, with the server's host key pinned, and closes it when the test ends.
func connectTest(t *testing.T, s *sshxtest.Server, user string) *sshx.Client {
	t.Helper()

	server := serverEntry(t, s, user)
	server.PinnedKey = s.HostKeyLine()

	client, err := sshx.Connect(context.Background(), sshx.Options{Server: server})
	require.NoError(t, err)
	t.Cleanup(func() { _ = client.Close() })

	return client
}

// silentListener returns the port of a listener on 127.0.0.1 that accepts
// connections and never answers them. The listener is closed when the test
// ends.
func silentListener(t *testing.T) int {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		// Every connection stays open and silent until the listener closes.
		var held []net.Conn
		defer func() {
			for _, conn := range held {
				_ = conn.Close()
			}
		}()

		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			held = append(held, conn)
		}
	}()

	return listener.Addr().(*net.TCPAddr).Port
}

// parseHostKey returns the host key the test server presents.
func parseHostKey(t *testing.T, s *sshxtest.Server) gossh.PublicKey {
	t.Helper()

	key, _, _, _, err := gossh.ParseAuthorizedKey([]byte(s.HostKeyLine()))
	require.NoError(t, err)

	return key
}

// closingListener returns the port of a listener on 127.0.0.1 that accepts
// connections and closes them at once, so that an SSH handshake fails before
// the server presents a host key. The listener is closed when the test ends.
func closingListener(t *testing.T) int {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	go func() {
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			_ = conn.Close()
		}
	}()

	return listener.Addr().(*net.TCPAddr).Port
}

func TestConnect_VerifiesTheHostKey(t *testing.T) {
	t.Parallel()

	t.Run("when_the_key_file_is_missing_then_the_error_names_the_key_and_no_connection_is_attempted", func(t *testing.T) {
		t.Parallel()

		// Given
		s := sshxtest.New(t, nil)
		entry := serverEntry(t, s, "root")
		entry.KeyPath = filepath.Join(t.TempDir(), "missing-key")

		// When
		client, err := sshx.Connect(context.Background(), sshx.Options{Server: entry})

		// Then
		require.Error(t, err)
		assert.Nil(t, client)
		assert.Contains(t, err.Error(), entry.KeyPath)
		assert.Zero(t, s.ExecCount(), "no command must run without a key")
	})

	t.Run("when_the_pinned_key_matches_then_the_connection_works", func(t *testing.T) {
		t.Parallel()

		// Given
		s := sshxtest.New(t, nil)
		entry := serverEntry(t, s, "root")
		entry.PinnedKey = s.HostKeyLine()

		// When
		client, err := sshx.Connect(context.Background(), sshx.Options{Server: entry})
		require.NoError(t, err)
		t.Cleanup(func() { _ = client.Close() })

		// Then
		res, runErr := client.Run(context.Background(), []string{"echo", "hello"})
		require.NoError(t, runErr)
		assert.Equal(t, "hello\n", res.Output)
	})

	t.Run("when_the_host_key_changed_then_the_connection_is_refused_and_no_command_runs", func(t *testing.T) {
		t.Parallel()

		// Given a pinned key from one server and a different server presenting a
		// different host key
		pinned := sshxtest.New(t, nil)
		s := sshxtest.New(t, nil)
		entry := serverEntry(t, s, "root")
		entry.PinnedKey = pinned.HostKeyLine()

		// When
		client, err := sshx.Connect(context.Background(), sshx.Options{Server: entry})

		// Then
		require.ErrorIs(t, err, sshx.ErrHostKeyChanged)
		assert.Nil(t, client)
		assert.Zero(t, s.ExecCount(), "no command must run on a server with a changed key")
	})

	t.Run("when_the_server_is_unpinned_and_confirmed_then_the_key_is_stored_and_the_connection_works", func(t *testing.T) {
		t.Parallel()

		// Given
		s := sshxtest.New(t, nil)
		entry := serverEntry(t, s, "root")
		var saved string
		prompt := &fakePrompt{answer: true}

		// When
		client, err := sshx.Connect(context.Background(), sshx.Options{
			Server: entry,
			Prompt: prompt,
			Save:   func(pinnedKey string) error { saved = pinnedKey; return nil },
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = client.Close() })

		// Then
		assert.Equal(t, s.HostKeyLine(), saved, "the presented key must be stored as the pinned key")
		require.Len(t, prompt.hosts, 1)
		assert.Equal(t, entry.Address, prompt.hosts[0])
		require.Len(t, prompt.fingerprints, 1)
		assert.Equal(t, gossh.FingerprintSHA256(parseHostKey(t, s)), prompt.fingerprints[0])
		assert.Zero(t, s.ExecCount(), "fetching the key must run no command")
	})

	t.Run("when_the_server_is_unpinned_and_rejected_then_nothing_is_stored_and_no_command_runs", func(t *testing.T) {
		t.Parallel()

		// Given
		s := sshxtest.New(t, nil)
		entry := serverEntry(t, s, "root")
		saveCalled := false
		prompt := &fakePrompt{answer: false}

		// When
		client, err := sshx.Connect(context.Background(), sshx.Options{
			Server: entry,
			Prompt: prompt,
			Save:   func(pinnedKey string) error { saveCalled = true; return nil },
		})

		// Then
		require.ErrorIs(t, err, sshx.ErrHostKeyUnconfirmed)
		assert.Nil(t, client)
		assert.False(t, saveCalled)
		assert.Zero(t, s.ExecCount())
	})

	t.Run("when_the_server_is_unpinned_and_no_prompt_is_given_then_the_error_explains_that_a_terminal_is_needed", func(t *testing.T) {
		t.Parallel()

		// Given
		s := sshxtest.New(t, nil)
		entry := serverEntry(t, s, "root")

		// When
		client, err := sshx.Connect(context.Background(), sshx.Options{Server: entry})

		// Then
		require.Error(t, err)
		assert.Nil(t, client)
		assert.ErrorContains(t, err, "terminal")
		assert.Zero(t, s.ExecCount())
	})

	t.Run("when_saving_the_pinned_key_fails_then_the_connection_fails", func(t *testing.T) {
		t.Parallel()

		// Given
		s := sshxtest.New(t, nil)
		entry := serverEntry(t, s, "root")
		saveErr := errors.New("disk on fire")
		prompt := &fakePrompt{answer: true}

		// When
		client, err := sshx.Connect(context.Background(), sshx.Options{
			Server: entry,
			Prompt: prompt,
			Save:   func(pinnedKey string) error { return saveErr },
		})

		// Then
		require.Error(t, err)
		assert.Nil(t, client)
		assert.ErrorIs(t, err, saveErr)
	})

	t.Run("when_the_server_is_unpinned_then_no_authentication_attempt_precedes_the_fingerprint_question", func(t *testing.T) {
		t.Parallel()

		// Given
		s := sshxtest.New(t, nil)
		entry := serverEntry(t, s, "root")
		var attemptsAtQuestion int
		prompt := &fakePrompt{
			answer:    true,
			onConfirm: func() { attemptsAtQuestion = s.AuthAttempts() },
		}

		// When
		client, err := sshx.Connect(context.Background(), sshx.Options{
			Server: entry,
			Prompt: prompt,
			Save:   func(pinnedKey string) error { return nil },
		})
		require.NoError(t, err)
		t.Cleanup(func() { _ = client.Close() })

		// Then
		assert.Zero(t, attemptsAtQuestion, "the probe must send no credential before the fingerprint question")
		assert.Equal(t, 1, s.AuthAttempts(), "only the verified connection after the confirmation authenticates")
	})

	t.Run("when_the_server_presents_no_key_then_the_failure_is_reported_without_a_question_and_nothing_is_pinned", func(t *testing.T) {
		t.Parallel()

		// Given
		s := sshxtest.New(t, nil)
		entry := serverEntry(t, s, "root")
		entry.Port = closingListener(t)
		saveCalled := false
		prompt := &fakePrompt{answer: true}

		// When
		client, err := sshx.Connect(context.Background(), sshx.Options{
			Server: entry,
			Prompt: prompt,
			Save:   func(pinnedKey string) error { saveCalled = true; return nil },
		})

		// Then
		require.Error(t, err)
		assert.Nil(t, client)
		assert.ErrorContains(t, err, "failed to reach")
		assert.Empty(t, prompt.hosts, "no fingerprint must be asked when the server presented no key")
		assert.False(t, saveCalled, "nothing must be pinned for a server that presented no key")
	})

	t.Run("when_the_key_is_not_accepted_on_an_unpinned_server_then_the_fingerprint_is_asked_first_and_the_key_stays_pinned", func(t *testing.T) {
		t.Parallel()

		// Given a server that accepts only its own client key, and an entry that
		// presents the client key of a second server, so that the probe reads
		// the host key but the verified connection cannot authenticate
		s := sshxtest.New(t, nil)
		other := sshxtest.New(t, nil)
		entry := serverEntry(t, s, "root")
		entry.KeyPath = other.ClientKeyFile()
		var saved string
		prompt := &fakePrompt{answer: true}

		// When
		client, err := sshx.Connect(context.Background(), sshx.Options{
			Server: entry,
			Prompt: prompt,
			Save:   func(pinnedKey string) error { saved = pinnedKey; return nil },
		})

		// Then
		require.Error(t, err)
		assert.Nil(t, client)
		assert.ErrorIs(t, err, sshx.ErrKeyNotAccepted, "the refusal of the key is reported after the question")
		assert.ErrorContains(t, err, entry.KeyPath, "the error names the key file")
		require.Len(t, prompt.hosts, 1, "the fingerprint is asked before the refusal is reported")
		assert.Equal(t, s.HostKeyLine(), saved, "the key the user confirmed stays pinned")
		assert.Zero(t, s.ExecCount())
	})
}

func TestConnect_WhenServerNeverCompletesHandshake_ThenContextDeadlineHonored(t *testing.T) {
	t.Parallel()

	// Given a listener that accepts connections and never answers them, and
	// a server entry whose key is pinned, so that no key is fetched
	s := sshxtest.New(t, nil)
	entry := serverEntry(t, s, "root")
	entry.PinnedKey = s.HostKeyLine()
	entry.Port = silentListener(t)

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	// When
	start := time.Now()
	client, err := sshx.Connect(ctx, sshx.Options{Server: entry})
	elapsed := time.Since(start)

	// Then
	require.Error(t, err)
	assert.Nil(t, client)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, elapsed, 5*time.Second, "the connection must end at the context's deadline, long before the 15 s connect timeout")
}
