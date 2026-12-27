// Package sshx connects to servers over SSH, runs commands and uploads
// files. Every connection is verified against the host key pinned for the
// server; a server without a pinned key is confirmed by the user first.
package sshx

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"github.com/habaduday/haba-proxy/internal/domain"
)

// connectTimeout bounds the TCP connection and the SSH handshake.
const connectTimeout = 15 * time.Second

// ErrHostKeyChanged is returned when a server presents a host key different
// from the one pinned for it.
var ErrHostKeyChanged = errors.New("the server's host key has changed")

// ErrHostKeyUnconfirmed is returned when the user does not confirm the
// fingerprint of a server without a pinned key.
var ErrHostKeyUnconfirmed = errors.New("the host key was not confirmed")

// FingerprintPrompt asks the user to confirm the host key of a server. It
// shows the fingerprint and reports whether the user accepted the key.
type FingerprintPrompt interface {
	// Confirm shows the host and fingerprint and reports the user's answer.
	Confirm(host, fingerprint string) (bool, error)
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
}

// Client is a verified SSH connection to a server.
type Client struct {
	client *gossh.Client
	user   string
}

// Connect opens a verified connection to the server. When the server has no
// pinned key, the key is fetched on a connection that runs no command, the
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

		return dialVerified(ctx, server, signer, pinned)
	}

	if opts.Prompt == nil {
		return nil, fmt.Errorf(
			"the host key of %s is not pinned yet; run this command in a terminal to confirm the server's fingerprint",
			server.Address)
	}

	key, err := fetchHostKey(ctx, server, signer)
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

	return dialVerified(ctx, server, signer, key)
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

// fetchHostKey reads the host key the server presents. The connection runs no
// command: it only reads the key.
func fetchHostKey(ctx context.Context, server domain.Server, signer gossh.Signer) (gossh.PublicKey, error) {
	var presented gossh.PublicKey

	config := &gossh.ClientConfig{
		User: server.User,
		Auth: []gossh.AuthMethod{gossh.PublicKeys(signer)},
		HostKeyCallback: func(_ string, _ net.Addr, key gossh.PublicKey) error {
			presented = key
			return nil
		},
	}

	client, err := dialAndHandshake(ctx, server, config)
	if client != nil {
		defer client.Close()
	}
	if err != nil {
		// The handshake ran with host-key checking off only to read the key.
		// When it failed, nothing is pinned and the failure is reported as on
		// any connection: a prompt is useful only after the connection has
		// authenticated.
		return nil, fmt.Errorf("failed to reach %s: %w", server.Address, err)
	}

	if presented == nil {
		return nil, fmt.Errorf("the server %s presented no host key", server.Address)
	}

	return presented, nil
}

// dialVerified opens a connection that refuses any host key other than the
// given one.
func dialVerified(ctx context.Context, server domain.Server, signer gossh.Signer, pinned gossh.PublicKey) (*Client, error) {
	config := &gossh.ClientConfig{
		User: server.User,
		Auth: []gossh.AuthMethod{gossh.PublicKeys(signer)},
		HostKeyCallback: func(_ string, _ net.Addr, key gossh.PublicKey) error {
			if !keysEqual(key, pinned) {
				return fmt.Errorf("%w: %s", ErrHostKeyChanged, server.Address)
			}

			return nil
		},
	}

	client, err := dialAndHandshake(ctx, server, config)
	if err != nil {
		if errors.Is(err, ErrHostKeyChanged) {
			return nil, err
		}

		return nil, fmt.Errorf("failed to connect to %s: %w", server.Address, err)
	}

	return &Client{client: client, user: server.User}, nil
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
