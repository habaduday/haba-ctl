package agentclient

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-ctl/internal/domain"
	"github.com/habaduday/haba-ctl/internal/infrastructure/sshx/sshxtest"
)

// fakeAgent is a minimal habapa agent HTTP API for the tests. It records the
// requests it received and answers with scripted responses.
type fakeAgent struct {
	s *httptest.Server

	mu          sync.Mutex
	authHeaders []string
	versionHdrs []string
	paths       []string

	info      map[string]any
	infoCode  int
	startCode int
	startRes  map[string]any

	// onOutput is called when the output of a job is polled while the job is
	// still running.
	onOutput func(offset int)

	// job is the scripted job record.
	job    map[string]any
	output string
}

func newFakeAgent(t *testing.T) *fakeAgent {
	t.Helper()

	f := &fakeAgent{
		infoCode:  http.StatusOK,
		startCode: http.StatusAccepted,
		info: map[string]any{
			"version":    domain.Version,
			"hostname":   "server-1",
			"os":         "linux",
			"arch":       "amd64",
			"operations": []map[string]string{{"name": "echo_ok"}},
		},
		startRes: map[string]any{
			"id":        "job-1",
			"operation": "echo_ok",
			"status":    "queued",
			"createdAt": time.Now().UTC().Format(time.RFC3339),
		},
		job: map[string]any{
			"id":        "job-1",
			"operation": "echo_ok",
			"status":    "succeeded",
			"createdAt": time.Now().UTC().Format(time.RFC3339),
		},
		output: "OK",
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /info", f.serveInfo)
	mux.HandleFunc("POST /operations/echo_ok", f.serveStart)
	mux.HandleFunc("GET /jobs/{id}", f.serveJob)
	mux.HandleFunc("GET /jobs/{id}/output", f.serveOutput)
	mux.HandleFunc("POST /jobs/{id}/cancel", f.serveCancel)
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "not found"})
	})

	f.s = httptest.NewServer(mux)
	t.Cleanup(f.s.Close)

	return f
}

// setVersion replaces the version the fake agent reports.
func (f *fakeAgent) setVersion(version string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.info["version"] = version
}

// newClient returns a client whose requests travel through an in-process SSH
// server to the fake agent, like they travel through the SSH connection to a
// real server.
func (f *fakeAgent) newClient(t *testing.T, token string) *Client {
	t.Helper()

	sshServer := sshxtest.New(t, nil)
	ssh := sshServer.Dial(t, "root")
	t.Cleanup(func() { _ = ssh.Close() })

	client, err := New(tunnelFunc(func(ctx context.Context, network, addr string) (net.Conn, error) {
		return ssh.DialContext(ctx, network, f.s.Listener.Addr().String())
	}), token)
	require.NoError(t, err)

	return client
}

func (f *fakeAgent) record(r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.authHeaders = append(f.authHeaders, r.Header.Get("Authorization"))
	f.versionHdrs = append(f.versionHdrs, r.Header.Get(versionHeader))
	f.paths = append(f.paths, r.URL.Path)
}

func (f *fakeAgent) requestCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return len(f.paths)
}

