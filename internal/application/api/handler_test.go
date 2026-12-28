package api_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/habaduday/haba-ctl/internal/application/api"
	"github.com/habaduday/haba-ctl/internal/application/api/gen"
	"github.com/habaduday/haba-ctl/internal/domain"
	domaintest "github.com/habaduday/haba-ctl/internal/domain/testutil"
)

// secretToken is the API token the api tests configure.
const secretToken = "secret-token"

func newHandlerWithMockService(t *testing.T) (*api.Handler, *domaintest.MockJobService) {
	t.Helper()
	svc := domaintest.NewMockJobService(t)
	return api.NewHandler(zap.NewNop(), svc), svc
}

func sampleJob() domain.Job {
	created := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	started := created.Add(time.Second)
	finished := created.Add(2 * time.Second)
	code := 0
	return domain.Job{
		ID:         "job-1",
		Operation:  domain.EchoOkOperation,
		Status:     domain.JobStatusSucceeded,
		CreatedAt:  created,
		StartedAt:  &started,
		FinishedAt: &finished,
		ExitCode:   &code,
	}
}

// queuedJob returns a queued job record, as the service reports it right
// after Start.
func queuedJob() domain.Job {
	return domain.Job{
		ID:        "job-1",
		Operation: domain.EchoOkOperation,
		Status:    domain.JobStatusQueued,
		CreatedAt: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC),
	}
}

func TestHandler_GetInfo_WhenCalled_ThenReportsAgentAndOperations(t *testing.T) {
	t.Parallel()

	// Given
	h, svc := newHandlerWithMockService(t)
	svc.EXPECT().Operations().Return([]string{domain.EchoOkOperation})

	// When
	res, err := h.GetInfo(context.Background())

	// Then
	require.NoError(t, err)
	info, ok := res.(*gen.Info)
	require.True(t, ok)
	assert.Equal(t, domain.Version, info.Version)
	assert.NotEmpty(t, info.Hostname)
	assert.NotEmpty(t, info.Os)
	assert.NotEmpty(t, info.Arch)
	require.Len(t, info.Operations, 1)
	assert.Equal(t, domain.EchoOkOperation, info.Operations[0].Name)
}

func TestHandler_StartEchoOk_WhenCalled_ThenReturnsQueuedJob(t *testing.T) {
	t.Parallel()

	// Given
	h, svc := newHandlerWithMockService(t)
	svc.EXPECT().Start(context.Background(), domain.EchoOkOperation).Return(queuedJob(), nil)

	// When
	res, err := h.StartEchoOk(context.Background(), &gen.EchoOkRequest{})

	// Then
	require.NoError(t, err)
	job, ok := res.(*gen.Job)
	require.True(t, ok)
	assert.Equal(t, "job-1", job.ID)
	assert.Equal(t, domain.EchoOkOperation, job.Operation)
	assert.Equal(t, gen.JobStatusQueued, job.Status)
	assert.False(t, job.StartedAt.IsSet())
	assert.False(t, job.FinishedAt.IsSet())
	assert.False(t, job.ExitCode.IsSet())
	assert.False(t, job.Error.IsSet())
}

func TestHandler_GetJob_LooksUpJobRecord(t *testing.T) {
	t.Parallel()

	t.Run("when_the_job_exists_then_its_record_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		h, svc := newHandlerWithMockService(t)
		svc.EXPECT().Get(context.Background(), "job-1").Return(sampleJob(), nil)

		// When
		res, err := h.GetJob(context.Background(), gen.GetJobParams{ID: "job-1"})

		// Then
		require.NoError(t, err)
		job, ok := res.(*gen.Job)
		require.True(t, ok)
		assert.Equal(t, gen.JobStatusSucceeded, job.Status)
		require.True(t, job.StartedAt.IsSet())
		require.True(t, job.FinishedAt.IsSet())
		exitCode, ok := job.ExitCode.Get()
		require.True(t, ok)
		assert.Equal(t, 0, exitCode)
	})

	t.Run("when_the_job_is_not_found_then_the_not_found_error_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		h, svc := newHandlerWithMockService(t)
		svc.EXPECT().Get(context.Background(), "missing").Return(domain.Job{}, domain.ErrJobNotFound)

		// When
		_, err := h.GetJob(context.Background(), gen.GetJobParams{ID: "missing"})

		// Then
		require.ErrorIs(t, err, domain.ErrJobNotFound)
	})
}

