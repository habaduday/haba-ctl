package api_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-ctl/internal/application/api"
)

// nextOK returns a handler that records that it was called and answers 200.
func nextOK(called *bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		*called = true
		w.WriteHeader(http.StatusOK)
	})
}

func TestExtractBearerToken_ParsesAuthorizationHeader(t *testing.T) {
	t.Parallel()

	t.Run("when_the_bearer_scheme_is_written_in_any_case_then_the_token_is_extracted", func(t *testing.T) {
		t.Parallel()

		// Given
		header := http.Header{}
		header.Set("Authorization", "bEaReR secret-token")

		// When
		token, ok := api.ExtractBearerToken(header)

		// Then
		require.True(t, ok)
		assert.Equal(t, "secret-token", token)
	})

	t.Run("when_the_authorization_header_is_missing_then_no_token_is_reported", func(t *testing.T) {
		t.Parallel()

		// Given
		header := http.Header{}

		// When
		_, ok := api.ExtractBearerToken(header)

		// Then
		assert.False(t, ok)
	})

	t.Run("when_the_scheme_is_not_bearer_then_no_token_is_reported", func(t *testing.T) {
		t.Parallel()

		// Given
		header := http.Header{}
		header.Set("Authorization", "Basic dXNlcjpwYXNz")

		// When
		_, ok := api.ExtractBearerToken(header)

		// Then
		assert.False(t, ok)
	})
}

func TestDocsAuthMiddleware_GuardsDocsEndpoint(t *testing.T) {
	t.Parallel()

	// The security handler and the middleware are read-only, so they are
	// built once; the called flag and the next handler are written by the
	// request and are created inside each subtest.
	security := api.NewSecurityHandler(secretToken)
	mw := api.DocsAuthMiddleware(security)

	t.Run("when_the_docs_are_requested_without_a_token_then_401_json_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		called := false
		handler := mw(nextOK(&called))
		req := httptest.NewRequest(http.MethodGet, "/docs/openapi.json", nil)
		rec := httptest.NewRecorder()

		// When
		handler.ServeHTTP(rec, req)

		// Then
		assert.False(t, called)
		require.Equal(t, http.StatusUnauthorized, rec.Code)
		var body map[string]string
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, "unauthorized", body["error"])
	})

	t.Run("when_the_docs_are_requested_with_a_valid_token_then_next_is_called", func(t *testing.T) {
		t.Parallel()

		// Given
		called := false
		handler := mw(nextOK(&called))
		req := httptest.NewRequest(http.MethodGet, "/docs", nil)
		req.Header.Set("Authorization", "Bearer "+secretToken)
		rec := httptest.NewRecorder()

		// When
		handler.ServeHTTP(rec, req)

		// Then
		assert.True(t, called)
		require.Equal(t, http.StatusOK, rec.Code)
	})

	t.Run("when_the_path_is_not_the_docs_then_the_request_passes_through", func(t *testing.T) {
		t.Parallel()

		// Given
		called := false
		handler := mw(nextOK(&called))
		req := httptest.NewRequest(http.MethodGet, "/docsomething", nil)
		rec := httptest.NewRecorder()

		// When
		handler.ServeHTTP(rec, req)

		// Then
		assert.True(t, called)
		require.Equal(t, http.StatusOK, rec.Code)
	})
}
