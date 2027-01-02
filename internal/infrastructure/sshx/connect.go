// Package sshx connects to servers over SSH, runs commands and uploads
// files. Every connection is verified against the host key pinned for the
// server; a server without a pinned key is confirmed by the user first.
package sshx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"github.com/habaduday/haba-ctl/internal/domain"
)

// connectTimeout bounds the TCP connection and the SSH handshake.
const connectTimeout = 15 * time.Second

// passwordAttempts bounds how often the bootstrap asks for the password:
// one ask per connection, and a refused password leads to a new connection.
const passwordAttempts = 3

// ErrHostKeyChanged is returned when a server presents a host key different
// from the one pinned for it.
var ErrHostKeyChanged = errors.New("the server's host key has changed")

// ErrHostKeyUnconfirmed is returned when the user does not confirm the
// fingerprint of a server without a pinned key.
var ErrHostKeyUnconfirmed = errors.New("the host key was not confirmed")

// ErrKeyNotAccepted is reported when a server refuses the private key.
var ErrKeyNotAccepted = errors.New("the server did not accept the private key")

// ErrPasswordNotAccepted is reported when a server refuses the password of
// the SSH user.
var ErrPasswordNotAccepted = errors.New("the server did not accept the password")

// ErrPasswordCanceled is returned when the user interrupts the password
// question or the input ends.
var ErrPasswordCanceled = errors.New("the password question was canceled")

// FingerprintPrompt asks the user to confirm the host key of a server. It
// shows the fingerprint and reports whether the user accepted the key.
type FingerprintPrompt interface {
	// Confirm shows the host and fingerprint and reports the user's answer.
	Confirm(host, fingerprint string) (bool, error)
}

// PasswordPrompt asks for the password of the SSH user.
type PasswordPrompt interface {
	// Ask reads the password of the user. An error means that the question
	// was canceled or the input failed.
	Ask(user, host string) (string, error)
}

// Bootstrap installs the public key on the server with the password of the
// SSH user, for the case that the server does not accept the key yet.
type Bootstrap struct {
	// Password asks for the password of the SSH user.
	Password PasswordPrompt
	// PublicKeyLine is the public key to add to the authorized keys of the
	// SSH user.
	PublicKeyLine string
	// Notices receives one-line notices about what happens on the server.
	Notices io.Writer
}

// Options carries the settings of a connection.
type Options struct {
	// Server is the entry of the server to connect to.
	Server domain.Server
	// Prompt confirms the fingerprint of a server without a pinned key. A
	// nil prompt makes such a connection fail instead of pinning silently.
	Prompt FingerprintPrompt
	// Save stores the pinned key when the user confirmed it.
	Save func(pinnedKey string) error
	// Bootstrap installs the public key with the user's password when the
	// server does not accept the key. When nil, a refused key is an error
	// and no password is asked.
	Bootstrap *Bootstrap
}

// Client is a verified SSH connection to a server.
type Client struct {
	client *gossh.Client
	user   string
}

// Connect opens a verified connection to the server. When the server has no
// pinned key, the host key is read on a probe that sends no credential, the
// fingerprint is shown to the prompt and the key is stored only on
// confirmation. A command runs on the server only after the key has been
// verified.
func Connect(ctx context.Context, opts Options) (*Client, error) {
	server := opts.Server

	signer, err := loadPrivateKey(server.KeyPath)
	if err != nil {
		return nil, err
	}

	if server.PinnedKey != "" {
		pinned, err := parsePinnedKey(server.PinnedKey)
		if err != nil {
			return nil, err
		}

		return dialVerified(ctx, server, signer, pinned, opts.Bootstrap)
	}

	if opts.Prompt == nil {
		return nil, fmt.Errorf(
			"the host key of %s is not pinned yet; run this command in a terminal to confirm the server's fingerprint",
			server.Address)
	}

	key, err := probeHostKey(ctx, server)
	if err != nil {
		return nil, err
	}

	confirmed, err := opts.Prompt.Confirm(server.Address, gossh.FingerprintSHA256(key))
	if err != nil {
		return nil, fmt.Errorf("failed to ask for the fingerprint of %s: %w", server.Address, err)
	}
	if !confirmed {
		return nil, fmt.Errorf("%w: %s", ErrHostKeyUnconfirmed, server.Address)
	}

	pinnedKey := strings.TrimSpace(string(gossh.MarshalAuthorizedKey(key)))
	if opts.Save != nil {
		if err := opts.Save(pinnedKey); err != nil {
			return nil, fmt.Errorf("failed to pin the host key of %s: %w", server.Address, err)
		}
	}

	return dialVerified(ctx, server, signer, key, opts.Bootstrap)
}

