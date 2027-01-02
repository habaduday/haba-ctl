// Package sshxtest provides an in-process SSH server for tests. It
// authenticates one generated client key, executes commands with a session
// function and relays direct-tcpip channels, so that code can be tested
// against a real SSH connection and tunnel without an external server.
package sshxtest

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"
)

// Result reports how a handled session ended.
type Result struct {
	// Status is the exit status sent to the client.
	Status int
	// Signal, when not empty, is sent as an exit-signal request instead of
	// an exit status.
	Signal string
}

// SessionFunc handles one exec request on the server. The user is the
// authenticated SSH user, stdin is the channel input and the writers are the
// two output streams. The context is canceled when the client closes the
// channel, as a server ends the command of a closed session.
type SessionFunc func(ctx context.Context, user, command string, stdin io.Reader, stdout, stderr io.Writer) Result

// unixSignalNames maps the signals a command can die from locally to their
// SSH signal names.
var unixSignalNames = map[syscall.Signal]string{
	syscall.SIGKILL: "KILL",
	syscall.SIGTERM: "TERM",
	syscall.SIGINT:  "INT",
	syscall.SIGHUP:  "HUP",
	syscall.SIGABRT: "ABRT",
	syscall.SIGSEGV: "SEGV",
	syscall.SIGPIPE: "PIPE",
}

// SignalName returns the SSH signal name of a local signal, such as KILL for
// SIGKILL.
func SignalName(s syscall.Signal) string {
	if name, ok := unixSignalNames[s]; ok {
		return name
	}

	return fmt.Sprintf("SIG%d", int(s))
}

// ExecSession runs the command with the local shell, so that the server
// behaves like a real one for exit statuses, signals and output. WaitDelay
// keeps Wait from blocking on file descriptors that grandchildren of the
// command inherited from the pipes.
func ExecSession(ctx context.Context, _, command string, stdin io.Reader, stdout, stderr io.Writer) Result {
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	cmd.Stdin = stdin
	outBuf := &bytes.Buffer{}
	errBuf := &bytes.Buffer{}
	cmd.Stdout = outBuf
	cmd.Stderr = errBuf
	cmd.WaitDelay = 100 * time.Millisecond

	runErr := cmd.Run()
	_, _ = stdout.Write(outBuf.Bytes())
	_, _ = stderr.Write(errBuf.Bytes())

	res := Result{}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		if status, ok := exitErr.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			res.Signal = SignalName(status.Signal())
		} else {
			res.Status = exitErr.ExitCode()
		}
	} else if runErr != nil {
		res.Status = 127
		_, _ = stderr.Write([]byte(runErr.Error()))
	}

	return res
}

// Option is one optional setting of the test server.
type Option func(*options)

// options gather the optional password settings of the server. Both methods
// model the same password of one user.
type options struct {
	passwordUser        string
	password            string
	interactiveUser     string
	interactivePassword string
}

// WithPassword lets the user log in with the password method.
func WithPassword(user, password string) Option {
	return func(o *options) {
		o.passwordUser, o.password = user, password
	}
}

// WithKeyboardInteractive lets the user log in through the
// keyboard-interactive method, which asks one question with no echo and
// accepts the given password as the answer.
func WithKeyboardInteractive(user, password string) Option {
	return func(o *options) {
		o.interactiveUser, o.interactivePassword = user, password
	}
}

// Server is an in-process SSH server. It authenticates one generated client
// key, presents a generated host key, executes commands with a session
// function and relays direct-tcpip channels.
type Server struct {
	listener      net.Listener
	config        *gossh.ServerConfig
	handler       SessionFunc
	clientKeyPath string
	hostKeyPub    gossh.PublicKey
	wg            sync.WaitGroup
	execMu        sync.Mutex
	execRequests  int
	authMu        sync.Mutex
	authAttempts  int
	passwordHits  int
}

