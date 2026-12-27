package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/habaduday/haba-ctl/internal/application/api"
	"github.com/habaduday/haba-ctl/internal/domain"
	domaintest "github.com/habaduday/haba-ctl/internal/domain/testutil"
)

func newTestRouter(t *testing.T) (http.Handler, *domaintest.MockJobService) {
	t.Helper()
	svc := domaintest.NewMockJobService(t)
	router, err := api.NewRouter(zap.NewNop(), svc, secretToken)
	require.NoError(t, err)
	return router, svc
}

func TestRouter_RequiresBearerToken(t *testing.T) {
	t.Parallel()

	t.Run("when_an_operation_is_called_without_a_token_then_401_json_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		router, _ := newTestRouter(t)
		req := httptest.NewRequest(http.MethodPost, "/operations/echo_ok", nil)
		rec := httptest.NewRecorder()

		// When
		router.ServeHTTP(rec, req)

		// Then
		require.Equal(t, http.StatusUnauthorized, rec.Code)
		var body map[string]string
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.NotEmpty(t, body["error"])
	})

	t.Run("when_the_token_is_wrong_then_401_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		router, _ := newTestRouter(t)
		req := httptest.NewRequest(http.MethodGet, "/info", nil)
		req.Header.Set("Authorization", "Bearer wrong")
		rec := httptest.NewRecorder()

		// When
		router.ServeHTTP(rec, req)

		// Then
		require.Equal(t, http.StatusUnauthorized, rec.Code)
	})
}

func TestRouter_HandlesStartEchoOk(t *testing.T) {
	t.Parallel()

	t.Run("when_start_echo_ok_is_called_with_a_token_then_202_and_the_queued_job_are_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		router, svc := newTestRouter(t)
		svc.EXPECT().Start(context.Background(), domain.EchoOkOperation).Return(queuedJob(), nil)

		req := httptest.NewRequest(http.MethodPost, "/operations/echo_ok", nil)
		req.Header.Set("Authorization", "Bearer "+secretToken)
		rec := httptest.NewRecorder()

		// When
		router.ServeHTTP(rec, req)

		// Then
		require.Equal(t, http.StatusAccepted, rec.Code)
		var body map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, "job-1", body["id"])
		assert.Equal(t, "queued", body["status"])
		assert.Equal(t, domain.EchoOkOperation, body["operation"])
	})

	t.Run("when_the_start_body_is_malformed_then_422_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		router, _ := newTestRouter(t)
		req := httptest.NewRequest(http.MethodPost, "/operations/echo_ok", strings.NewReader(`{"unexpected":1}`))
		req.Header.Set("Authorization", "Bearer "+secretToken)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()

		// When
		router.ServeHTTP(rec, req)

		// Then
		require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
		var body map[string]string
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.NotEmpty(t, body["error"])
	})
}

func TestRouter_ValidatesOutputOffset(t *testing.T) {
	t.Parallel()

	t.Run("when_the_offset_query_is_invalid_then_422_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		router, _ := newTestRouter(t)
		req := httptest.NewRequest(http.MethodGet, "/jobs/job-1/output?offset=-5", nil)
		req.Header.Set("Authorization", "Bearer "+secretToken)
		rec := httptest.NewRecorder()

		// When
		router.ServeHTTP(rec, req)

		// Then
		require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	})

	t.Run("when_the_offset_is_beyond_the_end_then_422_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		router, svc := newTestRouter(t)
		svc.EXPECT().ReadOutput(context.Background(), "job-1", 99).Return(domain.JobOutput{}, domain.ErrInvalidOffset)

		req := httptest.NewRequest(http.MethodGet, "/jobs/job-1/output?offset=99", nil)
		req.Header.Set("Authorization", "Bearer "+secretToken)
		rec := httptest.NewRecorder()

		// When
		router.ServeHTTP(rec, req)

		// Then
		require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	})
}

func TestRouter_MapsServiceErrorsToHttpStatuses(t *testing.T) {
	t.Parallel()

	t.Run("when_the_job_is_unknown_then_404_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		router, svc := newTestRouter(t)
		svc.EXPECT().Get(context.Background(), "missing").Return(domain.Job{}, domain.ErrJobNotFound)

		req := httptest.NewRequest(http.MethodGet, "/jobs/missing", nil)
		req.Header.Set("Authorization", "Bearer "+secretToken)
		rec := httptest.NewRecorder()

		// When
		router.ServeHTTP(rec, req)

		// Then
		require.Equal(t, http.StatusNotFound, rec.Code)
	})

	t.Run("when_a_finished_job_is_canceled_then_409_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		router, svc := newTestRouter(t)
		svc.EXPECT().Cancel(context.Background(), "job-1").Return(domain.Job{}, domain.ErrJobFinished)

		req := httptest.NewRequest(http.MethodPost, "/jobs/job-1/cancel", nil)
		req.Header.Set("Authorization", "Bearer "+secretToken)
		rec := httptest.NewRecorder()

		// When
		router.ServeHTTP(rec, req)

		// Then
		require.Equal(t, http.StatusConflict, rec.Code)
	})

	t.Run("when_the_service_fails_unexpectedly_then_a_generic_500_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		router, svc := newTestRouter(t)
		svc.EXPECT().Get(context.Background(), "job-1").Return(domain.Job{}, errors.New("database exploded"))

		req := httptest.NewRequest(http.MethodGet, "/jobs/job-1", nil)
		req.Header.Set("Authorization", "Bearer "+secretToken)
		rec := httptest.NewRecorder()

		// When
		router.ServeHTTP(rec, req)

		// Then
		require.Equal(t, http.StatusInternalServerError, rec.Code)
		var body map[string]string
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.Equal(t, "internal server error", body["error"])
		assert.NotContains(t, body["error"], "database")
	})
}

func TestRouter_RejectsUnknownRoutesAndMethods(t *testing.T) {
	t.Parallel()

	t.Run("when_the_route_is_unknown_and_the_token_is_valid_then_404_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		router, _ := newTestRouter(t)
		req := httptest.NewRequest(http.MethodGet, "/nope", nil)
		req.Header.Set("Authorization", "Bearer "+secretToken)
		rec := httptest.NewRecorder()

		// When
		router.ServeHTTP(rec, req)

		// Then
		require.Equal(t, http.StatusNotFound, rec.Code)
	})

	t.Run("when_the_method_is_wrong_then_405_json_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		router, _ := newTestRouter(t)
		req := httptest.NewRequest(http.MethodDelete, "/ping", nil)
		rec := httptest.NewRecorder()

		// When
		router.ServeHTTP(rec, req)

		// Then
		require.Equal(t, http.StatusMethodNotAllowed, rec.Code)
		var body map[string]string
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
		assert.NotEmpty(t, body["error"])
	})
}