// Close closes the connection.
func (c *Client) Close() error {
	return c.client.Close()
}

// DialContext opens a TCP connection to addr through the SSH connection.
func (c *Client) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return c.client.DialContext(ctx, network, addr)
}

// loadPrivateKey reads and parses the private key at path. The key file must
// exist before any connection attempt.
func loadPrivateKey(path string) (gossh.Signer, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read the private key %s: %w", path, err)
	}

	signer, err := gossh.ParsePrivateKey(data)
	if err != nil {
		return nil, fmt.Errorf("failed to parse the private key %s: %w", path, err)
	}

	return signer, nil
}

// parsePinnedKey parses a pinned key stored as an OpenSSH authorized-key
// line.
func parsePinnedKey(line string) (gossh.PublicKey, error) {
	key, _, _, _, err := gossh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		return nil, fmt.Errorf("failed to parse the pinned host key: %w", err)
	}

	return key, nil
}

// probeHostKey reads the host key the server presents. The probe is one
// connection that ends right after the key exchange: its host-key callback
// records the presented key and returns an error, and it carries no
// authentication method, so no private key and no password is sent to a
// server whose fingerprint the user has not confirmed yet.
func probeHostKey(ctx context.Context, server domain.Server) (gossh.PublicKey, error) {
	var presented gossh.PublicKey

	config := &gossh.ClientConfig{
		User: server.User,
		HostKeyCallback: func(_ string, _ net.Addr, key gossh.PublicKey) error {
			presented = key

			return errors.New("the probe ends after the key exchange")
		},
	}

	_, err := dialAndHandshake(ctx, server, config)
	if presented == nil {
		// The connection failed before the server presented a key. Nothing is
		// pinned and no fingerprint is asked: the failure is reported as on
		// any connection.
		return nil, fmt.Errorf("failed to reach %s: %w", server.Address, err)
	}

	return presented, nil
}

// dialVerified opens a connection that refuses any host key other than the
// given one. With a bootstrap, the key is tried first and the password
// second; a refused password leads to a new connection, and the password is
// asked at most passwordAttempts times in total.
func dialVerified(ctx context.Context, server domain.Server, signer gossh.Signer, pinned gossh.PublicKey, bootstrap *Bootstrap) (*Client, error) {
	for attempt := 1; ; attempt++ {
		client, outcome, err := dialOnce(ctx, server, signer, pinned, bootstrap)
		switch outcome {
		case outcomeConnected:
			return client, nil
		case outcomePasswordConnected:
			return afterPasswordConnected(ctx, server, signer, pinned, bootstrap, client)
		case outcomeCanceled:
			return nil, err
		case outcomeFailure:
			if errors.Is(err, ErrHostKeyChanged) {
				return nil, err
			}

			return nil, fmt.Errorf("failed to connect to %s: %w", server.Address, err)
		case outcomeKeyRefused:
			if bootstrap == nil {
				return nil, fmt.Errorf("%w %s", ErrKeyNotAccepted, server.KeyPath)
			}

			return nil, fmt.Errorf("%w %s: the server %s allows neither a key nor a password login for %s; choose the public key of habapm in the provider's panel as habapm key show prints it, or use an SSH user that may log in with a password",
				ErrKeyNotAccepted, server.KeyPath, server.Address, server.User)
		case outcomePasswordRefused:
			if attempt >= passwordAttempts {
				return nil, fmt.Errorf("%w: asked %d times", ErrPasswordNotAccepted, passwordAttempts)
			}
		}
	}
}

