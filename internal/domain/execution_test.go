package domain_test

import (
	"context"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/habaduday/haba-ctl/internal/domain"
)

type fakeExecution struct {
	reader   *io.PipeReader
	writer   *io.PipeWriter
	exitCode *int
	waitErr  error

	closeOnce sync.Once
	waitOnce  sync.Once
	done      chan struct{}
	closed    chan struct{}
}

func newFakeExecution(output string, exitCode *int, waitErr error) *fakeExecution {
	reader, writer := io.Pipe()
	execution := &fakeExecution{
		reader:   reader,
		writer:   writer,
		exitCode: exitCode,
		waitErr:  waitErr,
		done:     make(chan struct{}),
		closed:   make(chan struct{}),
	}

	go func() {
		_, _ = io.WriteString(writer, output)
		_ = writer.Close()
	}()

	return execution
}

func completedExecution(output string, exitCode int) *fakeExecution {
	return newFakeExecution(output, &exitCode, nil)
}

func (e *fakeExecution) Read(p []byte) (int, error) {
	return e.reader.Read(p)
}

func (e *fakeExecution) Close() error {
	e.closeOnce.Do(func() {
		close(e.closed)
		_ = e.reader.Close()
		_ = e.writer.Close()
		_, _ = e.Wait()
	})
	return nil
}

func (e *fakeExecution) Wait() (*int, error) {
	e.waitOnce.Do(func() {
		close(e.done)
	})
	<-e.done
	return e.exitCode, e.waitErr
}

func blockingExecution(ctx context.Context, output string) *fakeExecution {
	reader, writer := io.Pipe()
	execution := &fakeExecution{
		reader: reader,
		writer: writer,
		done:   make(chan struct{}),
		closed: make(chan struct{}),
	}

	go func() {
		_, _ = io.WriteString(writer, output)
		<-ctx.Done()
		execution.waitErr = ctx.Err()
		_ = writer.Close()
	}()

	return execution
}

func gatedExecution(started chan struct{}, release chan struct{}) *fakeExecution {
	reader, writer := io.Pipe()
	exitCode := 0
	execution := &fakeExecution{
		reader:   reader,
		writer:   writer,
		exitCode: &exitCode,
		done:     make(chan struct{}),
		closed:   make(chan struct{}),
	}

	go func() {
		close(started)
		<-release
		_ = writer.Close()
	}()

	return execution
}

func startRunner(store domain.JobStore, outputLimit int, ops ...domain.Operation) (*domain.JobRunner, error) {
	return domain.NewJobRunner(
		store,
		domain.NewOperationCatalog(ops...),
		domain.RunnerConfig{JobRetention: time.Hour, JobMax: 100, OutputLimit: outputLimit},
	)
}

func operationExecution(output string, exitCode int) func(context.Context) (domain.Execution, error) {
	return func(context.Context) (domain.Execution, error) {
		return completedExecution(output, exitCode), nil
	}
}

func operationError(err error) func(context.Context) (domain.Execution, error) {
	return func(context.Context) (domain.Execution, error) {
		return nil, err
	}
}

type compositeExecution struct {
	reader     *io.PipeReader
	writer     *io.PipeWriter
	executions []domain.Execution
	done       chan struct{}
	closeOnce  sync.Once
}

func newCompositeExecution(executions ...domain.Execution) *compositeExecution {
	reader, writer := io.Pipe()
	composite := &compositeExecution{
		reader:     reader,
		writer:     writer,
		executions: executions,
		done:       make(chan struct{}),
	}

	go func() {
		defer close(composite.done)
		defer writer.Close()
		for _, execution := range executions {
			if _, err := io.Copy(writer, execution); err != nil {
				return
			}
			if _, err := execution.Wait(); err != nil {
				return
			}
		}
	}()

	return composite
}

func (e *compositeExecution) Read(p []byte) (int, error) {
	return e.reader.Read(p)
}

func (e *compositeExecution) Close() error {
	e.closeOnce.Do(func() {
		_ = e.reader.Close()
		for _, execution := range e.executions {
			_ = execution.Close()
		}
		_ = e.writer.Close()
	})
	<-e.done
	return nil
}

func (e *compositeExecution) Wait() (*int, error) {
	<-e.done
	code := 0
	return &code, nil
}

// runCounter records how many operations ran at the same time.
type runCounter struct {
	mu        sync.Mutex
	active    int
	maxActive int
}

// track enters a run: it bumps the active count, records the maximum and
// returns the function that leaves the run.
func (c *runCounter) track() func() {
	c.mu.Lock()
	defer c.mu.Unlock()

	c.active++
	if c.active > c.maxActive {
		c.maxActive = c.active
	}

	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()

		c.active--
	}
}

// max reports the highest concurrency track has seen.
func (c *runCounter) max() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.maxActive
}

// countingLockedRun returns an operation whose run records its concurrency in
// the counter and gates the execution: it signals started and stops when
// release is closed.
func countingLockedRun(counter *runCounter, name string, started, release chan struct{}) domain.Operation {
	return domain.Operation{
		Name:  name,
		Locks: []string{"apt"},
		Run: func(context.Context) (domain.Execution, error) {
			defer counter.track()()

			return gatedExecution(started, release), nil
		},
	}
}

// seededJob returns a job record for the sweep store fixtures; a zero finish
// time leaves the job unfinished.
func seededJob(id string, status domain.JobStatus, finishedAt time.Time) domain.Job {
	job := domain.Job{
		ID:        id,
		Operation: "x",
		Status:    status,
		CreatedAt: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC),
	}
	if !finishedAt.IsZero() {
		f := finishedAt
		job.FinishedAt = &f
	}

	return job
}

// assertClosed asserts that the channel is closed, failing the test with the
// given message when it is not.
func assertClosed(t *testing.T, ch <-chan struct{}, msg string) {
	t.Helper()

	select {
	case <-ch:
	default:
		t.Fatal(msg)
	}
}

// newErrorSink returns a receive-only error channel with room for n errors
// and the OnError callback that sends into it without blocking.
func newErrorSink(n int) (<-chan error, func(error)) {
	ch := make(chan error, n)

	return ch, func(err error) {
		select {
		case ch <- err:
		default:
		}
	}
}

// awaitReportedError waits for an error on the sink and fails the test when
// none arrives within two seconds.
func awaitReportedError(t *testing.T, ch <-chan error) error {
	t.Helper()

	select {
	case err := <-ch:
		return err
	case <-time.After(2 * time.Second):
		t.Fatal("the error was not reported")
		return nil
	}
}
