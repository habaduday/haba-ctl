package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/go-faster/jx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/habaduday/go-lib/config"

	"github.com/habaduday/haba-ctl/internal/application/api"
	"github.com/habaduday/haba-ctl/internal/application/api/gen"
	"github.com/habaduday/haba-ctl/internal/domain"
	domaintest "github.com/habaduday/haba-ctl/internal/domain/testutil"
)

const testToken = "secret-token"

func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	port := listener.Addr().(*net.TCPAddr).Port
	require.NoError(t, listener.Close())
	return port
}

func testGoLibConfig(port int) *config.Config {
	return &config.Config{
		App:       config.AppConfig{Name: "habapa", Version: domain.Version},
		API:       config.APIConfig{Host: "127.0.0.1", Port: port},
		Metrics:   config.MetricsConfig{Enabled: false},
		Telemetry: config.TelemetryConfig{Enabled: false},
		Logging:   config.LoggingConfig{Level: "info"},
	}
}

func startHTTPServer(t *testing.T, goLibCfg *config.Config, service domain.JobService) string {
	t.Helper()

	router, err := api.NewRouter(zap.NewNop(), service, testToken)
	require.NoError(t, err)
	srv, err := newHTTPServer(goLibCfg, zap.NewNop(), router, api.NewSecurityHandler(testToken))
	require.NoError(t, err)

	stop := make(chan error, 1)
	go func() {
		stop <- srv.Run()
	}()

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
		<-stop //nolint:errcheck // wait for the server goroutine to exit
	})

	addr := fmt.Sprintf("127.0.0.1:%d", goLibCfg.API.Port)
	waitReachable(t, addr)

	return fmt.Sprintf("http://%s", addr)
}

// waitReachable waits until a TCP connection to addr succeeds.
func waitReachable(t *testing.T, addr string) {
	t.Helper()

	require.Eventually(t, func() bool {
		conn, err := net.DialTimeout("tcp", addr, 50*time.Millisecond)
		if err != nil {
			return false
		}
		_ = conn.Close()
		return true
	}, 2*time.Second, 10*time.Millisecond)
}

// waitUnreachable waits until dialing addr stops succeeding.
func waitUnreachable(t *testing.T, addr string) {
	t.Helper()

	require.Eventually(t, func() bool {
		conn, err := net.DialTimeout("tcp", addr, 50*time.Millisecond)
		if err != nil {
			return true
		}
		_ = conn.Close()
		return false
	}, 2*time.Second, 10*time.Millisecond)
}

// awaitRunResult waits for the result of runContext on done and fails the
// test when it does not arrive within the timeout.
func awaitRunResult(t *testing.T, done <-chan error, timeout time.Duration) {
	t.Helper()

	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(timeout):
		t.Fatal("agent did not stop after context cancellation")
	}
}

func doRequest(t *testing.T, method, url, token, contentType, body string) (*http.Response, []byte) {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, url, reader)
	require.NoError(t, err)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp, data
}

// TestHTTPServer_ServesPublicEndpoints is serial: it binds a real port chosen
// by freePort, and parallel tests could get the same port.
//
//nolint:paralleltest // binds a real port chosen by freePort; parallel tests could get the same port
func TestHTTPServer_ServesPublicEndpoints(t *testing.T) {
	// Given
	service := domaintest.NewMockJobService(t)
	baseURL := startHTTPServer(t, testGoLibConfig(freePort(t)), service)

	t.Run("when_ping_is_requested_without_a_token_then_the_response_matches_the_openapi_schema", func(t *testing.T) {
		// When
		resp, body := doRequest(t, http.MethodGet, baseURL+"/ping", "", "", "")

		// Then
		require.Equal(t, http.StatusOK, resp.StatusCode)
		var ping gen.PingResponse
		require.NoError(t, ping.Decode(jx.DecodeBytes(body)))
		assert.Equal(t, "available", ping.Status)
		assert.Equal(t, "habapa", ping.Service)
		assert.Equal(t, domain.Version, ping.Version)
		assert.NotEmpty(t, ping.Hostname)
	})

	t.Run("when_the_docs_are_requested_without_or_with_a_wrong_token_then_401_json_is_returned", func(t *testing.T) {
		tests := []struct {
			name  string
			path  string
			token string
		}{
			{"when_the_docs_are_requested_without_a_token_then_401_json_is_returned", "/docs", ""},
			{"when_the_docs_are_requested_with_a_wrong_token_then_401_json_is_returned", "/docs", "wrong"},
			{"when_the_spec_is_requested_without_a_token_then_401_json_is_returned", "/docs/openapi.json", ""},
			{"when_the_spec_is_requested_with_a_wrong_token_then_401_json_is_returned", "/docs/openapi.json", "wrong"},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				// When
				resp, body := doRequest(t, http.MethodGet, baseURL+tt.path, tt.token, "", "")

				// Then
				require.Equal(t, http.StatusUnauthorized, resp.StatusCode)
				var errBody map[string]string
				require.NoError(t, json.Unmarshal(body, &errBody))
				assert.Equal(t, "unauthorized", errBody["error"])
			})
		}
	})

	t.Run("when_the_docs_are_requested_with_a_token_then_200_is_returned", func(t *testing.T) {
		// When
		docsResp, _ := doRequest(t, http.MethodGet, baseURL+"/docs", testToken, "", "")
		specResp, specBody := doRequest(t, http.MethodGet, baseURL+"/docs/openapi.json", testToken, "", "")

		// Then
		require.Equal(t, http.StatusOK, docsResp.StatusCode)
		require.Equal(t, http.StatusOK, specResp.StatusCode)
		var spec map[string]any
		require.NoError(t, json.Unmarshal(specBody, &spec))
		assert.Contains(t, spec, "openapi")
	})
}