func (f *fakeAgent) writeJSON(w http.ResponseWriter, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

func (f *fakeAgent) serveInfo(w http.ResponseWriter, r *http.Request) {
	f.record(r)
	f.writeJSON(w, f.infoCode, f.info)
}

func (f *fakeAgent) serveStart(w http.ResponseWriter, r *http.Request) {
	f.record(r)
	f.writeJSON(w, f.startCode, f.startRes)
}

func (f *fakeAgent) serveJob(w http.ResponseWriter, r *http.Request) {
	f.record(r)

	// The job is encoded under the mutex: a test may finish the job while
	// the client polls it.
	f.mu.Lock()
	defer f.mu.Unlock()

	f.writeJSON(w, http.StatusOK, f.job)
}

func (f *fakeAgent) serveOutput(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	output := f.output
	f.mu.Unlock()

	offset := outputOffset(r)
	if f.onOutput != nil {
		f.onOutput(offset)
	}

	chunk := ""
	if len(output) > offset {
		chunk = output[offset:]
	}

	f.writeJSON(w, http.StatusOK, map[string]any{
		"output":    chunk,
		"offset":    offset + len(chunk),
		"truncated": false,
	})
}

func (f *fakeAgent) serveCancel(w http.ResponseWriter, r *http.Request) {
	f.record(r)

	f.mu.Lock()
	f.job["status"] = "canceled"
	f.mu.Unlock()

	f.writeJSON(w, http.StatusAccepted, f.job)
}

// outputOffset reads the offset query parameter of an output request.
func outputOffset(r *http.Request) int {
	raw := r.URL.Query().Get("offset")
	if raw == "" {
		return 0
	}

	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0
	}

	return value
}

func TestNew_BuildsTheClient(t *testing.T) {
	t.Parallel()

	t.Run("when_a_request_travels_through_the_tunnel_then_it_carries_the_token_and_version_headers", func(t *testing.T) {
		t.Parallel()

		// Given
		f := newFakeAgent(t)
		client := f.newClient(t, "secret-token")

		// When
		info, err := client.Info(context.Background())

		// Then
		require.NoError(t, err)
		assert.Equal(t, domain.Version, info.Version)
		assert.Equal(t, "server-1", info.Hostname)
		require.NotEmpty(t, f.authHeaders)
		assert.Equal(t, "Bearer secret-token", f.authHeaders[0])
		require.NotEmpty(t, f.versionHdrs)
		assert.Equal(t, domain.Version, f.versionHdrs[0])
		assert.True(t, strings.HasPrefix(f.s.URL, "http://127.0.0.1"), "the fake agent is reached through the tunnel")
	})

	t.Run("when_the_client_is_built_then_no_client_or_transport_timeout_is_set", func(t *testing.T) {
		t.Parallel()

		// Given
		f := newFakeAgent(t)
		client := f.newClient(t, "token")

		// When
		// Then
		assert.Zero(t, client.httpClient.Timeout, "the client timeout must stay unset")
		transport, ok := client.httpClient.Transport.(*versionTransport)
		require.True(t, ok)
		httpTransport, ok := transport.rt.(*http.Transport)
		require.True(t, ok)
		assert.Zero(t, httpTransport.ResponseHeaderTimeout)
		assert.Zero(t, httpTransport.TLSHandshakeTimeout)
		assert.Zero(t, httpTransport.ExpectContinueTimeout)
	})
}

func TestClient_Info_WhenServerNeverAnswers_ThenContextDeadlineFails(t *testing.T) {
	t.Parallel()

	// Given a server that never answers
	hang := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		<-hang
	}))
	t.Cleanup(func() {
		close(hang)
		s.Close()
	})

	client, err := New(tunnelTo(t, s.Listener), "token")
	require.NoError(t, err)

	// When
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	_, infoErr := client.Info(ctx)

	// Then
	require.Error(t, infoErr)
	assert.ErrorIs(t, infoErr, context.DeadlineExceeded)
}

// tunnelTo returns a tunnel that dials through an in-process SSH server to
// the given listener, like the SSH connection to a real server does.
func tunnelTo(t *testing.T, listener net.Listener) Tunnel {
	t.Helper()

	sshServer := sshxtest.New(t, nil)
	ssh := sshServer.Dial(t, "root")
	t.Cleanup(func() { _ = ssh.Close() })

	return tunnelFunc(func(ctx context.Context, network, addr string) (net.Conn, error) {
		return ssh.DialContext(ctx, network, listener.Addr().String())
	})
}

type tunnelFunc func(ctx context.Context, network, addr string) (net.Conn, error)

func (f tunnelFunc) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return f(ctx, network, addr)
}
