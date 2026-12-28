package agentclient

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-ctl/internal/application/agentclient/gen"
	"github.com/habaduday/haba-ctl/internal/domain"
)

func TestClient_CheckVersion_HandlesAVersionMismatch(t *testing.T) {
	t.Parallel()

	t.Run("when_the_versions_match_then_no_error_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		f := newFakeAgent(t)
		f.setVersion(domain.Version)
		client := f.newClient(t, "token")

		// When
		err := client.CheckVersion(context.Background(), false)

		// Then
		require.NoError(t, err)
	})

	t.Run("when_the_versions_differ_then_the_error_carries_both_versions", func(t *testing.T) {
		t.Parallel()

		// Given
		f := newFakeAgent(t)
		f.setVersion("9.9.9")
		client := f.newClient(t, "token")

		// When
		err := client.CheckVersion(context.Background(), false)

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "9.9.9")
		assert.ErrorContains(t, err, domain.Version)

		var mismatch *VersionMismatchError
		require.ErrorAs(t, err, &mismatch)
		assert.Equal(t, "9.9.9", mismatch.Agent)
		assert.Equal(t, domain.Version, mismatch.Manager)
	})

	t.Run("when_the_mismatch_is_allowed_then_no_error_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		f := newFakeAgent(t)
		f.setVersion("9.9.9")
		client := f.newClient(t, "token")

		// When
		err := client.CheckVersion(context.Background(), true)

		// Then
		require.NoError(t, err)
	})
}

func TestClient_StartOperation_ResolvesTheOperationName(t *testing.T) {
	t.Parallel()

	t.Run("when_the_name_is_known_then_the_right_operation_is_started", func(t *testing.T) {
		t.Parallel()

		// Given
		f := newFakeAgent(t)
		client := f.newClient(t, "token")

		// When
		job, err := client.StartOperation(context.Background(), domain.EchoOkOperation)

		// Then
		require.NoError(t, err)
		require.NotNil(t, job)
		assert.Equal(t, "job-1", job.ID)
		require.Len(t, f.paths, 1)
		assert.Equal(t, "/operations/echo_ok", f.paths[0])
	})

	t.Run("when_the_name_is_unknown_then_the_error_names_the_known_operations_and_no_request_is_sent", func(t *testing.T) {
		t.Parallel()

		// Given
		f := newFakeAgent(t)
		client := f.newClient(t, "token")

		// When
		job, err := client.StartOperation(context.Background(), "install_docker")

		// Then
		require.Error(t, err)
		assert.Nil(t, job)
		assert.ErrorContains(t, err, "install_docker")
		assert.ErrorContains(t, err, domain.EchoOkOperation)
		assert.Zero(t, f.requestCount(), "no request must be sent for an unknown operation")
	})
}

// syncWriter is a writer whose written content can be read while another
// goroutine keeps writing.
type syncWriter struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.buf.Write(p)
}

func (w *syncWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.buf.String()
}

// runningFakeAgent is a fake agent whose job moves from running to a final
// status under the test's control. The job and the output are guarded by the
// mutex of the fake, which its handlers take as well.
type runningFakeAgent struct {
	*fakeAgent
}

func newRunningFakeAgent(t *testing.T) *runningFakeAgent {
	t.Helper()

	f := &runningFakeAgent{fakeAgent: newFakeAgent(t)}
	f.mu.Lock()
	f.job["status"] = "running"
	f.output = "starting..."
	f.mu.Unlock()

	return f
}

// finish moves the job to the given final status with the given output.
func (f *runningFakeAgent) finish(status string, output string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.job["status"] = status
	f.output = output
}

func TestClient_Wait_ReturnsTheFinishedJob(t *testing.T) {
	t.Parallel()

	t.Run("when_the_job_fails_then_the_finished_job_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		f := newRunningFakeAgent(t)
		f.finish("failed", "the command broke\n")
		client := f.newClient(t, "token")

		// When
		job, err := client.Wait(context.Background(), "job-1", &bytes.Buffer{})

		// Then
		require.NoError(t, err)
		require.NotNil(t, job)
		assert.Equal(t, gen.JobStatusFailed, job.Status)
	})

	t.Run("when_the_job_is_canceled_then_the_finished_job_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		f := newRunningFakeAgent(t)
		f.finish("canceled", "")
		client := f.newClient(t, "token")

		// When
		job, err := client.Wait(context.Background(), "job-1", &bytes.Buffer{})

		// Then
		require.NoError(t, err)
		require.NotNil(t, job)
		assert.Equal(t, gen.JobStatusCanceled, job.Status)
	})

	t.Run("when_the_context_is_canceled_then_wait_stops", func(t *testing.T) {
		t.Parallel()

		// Given
		f := newRunningFakeAgent(t)
		client := f.newClient(t, "token")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		// When
		_, err := client.Wait(ctx, "job-1", &bytes.Buffer{})

		// Then
		require.Error(t, err)
		assert.ErrorIs(t, err, context.Canceled)
	})
}

func TestClient_Wait_WhenOutputGrowsWhileRunning_ThenPrintedBeforeFinish(t *testing.T) {
	t.Parallel()

	// Given
	f := newRunningFakeAgent(t)
	client := f.newClient(t, "token")
	var out syncWriter

	// When
	type waitRes struct {
		job *gen.Job
		err error
	}
	resCh := make(chan waitRes, 1)
	go func() {
		job, err := client.Wait(context.Background(), "job-1", &out)
		resCh <- waitRes{job, err}
	}()

	// The first output chunk is printed while the job is still running: the
	// fake only reports a final status once finish has been called.
	require.Eventually(t, func() bool {
		return strings.Contains(out.String(), "starting")
	}, 2*time.Second, 10*time.Millisecond, "output must be printed while the job is still running")

	f.finish("succeeded", "starting...\nOK\n")
	res := <-resCh

	// Then
	require.NoError(t, res.err)
	assert.Equal(t, gen.JobStatusSucceeded, res.job.Status)
	assert.Equal(t, "starting...\nOK\n", out.String())
}

func TestClient_Cancel_WhenJobRunning_ThenCanceledJobReturned(t *testing.T) {
	t.Parallel()

	// Given
	f := newRunningFakeAgent(t)
	client := f.newClient(t, "token")

	// When
	job, err := client.Cancel(context.Background(), "job-1")

	// Then
	require.NoError(t, err)
	require.NotNil(t, job)
	assert.Equal(t, gen.JobStatusCanceled, job.Status)
}
