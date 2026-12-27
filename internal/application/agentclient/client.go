// Package agentclient talks to a habapa agent through the SSH connection to
// its server.
package agentclient

//go:generate go tool ogen --config .ogen.yml --target gen --package gen --clean ../../../docs/openapi/openapi.yml

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"

	"github.com/habaduday/haba-proxy/internal/application/agentclient/gen"
	"github.com/habaduday/haba-proxy/internal/domain"
)

// AgentAddr is the address the agent listens on. The deployment writes it to
// the agent's environment file and the client dials it through the SSH
// connection, so the two cannot disagree.
const AgentAddr = "127.0.0.1:7700"

// versionHeader carries the habapm version with every request.
const versionHeader = "X-Habapm-Version"

// Tunnel dials connections through the SSH link to the agent's server.
type Tunnel interface {
	// DialContext opens a TCP connection to the agent through the tunnel.
	DialContext(ctx context.Context, network, addr string) (net.Conn, error)
}

// ErrAgentError marks an error response from the agent, as opposed to a
// transport failure or a rejected token.
var ErrAgentError = errors.New("the agent answered with an error")

// ErrTokenRejected is returned when the agent does not accept the stored
// token of the server.
var ErrTokenRejected = errors.New("the stored token was not accepted")

// Agent is everything the habapm commands need from an agent client.
type Agent interface {
	// CheckVersion reports an error when the agent version differs and the
	// mismatch is not allowed.
	CheckVersion(ctx context.Context, allowMismatch bool) error
	// Info returns the information the agent reports about itself.
	Info(ctx context.Context) (*gen.Info, error)
	// StartOperation starts the named operation.
	StartOperation(ctx context.Context, name string) (*gen.Job, error)
	// Wait waits for a job and prints its output as it grows.
	Wait(ctx context.Context, jobID string, out io.Writer) (*gen.Job, error)
	// Cancel asks the agent to cancel a job.
	Cancel(ctx context.Context, jobID string) (*gen.Job, error)
}

var _ Agent = (*Client)(nil)

// VersionMismatchError is returned when the agent version differs from the
// habapm version and the mismatch is not allowed.
type VersionMismatchError struct {
	// Agent is the version the agent reported.
	Agent string
	// Manager is the version of habapm.
	Manager string
}

func (e *VersionMismatchError) Error() string {
	return fmt.Sprintf("the agent version %s differs from the habapm version %s; deploy the agent again or pass --allow-version-mismatch", e.Agent, e.Manager)
}

// Client talks to the agent of one server.
type Client struct {
	gen        *gen.Client
	httpClient *http.Client
}

// New returns a client for the server's agent, reached through the tunnel.
// Every request carries the server's token and the habapm version.
func New(tunnel Tunnel, token string) (*Client, error) {
	httpClient := &http.Client{
		// A connection through an SSH channel cannot honor a deadline, so
		// no client or transport timeout is set: every request carries its
		// deadline in its context instead.
		Transport: &versionTransport{
			version: domain.Version,
			rt: &http.Transport{
				DialContext: tunnel.DialContext,
			},
		},
	}

	genClient, err := gen.NewClient("http://"+AgentAddr, tokenSource(token), gen.WithClient(httpClient))
	if err != nil {
		return nil, fmt.Errorf("failed to create the agent client: %w", err)
	}

	return &Client{gen: genClient, httpClient: httpClient}, nil
}

// versionTransport adds the habapm version to every request before it
// reaches the tunnel.
type versionTransport struct {
	version string
	rt      http.RoundTripper
}

func (t *versionTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.Header.Set(versionHeader, t.version)

	return t.rt.RoundTrip(req)
}

// tokenSource provides the server's token to the generated client's
// security layer.
type tokenSource string

func (s tokenSource) BearerAuth(context.Context, gen.OperationName) (gen.BearerAuth, error) {
	return gen.BearerAuth{Token: string(s)}, nil
}

// Info returns the information the agent reports about itself.
func (c *Client) Info(ctx context.Context) (*gen.Info, error) {
	res, err := c.gen.GetInfo(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to ask the agent for its info: %w", err)
	}

	switch r := res.(type) {
	case *gen.Info:
		return r, nil
	case *gen.Error:
		// The agent answers a rejected token on every endpoint, including
		// this one, with the same message, so it is classified here. The
		// message is the agent's own, shared with habapm as a constant.
		if r.Error == domain.ErrUnauthorized.Error() {
			return nil, fmt.Errorf("%w; deploy the agent again", ErrTokenRejected)
		}

		return nil, fmt.Errorf("%w: %s", ErrAgentError, r.Error)
	default:
		return nil, fmt.Errorf("the agent answered with an unexpected response")
	}
}

// CheckVersion reports an error when the agent version differs from the
// habapm version and the mismatch is not allowed.
func (c *Client) CheckVersion(ctx context.Context, allowMismatch bool) error {
	info, err := c.Info(ctx)
	if err != nil {
		return err
	}

	if allowMismatch || info.Version == domain.Version {
		return nil
	}

	return &VersionMismatchError{Agent: info.Version, Manager: domain.Version}
}
