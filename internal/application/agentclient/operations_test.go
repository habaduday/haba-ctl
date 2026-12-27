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

	"github.com/habaduday/haba-proxy/internal/application/agentclient/gen"
	"github.com/habaduday/haba-proxy/internal/domain"
)

func TestCheckVersion_WhenVersionsMatch_ThenNoError(t *testing.T) {
	// Given
	f := newFakeAgent(t)
	f.mu.Lock()
	f.info["version"] = domain.Version
	f.mu.Unlock()
	client := f.newClient(t, "token")

	// When
	err := client.CheckVersion(context.Background(), false)

	// Then
	require.NoError(t, err)
}

func TestCheckVersion_WhenVersionsDiffer_ThenErrorCarriesBothVersions(t *testing.T) {
	// Given
	f := newFakeAgent(t)
	f.mu.Lock()
	f.info["version"] = "9.9.9"
	f.mu.Unlock()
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
}

func TestCheckVersion_WhenMismatchAllowed_ThenNoError(t *testing.T) {
	// Given
	f := newFakeAgent(t)
	f.mu.Lock()
	f.info["version"] = "9.9.9"
	f.mu.Unlock()
	client := f.newClient(t, "token")

	// When
	err := client.CheckVersion(context.Background(), true)

	// Then
	require.NoError(t, err)
}

func TestStartOperation_WhenKnownName_ThenRightOperationStarted(t *testing.T) {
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
}

func TestStartOperation_WhenUnknownName_ThenErrorNamesKnownOperationsAndNoRequest(t *testing.T) {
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

func TestWait_WhenOutputGrowsWhileRunning_ThenPrintedBeforeFinish(t *testing.T) {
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

func TestWait_WhenJobFails_ThenFinishedJobReturned(t *testing.T) {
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
}

func TestWait_WhenJobCanceled_ThenFinishedJobReturned(t *testing.T) {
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
}

func TestWait_WhenContextCancelled_ThenWaitStops(t *testing.T) {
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
}

func TestCancel_WhenJobRunning_ThenCanceledJobReturned(t *testing.T) {
	// Given
	f := newFakeAgent(t)
	f.mu.Lock()
	f.job["status"] = "running"
	f.output = "starting..."
	f.mu.Unlock()
	client := f.newClient(t, "token")

	// When
	job, err := client.Cancel(context.Background(), "job-1")

	// Then
	require.NoError(t, err)
	require.NotNil(t, job)
	assert.Equal(t, gen.JobStatusCanceled, job.Status)
}