// afterPasswordConnected installs the public key on the connection that
// authenticated with the password, closes it and connects again with the key
// alone. The deployment runs on the new connection, so that success is
// reported only once the key works.
func afterPasswordConnected(ctx context.Context, server domain.Server, signer gossh.Signer, pinned gossh.PublicKey, bootstrap *Bootstrap, client *Client) (*Client, error) {
	if err := installKey(ctx, client, bootstrap.PublicKeyLine); err != nil {
		_ = client.Close()

		return nil, fmt.Errorf("failed to install the key on %s: %w", server.Address, err)
	}
	_ = client.Close()

	if bootstrap.Notices != nil {
		if _, err := fmt.Fprintf(bootstrap.Notices, "Installed the public key of habapm on %s\n", server.Address); err != nil {
			return nil, fmt.Errorf("failed to print the notice: %w", err)
		}
	}

	client, err := dialVerified(ctx, server, signer, pinned, nil)
	if err != nil && errors.Is(err, ErrKeyNotAccepted) {
		return nil, fmt.Errorf("%w; possible causes: PubkeyAuthentication no, an AuthorizedKeysFile elsewhere, a home directory or .ssh directory that others may write, PermitRootLogin no", err)
	}

	return client, err
}

// attemptOutcome reports how one verified dial ended, so that the failure
// cases are told apart by recorded flags instead of error texts.
type attemptOutcome int

const (
	outcomeConnected attemptOutcome = iota
	// outcomePasswordConnected means the password authenticated the
	// connection after the key was refused.
	outcomePasswordConnected
	// outcomeKeyRefused means the key was offered and the handshake still
	// failed: the server accepts neither the key nor, with a bootstrap, a
	// password login.
	outcomeKeyRefused
	// outcomePasswordRefused means the password was asked and refused; the
	// next attempt is a new connection.
	outcomePasswordRefused
	// outcomeCanceled means the user canceled the password question.
	outcomeCanceled
	// outcomeFailure means the handshake failed before any credential was
	// sent, as on an unreachable server or a changed host key.
	outcomeFailure
)

// dialOnce makes one verified connection and reports how it ended. The
// connection tries the key first and, with a bootstrap, the password second
// and keyboard-interactive third.
func dialOnce(ctx context.Context, server domain.Server, signer gossh.Signer, pinned gossh.PublicKey, bootstrap *Bootstrap) (*Client, attemptOutcome, error) {
	keyOffered := false

	auth := []gossh.AuthMethod{
		gossh.PublicKeysCallback(func() ([]gossh.Signer, error) {
			keyOffered = true

			return []gossh.Signer{signer}, nil
		}),
	}

	var source *passwordSource
	if bootstrap != nil {
		source = &passwordSource{
			prompt:  bootstrap.Password,
			user:    server.User,
			host:    server.Address,
			notices: bootstrap.Notices,
		}

		auth = append(auth,
			gossh.PasswordCallback(source.take),
			gossh.KeyboardInteractive(source.answerQuestions),
		)
	}

	config := &gossh.ClientConfig{
		User: server.User,
		Auth: auth,
		HostKeyCallback: func(_ string, _ net.Addr, key gossh.PublicKey) error {
			if !keysEqual(key, pinned) {
				return fmt.Errorf("%w: %s", ErrHostKeyChanged, server.Address)
			}

			return nil
		},
	}

	client, err := dialAndHandshake(ctx, server, config)
	if err != nil {
		switch {
		case source == nil && keyOffered:
			// The key alone was refused.
			return nil, outcomeKeyRefused, err
		case source != nil && source.wasCanceled():
			return nil, outcomeCanceled, err
		case source != nil && source.wasAsked():
			return nil, outcomePasswordRefused, err
		case source != nil && keyOffered:
			return nil, outcomeKeyRefused, err
		default:
			return nil, outcomeFailure, err
		}
	}

	if source != nil && source.wasAsked() {
		// The key was refused and the password authenticated the connection.
		return &Client{client: client, user: server.User}, outcomePasswordConnected, nil
	}

	return &Client{client: client, user: server.User}, outcomeConnected, nil
}