func TestHandler_GetJobOutput_ReadsOutputFromService(t *testing.T) {
	t.Parallel()

	t.Run("when_the_offset_is_set_then_it_is_passed_to_the_service", func(t *testing.T) {
		t.Parallel()

		// Given
		h, svc := newHandlerWithMockService(t)
		svc.EXPECT().ReadOutput(context.Background(), "job-1", 5).Return(domain.JobOutput{
			Output:    "OK",
			Offset:    7,
			Truncated: true,
		}, nil)

		// When
		res, err := h.GetJobOutput(context.Background(), gen.GetJobOutputParams{
			ID:     "job-1",
			Offset: gen.NewOptInt(5),
		})

		// Then
		require.NoError(t, err)
		out, ok := res.(*gen.JobOutput)
		require.True(t, ok)
		assert.Equal(t, "OK", out.Output)
		assert.Equal(t, 7, out.Offset)
		truncated, ok := out.Truncated.Get()
		require.True(t, ok)
		assert.True(t, truncated)
	})

	t.Run("when_the_offset_is_unset_then_the_output_is_read_from_zero", func(t *testing.T) {
		t.Parallel()

		// Given
		h, svc := newHandlerWithMockService(t)
		svc.EXPECT().ReadOutput(context.Background(), "job-1", 0).Return(domain.JobOutput{
			Output: "OK\n",
			Offset: 3,
		}, nil)

		// When
		_, err := h.GetJobOutput(context.Background(), gen.GetJobOutputParams{ID: "job-1"})

		// Then
		require.NoError(t, err)
	})
}

func TestHandler_CancelJob_WhenJobCanceled_ThenReturnsCanceledJob(t *testing.T) {
	t.Parallel()

	// Given
	h, svc := newHandlerWithMockService(t)
	now := time.Now()
	svc.EXPECT().Cancel(context.Background(), "job-1").Return(domain.Job{
		ID:         "job-1",
		Operation:  domain.EchoOkOperation,
		Status:     domain.JobStatusCanceled,
		CreatedAt:  now,
		FinishedAt: &now,
	}, nil)

	// When
	res, err := h.CancelJob(context.Background(), gen.CancelJobParams{ID: "job-1"})

	// Then
	require.NoError(t, err)
	job, ok := res.(*gen.Job)
	require.True(t, ok)
	assert.Equal(t, gen.JobStatusCanceled, job.Status)
}

func TestHandler_NewError_MapsDomainErrorsToHttpStatuses(t *testing.T) {
	t.Parallel()

	// Given
	h := api.NewHandler(zap.NewNop(), nil)

	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantMsg    string
	}{
		{
			name:       "when_the_error_is_a_wrapped_job_not_found_then_404_is_returned",
			err:        fmt.Errorf("wrapped: %w", domain.ErrJobNotFound),
			wantStatus: http.StatusNotFound,
			wantMsg:    "job not found",
		},
		{
			name:       "when_the_error_is_operation_not_found_then_404_is_returned",
			err:        domain.ErrOperationNotFound,
			wantStatus: http.StatusNotFound,
			wantMsg:    "operation not found",
		},
		{
			name:       "when_the_error_is_job_already_finished_then_409_is_returned",
			err:        domain.ErrJobFinished,
			wantStatus: http.StatusConflict,
			wantMsg:    "job already finished",
		},
		{
			name:       "when_the_error_is_invalid_offset_then_422_is_returned",
			err:        domain.ErrInvalidOffset,
			wantStatus: http.StatusUnprocessableEntity,
			wantMsg:    "invalid offset",
		},
		{
			name:       "when_the_error_is_runner_shutdown_then_503_is_returned",
			err:        domain.ErrRunnerShutdown,
			wantStatus: http.StatusServiceUnavailable,
			wantMsg:    "agent is shutting down",
		},
		{
			name:       "when_the_error_is_unauthorized_then_401_is_returned",
			err:        domain.ErrUnauthorized,
			wantStatus: http.StatusUnauthorized,
			wantMsg:    "unauthorized",
		},
		{
			name:       "when_the_error_is_unknown_then_500_is_returned_with_a_generic_message",
			err:        errors.New("db connection refused"),
			wantStatus: http.StatusInternalServerError,
			wantMsg:    "internal server error",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// When
			resp := h.NewError(context.Background(), tt.err)

			// Then
			require.NotNil(t, resp)
			assert.Equal(t, tt.wantStatus, resp.StatusCode)
			assert.Equal(t, tt.wantMsg, resp.Response.Error)
			assert.NotContains(t, resp.Response.Error, "db connection")
		})
	}
}

func TestHandler_NewError_WhenNil_ThenReturnsNil(t *testing.T) {
	t.Parallel()

	// Given
	h := api.NewHandler(zap.NewNop(), nil)

	// When
	resp := h.NewError(context.Background(), nil)

	// Then
	assert.Nil(t, resp)
}
