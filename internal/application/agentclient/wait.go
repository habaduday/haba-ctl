package agentclient

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/habaduday/haba-proxy/internal/application/agentclient/gen"
)

// The polling interval starts small and grows to a fixed maximum, so a short
// job is reported quickly and a long one does not flood the agent.
const (
	pollStartInterval = 200 * time.Millisecond
	pollMaxInterval   = 2 * time.Second
)

// Wait waits for the job to reach a final status and returns the finished
// job. The job's output is read from the last offset as it grows and printed
// to out while the job runs.
func (c *Client) Wait(ctx context.Context, jobID string, out io.Writer) (*gen.Job, error) {
	offset := 0
	delay := pollStartInterval

	for {
		job, err := c.job(ctx, jobID)
		if err != nil {
			return nil, err
		}

		if err := c.printOutput(ctx, jobID, &offset, out); err != nil {
			return nil, err
		}

		if jobFinished(job.Status) {
			return job, nil
		}

		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("waiting for the job was canceled: %w", ctx.Err())
		case <-time.After(delay):
		}

		delay *= 2
		if delay > pollMaxInterval {
			delay = pollMaxInterval
		}
	}
}

// Cancel asks the agent to cancel the job and returns the updated job.
func (c *Client) Cancel(ctx context.Context, jobID string) (*gen.Job, error) {
	res, err := c.gen.CancelJob(ctx, gen.CancelJobParams{ID: jobID})
	if err != nil {
		return nil, fmt.Errorf("failed to cancel the job: %w", err)
	}

	switch r := res.(type) {
	case *gen.Job:
		return r, nil
	case *gen.CancelJobUnauthorized:
		return nil, fmt.Errorf("%w; deploy the agent again", ErrTokenRejected)
	case *gen.CancelJobConflict:
		return nil, fmt.Errorf("%w: the agent refused to cancel the job: %s", ErrAgentError, r.Error)
	case *gen.CancelJobNotFound:
		return nil, fmt.Errorf("%w: the agent does not know the job: %s", ErrAgentError, r.Error)
	default:
		return nil, fmt.Errorf("the agent answered with an unexpected response")
	}
}

// job returns the current record of a job.
func (c *Client) job(ctx context.Context, jobID string) (*gen.Job, error) {
	res, err := c.gen.GetJob(ctx, gen.GetJobParams{ID: jobID})
	if err != nil {
		return nil, fmt.Errorf("failed to ask for the job status: %w", err)
	}

	switch r := res.(type) {
	case *gen.Job:
		return r, nil
	case *gen.GetJobUnauthorized:
		return nil, fmt.Errorf("%w; deploy the agent again", ErrTokenRejected)
	case *gen.GetJobNotFound:
		return nil, fmt.Errorf("%w: the agent does not know the job: %s", ErrAgentError, r.Error)
	default:
		return nil, fmt.Errorf("the agent answered with an unexpected response")
	}
}

// printOutput reads the job output from the given offset and prints the new
// part to out.
func (c *Client) printOutput(ctx context.Context, jobID string, offset *int, out io.Writer) error {
	res, err := c.gen.GetJobOutput(ctx, gen.GetJobOutputParams{ID: jobID, Offset: gen.NewOptInt(*offset)})
	if err != nil {
		return fmt.Errorf("failed to read the job output: %w", err)
	}

	switch r := res.(type) {
	case *gen.JobOutput:
		if r.Output != "" {
			if _, err := io.WriteString(out, r.Output); err != nil {
				return fmt.Errorf("failed to print the job output: %w", err)
			}
		}

		*offset = r.Offset

		return nil
	case *gen.GetJobOutputUnauthorized:
		return fmt.Errorf("%w; deploy the agent again", ErrTokenRejected)
	case *gen.GetJobOutputNotFound:
		return fmt.Errorf("%w: the agent does not know the job: %s", ErrAgentError, r.Error)
	case *gen.GetJobOutputUnprocessableEntity:
		return fmt.Errorf("%w: the agent refused the output offset: %s", ErrAgentError, r.Error)
	default:
		return fmt.Errorf("the agent answered with an unexpected response")
	}
}

// jobFinished reports whether the status is terminal.
func jobFinished(status gen.JobStatus) bool {
	switch status {
	case gen.JobStatusSucceeded, gen.JobStatusFailed, gen.JobStatusCanceled:
		return true
	default:
		return false
	}
}