// passwordSource answers the password questions of one connection. The first
// method that asks reads the password through the prompt; every later ask
// fails, so the password is sent at most once per connection. A canceled
// question is remembered, so that the next method fails without asking
// again.
type passwordSource struct {
	prompt  PasswordPrompt
	user    string
	host    string
	notices io.Writer

	asked    bool
	canceled bool
	password string
}

// take is the prompt of the password method.
func (s *passwordSource) take() (string, error) {
	password, err := s.read()
	if err != nil {
		return "", err
	}

	return password, nil
}

// answerQuestions is the challenge of the keyboard-interactive method. It
// answers every question with the password, so that a server that asks for
// something else refuses the answer and habapm reports that.
func (s *passwordSource) answerQuestions(_ string, _ string, questions []string, _ []bool) ([]string, error) {
	password, err := s.read()
	if err != nil {
		return nil, err
	}

	answers := make([]string, len(questions))
	for i := range answers {
		answers[i] = password
	}

	return answers, nil
}

// read returns the password of the prompt once and fails for every later
// ask.
func (s *passwordSource) read() (string, error) {
	if s.canceled {
		return "", ErrPasswordCanceled
	}
	if s.asked {
		return "", errors.New("the password was already sent on this connection")
	}
	s.asked = true

	if s.notices != nil {
		_, _ = fmt.Fprintf(s.notices, "The server %s did not accept the key; enter the password of %s@%s to install the key\n", s.host, s.user, s.host)
	}

	password, err := s.prompt.Ask(s.user, s.host)
	if err != nil {
		s.canceled = true

		return "", fmt.Errorf("%w: %w", ErrPasswordCanceled, err)
	}

	s.password = password

	return password, nil
}

func (s *passwordSource) wasAsked() bool {
	return s.asked
}

func (s *passwordSource) wasCanceled() bool {
	return s.canceled
}

// dialAndHandshake dials the server and runs the SSH handshake with the given
// configuration. On error the network connection is closed.
func dialAndHandshake(ctx context.Context, server domain.Server, config *gossh.ClientConfig) (*gossh.Client, error) {
	addr := net.JoinHostPort(server.Address, fmt.Sprint(server.Port))

	dialer := &net.Dialer{Timeout: connectTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("failed to dial %s: %w", addr, err)
	}

	// The configuration's Timeout covers the TCP connection only in this
	// version of the library, so the handshake itself is bounded here. The
	// context's deadline wins when it is earlier.
	deadline, boundedByContext := time.Now().Add(connectTimeout), false
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline, boundedByContext = ctxDeadline, true
	}
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("failed to bound the connection to %s: %w", addr, err)
	}

	sconn, chans, reqs, err := gossh.NewClientConn(conn, addr, config)
	if err != nil {
		_ = conn.Close()
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if boundedByContext && !time.Now().Before(deadline) {
			// The context's deadline ended the handshake. Its timer and the
			// connection's deadline are the same instant, and either can be
			// noticed first.
			return nil, context.DeadlineExceeded
		}

		return nil, err
	}

	// The connection itself gets no deadline: requests carry theirs.
	if err := conn.SetDeadline(time.Time{}); err != nil {
		_ = sconn.Close()
		return nil, fmt.Errorf("failed to unbound the connection to %s: %w", addr, err)
	}

	return gossh.NewClient(sconn, chans, reqs), nil
}

// keysEqual reports whether two public keys are the same key.
func keysEqual(a, b gossh.PublicKey) bool {
	return a.Type() == b.Type() && bytes.Equal(a.Marshal(), b.Marshal())
}
