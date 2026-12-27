package agentclient

import (
	"context"
	"fmt"
	"strings"

	"github.com/habaduday/haba-proxy/internal/application/agentclient/gen"
	"github.com/habaduday/haba-proxy/internal/domain"
)

// startFn starts one operation with the generated client and returns the
// created job.
type startFn func(ctx context.Context, c *gen.Client) (*gen.Job, error)

// operations maps every operation name habapm can start to the generated
// client method that starts it. Adding an operation to the agent means
// regenerating the client and adding one row here.
var operations = []struct {
	name  string
	start startFn
}{
	{name: domain.EchoOkOperation, start: startEchoOk},
}

// OperationNames returns the names of the operations habapm can start.
func OperationNames() []string {
	names := make([]string, len(operations))
	for i, op := range operations {
		names[i] = op.name
	}

	return names
}

// KnowsOperation reports whether habapm can start the named operation.
func KnowsOperation(name string) bool {
	for _, op := range operations {
		if op.name == name {
			return true
		}
	}

	return false
}

// UnknownOperationError reports an operation habapm cannot start, with the
// operations it can start.
func UnknownOperationError(name string) error {
	return fmt.Errorf("the operation %s is not known; habapm can start: %s", name, strings.Join(OperationNames(), ", "))
}

// StartOperation starts the named operation. An unknown name is reported
// with the operations habapm can start, without sending a request to the
// agent.
func (c *Client) StartOperation(ctx context.Context, name string) (*gen.Job, error) {
	for _, op := range operations {
		if op.name == name {
			job, err := op.start(ctx, c.gen)
			if err != nil {
				return nil, fmt.Errorf("failed to start %s: %w", name, err)
			}

			return job, nil
		}
	}

	return nil, UnknownOperationError(name)
}

// startEchoOk starts the echo_ok operation.
func startEchoOk(ctx context.Context, c *gen.Client) (*gen.Job, error) {
	res, err := c.StartEchoOk(ctx, &gen.EchoOkRequest{})
	if err != nil {
		return nil, err
	}

	switch r := res.(type) {
	case *gen.Job:
		return r, nil
	case *gen.StartEchoOkUnauthorized:
		return nil, fmt.Errorf("%w: the agent did not accept the stored token; deploy the agent again", ErrTokenRejected)
	case *gen.StartEchoOkUnprocessableEntity:
		return nil, fmt.Errorf("%w: %s", ErrAgentError, r.Error)
	default:
		return nil, fmt.Errorf("the agent answered with an unexpected response")
	}
}