// TestHTTPServer_WhenAuthenticatedOperationAndJobRoutes_ThenTheyWork is
// serial: it binds a real port chosen by freePort, and parallel tests could
// get the same port.
//
//nolint:paralleltest // binds a real port chosen by freePort; parallel tests could get the same port
func TestHTTPServer_WhenAuthenticatedOperationAndJobRoutes_ThenTheyWork(t *testing.T) {
	// Given
	service := domaintest.NewMockJobService(t)
	created := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	job := domain.Job{
		ID:        "job-1",
		Operation: domain.EchoOkOperation,
		Status:    domain.JobStatusQueued,
		CreatedAt: created,
	}
	service.EXPECT().Start(mock.Anything, domain.EchoOkOperation).Return(job, nil)
	service.EXPECT().Get(mock.Anything, "job-1").Return(job, nil)

	baseURL := startHTTPServer(t, testGoLibConfig(freePort(t)), service)

	// When
	startResp, startBody := doRequest(t, http.MethodPost, baseURL+"/operations/echo_ok", testToken, "", "")
	getResp, getBody := doRequest(t, http.MethodGet, baseURL+"/jobs/job-1", testToken, "", "")

	// Then
	require.Equal(t, http.StatusAccepted, startResp.StatusCode)
	var started map[string]any
	require.NoError(t, json.Unmarshal(startBody, &started))
	assert.Equal(t, "job-1", started["id"])
	assert.Equal(t, "queued", started["status"])

	require.Equal(t, http.StatusOK, getResp.StatusCode)
	var fetched map[string]any
	require.NoError(t, json.Unmarshal(getBody, &fetched))
	assert.Equal(t, "job-1", fetched["id"])
}

// TestRunContext_WhenContextCanceled_ThenStopsServer is serial: it binds a
// real port chosen by freePort, and parallel tests could get the same port.
//
//nolint:paralleltest // binds a real port chosen by freePort; parallel tests could get the same port
func TestRunContext_WhenContextCanceled_ThenStopsServer(t *testing.T) {
	// Given
	port := freePort(t)
	cfg := &domain.AgentConfig{
		ListenAddr:   fmt.Sprintf("127.0.0.1:%d", port),
		APIToken:     testToken,
		JobRetention: time.Hour,
		JobMax:       10,
		OutputLimit:  1024,
	}
	goLibCfg := cfg.GoLibConfig()
	ctx, cancel := context.WithCancel(context.Background())

	done := make(chan error, 1)
	go func() {
		done <- runContext(ctx, cfg, goLibCfg, zap.NewNop())
	}()

	addr := fmt.Sprintf("127.0.0.1:%d", port)
	waitReachable(t, addr)

	resp, _ := doRequest(t, http.MethodGet, fmt.Sprintf("http://%s/ping", addr), "", "", "")
	require.Equal(t, http.StatusOK, resp.StatusCode)

	// When
	cancel()

	// Then
	awaitRunResult(t, done, 3*time.Second)
	waitUnreachable(t, addr)
}