// New starts a server and stops it when the test ends. When handler is nil,
// commands run with the local shell. The options add password methods beside
// the generated client key.
func New(tb testing.TB, handler SessionFunc, opts ...Option) *Server {
	tb.Helper()

	if handler == nil {
		handler = ExecSession
	}

	var settings options
	for _, opt := range opts {
		opt(&settings)
	}

	hostSigner, _ := keyPair(tb)
	clientSigner, clientKeyPath := keyPair(tb)

	s := &Server{
		clientKeyPath: clientKeyPath,
		hostKeyPub:    hostSigner.PublicKey(),
	}

	config := &gossh.ServerConfig{
		PublicKeyCallback: func(_ gossh.ConnMetadata, key gossh.PublicKey) (*gossh.Permissions, error) {
			s.authMu.Lock()
			s.authAttempts++
			s.authMu.Unlock()

			if bytes.Equal(key.Marshal(), clientSigner.PublicKey().Marshal()) {
				return &gossh.Permissions{}, nil
			}

			return nil, fmt.Errorf("unknown public key")
		},
	}

	if settings.passwordUser != "" {
		config.PasswordCallback = func(meta gossh.ConnMetadata, password []byte) (*gossh.Permissions, error) {
			s.authMu.Lock()
			s.passwordHits++
			s.authMu.Unlock()

			if meta.User() == settings.passwordUser && string(password) == settings.password {
				return &gossh.Permissions{}, nil
			}

			return nil, fmt.Errorf("wrong password")
		}
	}

	if settings.interactiveUser != "" {
		config.KeyboardInteractiveCallback = func(meta gossh.ConnMetadata, challenge gossh.KeyboardInteractiveChallenge) (*gossh.Permissions, error) {
			answers, err := challenge(meta.User(), "", []string{"Password: "}, []bool{false})
			if err != nil {
				return nil, err
			}

			s.authMu.Lock()
			s.passwordHits++
			s.authMu.Unlock()

			if meta.User() == settings.interactiveUser && len(answers) == 1 && answers[0] == settings.interactivePassword {
				return &gossh.Permissions{}, nil
			}

			return nil, fmt.Errorf("wrong password")
		}
	}

	config.AddHostKey(hostSigner)

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		tb.Fatalf("sshxtest: failed to listen: %v", err)
	}

	s.listener = listener
	s.config = config
	s.handler = handler
	s.wg.Add(1)
	go s.serve()

	tb.Cleanup(func() {
		_ = listener.Close()
		s.wg.Wait()
	})

	return s
}

// HostKeyLine returns the host key of the server as the line the server list
// stores for pinning.
func (s *Server) HostKeyLine() string {
	return strings.TrimSpace(string(gossh.MarshalAuthorizedKey(s.hostKeyPub)))
}

// HostKey returns the host key of the server.
func (s *Server) HostKey() gossh.PublicKey {
	return s.hostKeyPub
}

// ClientKeyFile returns the path of the private key the server accepts.
func (s *Server) ClientKeyFile() string {
	return s.clientKeyPath
}

// Port returns the port the server listens on.
func (s *Server) Port() int {
	return s.listener.Addr().(*net.TCPAddr).Port
}

// Addr returns the address the server listens on.
func (s *Server) Addr() string {
	return s.listener.Addr().String()
}

// ExecCount reports how many exec requests the server has accepted.
func (s *Server) ExecCount() int {
	s.execMu.Lock()
	defer s.execMu.Unlock()

	return s.execRequests
}

// AuthAttempts reports how many public-key authentication attempts the
// server has received. A probe connection that sends no credential never
// increments it.
func (s *Server) AuthAttempts() int {
	s.authMu.Lock()
	defer s.authMu.Unlock()

	return s.authAttempts
}

// PasswordSubmissions reports how many passwords the server has checked,
// through the password method and through keyboard-interactive together.
func (s *Server) PasswordSubmissions() int {
	s.authMu.Lock()
	defer s.authMu.Unlock()

	return s.passwordHits
}

// Dial opens a verified SSH client connection to the server as the given
// user, using the server's own host key as the pinned key. The caller closes
// the client.
func (s *Server) Dial(tb testing.TB, user string) *gossh.Client {
	tb.Helper()

	signer, err := gossh.ParsePrivateKey([]byte(mustRead(tb, s.clientKeyPath)))
	if err != nil {
		tb.Fatalf("sshxtest: failed to parse the client key: %v", err)
	}

	config := &gossh.ClientConfig{
		User:            user,
		Auth:            []gossh.AuthMethod{gossh.PublicKeys(signer)},
		HostKeyCallback: gossh.FixedHostKey(s.hostKeyPub),
	}

	client, err := gossh.Dial("tcp", s.Addr(), config)
	if err != nil {
		tb.Fatalf("sshxtest: failed to dial the server: %v", err)
	}

	return client
}

func (s *Server) serve() {
	defer s.wg.Done()

	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}

		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.handleConn(conn)
		}()
	}
}

