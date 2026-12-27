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

	"github.com/habaduday/haba-proxy/internal/domain"
	"github.com/habaduday/haba-proxy/internal/infrastructure/sshx"
	"github.com/habaduday/haba-proxy/internal/infrastructure/sshx/sshxtest"
)

// privilegePrefix is the prefix a command of a non-root user is raised with.
const privilegePrefix = "env LC_ALL=C sudo -n -- "

// fakePrompt is a fingerprint prompt that answers with a canned value and
// records what it was asked.
type fakePrompt struct {
	answer       bool
	hosts        []string
	fingerprints []string
}

func (p *fakePrompt) Confirm(host, fingerprint string) (bool, error) {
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

func TestConnect_WhenKeyFileMissing_ThenErrorNamesKeyAndNoConnectionAttempt(t *testing.T) {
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
}

func TestConnect_WhenPinnedKeyMatches_ThenConnectionWorks(t *testing.T) {
	// Given
	s := sshxtest.New(t, nil)
	entry := serverEntry(t, s, "root")
	entry.PinnedKey = s.HostKeyLine()

	// When
	client, err := sshx.Connect(context.Background(), sshx.Options{Server: entry})
	require.NoError(t, err)
	defer client.Close()

	// Then
	res, runErr := client.Run(context.Background(), []string{"echo", "hello"})
	require.NoError(t, runErr)
	assert.Equal(t, "hello\n", res.Output)
}

func TestConnect_WhenHostKeyChanged_ThenRefusedAndNoCommandRuns(t *testing.T) {
	// Given a pinned key from one server and a different server presenting a
	// different host key
	pinned := sshxtest.New(t, nil)
	hostKey := pinned.HostKeyLine()

	rebuilt := sshxtest.New(t, nil)
	entry := serverEntry(t, rebuilt, "root")
	entry.PinnedKey = hostKey

	// When
	client, err := sshx.Connect(context.Background(), sshx.Options{Server: entry})

	// Then
	require.ErrorIs(t, err, sshx.ErrHostKeyChanged)
	assert.Nil(t, client)
	assert.Zero(t, rebuilt.ExecCount(), "no command must run on a server with a changed key")
}

func TestConnect_WhenServerUnpinnedAndConfirmed_ThenKeyIsStoredAndConnectionWorks(t *testing.T) {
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
	defer client.Close()

	// Then
	assert.Equal(t, s.HostKeyLine(), saved, "the presented key must be stored as the pinned key")
	require.Len(t, prompt.hosts, 1)
	assert.Equal(t, entry.Address, prompt.hosts[0])
	require.Len(t, prompt.fingerprints, 1)
	assert.Equal(t, gossh.FingerprintSHA256(parseHostKey(t, s)), prompt.fingerprints[0])
	assert.Zero(t, s.ExecCount(), "fetching the key must run no command")
}

func TestConnect_WhenServerUnpinnedAndRejected_ThenNothingStoredAndNoCommand(t *testing.T) {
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
}

func TestConnect_WhenServerUnpinnedAndNoPrompt_ThenFailsWithExplanation(t *testing.T) {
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
}

func TestConnect_WhenSaveFails_ThenConnectionFails(t *testing.T) {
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
}

// parseHostKey returns the host key the test server presents.
func parseHostKey(t *testing.T, s *sshxtest.Server) gossh.PublicKey {
	t.Helper()

	key, _, _, _, err := gossh.ParseAuthorizedKey([]byte(s.HostKeyLine()))
	require.NoError(t, err)

	return key
}

func TestConnect_WhenServerNeverCompletesHandshake_ThenContextDeadlineHonored(t *testing.T) {
	// Given a listener that accepts connections and never answers them, and
	// a server entry whose key is pinned, so that no key is fetched
	s := sshxtest.New(t, nil)
	silent, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = silent.Close() })
	go func() {
		// Every connection stays open and silent until the listener closes.
		var held []net.Conn
		defer func() {
			for _, conn := range held {
				_ = conn.Close()
			}
		}()

		for {
			conn, acceptErr := silent.Accept()
			if acceptErr != nil {
				return
			}
			held = append(held, conn)
		}
	}()

	entry := serverEntry(t, s, "root")
	entry.PinnedKey = s.HostKeyLine()
	entry.Port = silent.Addr().(*net.TCPAddr).Port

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

func TestConnect_WhenKeyIsNotAcceptedOnUnpinnedServer_ThenNoPromptAndNothingPinned(t *testing.T) {
	// Given a server that accepts only its own client key, and an entry that
	// presents the client key of a second server, so that the handshake
	// fails after the host key was exchanged
	s := sshxtest.New(t, nil)
	other := sshxtest.New(t, nil)
	entry := serverEntry(t, s, "root")
	entry.KeyPath = other.ClientKeyFile()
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
	assert.Empty(t, prompt.hosts, "the fingerprint must not be asked before the server accepted the key")
	assert.False(t, saveCalled, "nothing must be pinned for a server that did not accept the key")
	assert.Zero(t, s.ExecCount())
}