func (s *Server) handleConn(conn net.Conn) {
	sconn, chans, reqs, err := gossh.NewServerConn(conn, s.config)
	if err != nil {
		return
	}

	go gossh.DiscardRequests(reqs)

	for newChannel := range chans {
		switch newChannel.ChannelType() {
		case "session":
			channel, in, err := newChannel.Accept()
			if err != nil {
				continue
			}

			user := sconn.User()
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				s.handleSession(user, channel, in)
			}()
		case "direct-tcpip":
			s.wg.Add(1)
			go func() {
				defer s.wg.Done()
				s.relayDirect(newChannel)
			}()
		default:
			_ = newChannel.Reject(gossh.UnknownChannelType, "unsupported channel type")
		}
	}
}

// relayDirect connects a direct-tcpip channel to the requested target, as an
// SSH server's port forwarding does.
func (s *Server) relayDirect(newChannel gossh.NewChannel) {
	var payload struct {
		Addr       string
		Port       uint32
		OriginAddr string
		OriginPort uint32
	}
	if err := gossh.Unmarshal(newChannel.ExtraData(), &payload); err != nil {
		_ = newChannel.Reject(gossh.ConnectionFailed, "bad payload")

		return
	}

	target, err := net.Dial("tcp", net.JoinHostPort(payload.Addr, fmt.Sprint(payload.Port)))
	if err != nil {
		_ = newChannel.Reject(gossh.ConnectionFailed, err.Error())

		return
	}

	channel, _, err := newChannel.Accept()
	if err != nil {
		_ = target.Close()

		return
	}

	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(channel, target)
		_ = channel.CloseWrite()
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(target, channel)
		_ = target.(*net.TCPConn).CloseWrite()
		done <- struct{}{}
	}()

	// When one direction ends, the whole forwarding ends, as an SSH server
	// closes both sides of a dead forwarding.
	<-done
	_ = channel.Close()
	_ = target.Close()
	<-done
}

func (s *Server) handleSession(user string, channel gossh.Channel, in <-chan *gossh.Request) {
	defer channel.Close()

	for req := range in {
		if req.Type != "exec" {
			_ = req.Reply(false, nil)
			continue
		}

		var payload struct{ Command string }
		if err := gossh.Unmarshal(req.Payload, &payload); err != nil {
			_ = req.Reply(false, nil)
			continue
		}

		s.execMu.Lock()
		s.execRequests++
		s.execMu.Unlock()

		_ = req.Reply(true, nil)

		outBuf := &bytes.Buffer{}
		errBuf := &bytes.Buffer{}
		done := make(chan Result, 1)
		ctx, cancel := context.WithCancel(context.Background())
		go func() {
			done <- s.handler(ctx, user, payload.Command, channel, outBuf, errBuf)
		}()

		// The session ends when the command ends or the client closes the
		// channel, which also cancels the command.
		var res Result
		closed := false
	loop:
		for {
			select {
			case res = <-done:
				break loop
			case _, ok := <-in:
				if !ok {
					closed = true
					break loop
				}
			}
		}
		cancel()
		if closed {
			<-done

			return
		}

		_, _ = channel.Write(outBuf.Bytes())
		_, _ = channel.Write(errBuf.Bytes())

		if res.Signal != "" {
			_, _ = channel.SendRequest("exit-signal", false, gossh.Marshal(struct {
				Signal     string
				CoreDumped bool
				Error      string
				Lang       string
			}{res.Signal, false, "", ""}))
		} else {
			_, _ = channel.SendRequest("exit-status", false, gossh.Marshal(struct{ Status uint32 }{uint32(res.Status)}))
		}

		return
	}
}

// keyPair generates an ed25519 key, returns its signer and writes the
// private key in OpenSSH format to a temporary file.
func keyPair(tb testing.TB) (gossh.Signer, string) {
	tb.Helper()

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		tb.Fatalf("sshxtest: failed to generate a key: %v", err)
	}

	signer, err := gossh.NewSignerFromKey(priv)
	if err != nil {
		tb.Fatalf("sshxtest: failed to create a signer: %v", err)
	}

	block, err := gossh.MarshalPrivateKey(priv, "test key")
	if err != nil {
		tb.Fatalf("sshxtest: failed to marshal the key: %v", err)
	}

	path := filepath.Join(tb.TempDir(), "id_ed25519")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		tb.Fatalf("sshxtest: failed to write the key: %v", err)
	}

	return signer, path
}

func mustRead(tb testing.TB, path string) string {
	tb.Helper()

	data, err := os.ReadFile(path)
	if err != nil {
		tb.Fatalf("sshxtest: failed to read %s: %v", path, err)
	}

	return string(data)
}
