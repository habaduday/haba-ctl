# AGENTS.md

This file provides guidance to agents when working with code in this repository.

## ! Important !

**Never** mention agent's name, model and vendor in commit messages or generated code or any other materials

## Project Structure
- Uses standard Go project layout with `internal/` for private packages
- `tests/e2e/` directory is for end-to-end testing
- `migrations/` directory is for database migration files

## Commands

### Build
- `go build ./...` - Build all packages
- `go build -o bin/app ./cmd/habapm` - Build specific application
- `go install ./cmd/habapm` - Install application to $GOPATH/bin
- `go mod tidy` - Clean up module dependencies
- `go mod download` - Download module dependencies

### Test
- `go test ./...` - Run all tests
- `go test -v ./...` - Run all tests with verbose output
- `go test -race ./...` - Run tests with race detector
- `go test -cover ./...` - Run tests with coverage
- `go test -coverprofile=coverage.out ./...` - Generate coverage profile
- `go test -run TestName ./internal/pkg` - Run specific test
- `go test -run "^TestName$" ./path/to/package` - Run exact test match
- `go test -run "TestPrefix*" ./...` - Run tests matching pattern
- `go test ./internal/pkg -run TestSpecific` - Run specific test in package
- `go test -bench=. ./...` - Run benchmarks
- `go test -timeout 30s ./...` - Set test timeout
- `make test-e2e` - Run the end-to-end tests against a fresh server in Docker (needs Docker, builds `habapm` first; takes minutes)

### Lint/Format
- `go fmt ./...` - Format all Go code
- `go vet ./...` - Run go vet for static analysis
- `golangci-lint run ./...` - Run golangci-lint (if installed)
- `go mod verify` - Verify module dependencies

## Code Style Guidelines

### Common Practices
- Write modern, clean and readable code
- Follow style and conventions already used in the project
- Avoid redundant comments, but document complex logic and APIs

### Imports
- Group imports: standard library, third-party, local packages
- Use blank lines between import groups
- Alphabetical order within groups
- Remove unused imports

 ```go
import (
	"errors"
	"fmt"
	"os"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"

	"{{project-name}}/internal/config"
	"{{project-name}}/internal/shared"
)
```

### Formatting
- Use `go fmt` standards
- 4-space indentation (tabs converted to spaces)
- 100-120 character line length limit
- Empty lines between logical code blocks

### Naming Conventions
- **Packages**: lowercase, single word, descriptive
- **Variables**: camelCase, descriptive names
- **Constants**: PascalCase or UPPER_CASE
- **Functions**: PascalCase for exported, camelCase for internal
- **Interfaces**: Use -er suffix (Reader, Writer, Handler)
- **Test files**: _test.go suffix
- **Test functions**: TestXxx with PascalCase

### Error Handling
- Use `fmt.Errorf()` with `%w` verb for wrapping errors
- Use `errors.Is()` to check for specific errors (including wrapped ones)
- Use `errors.As()` to check and extract error types
- Use `errors.New()` for simple constant errors
- Always check errors, don't ignore them
- Return errors from functions rather than logging them
- Use meaningful error messages
- Define sentinel errors with `var ErrName = errors.New("...")` for comparison

```go
var ErrNotFound = errors.New("resource not found")

func processFile(filename string) error {
	file, err := os.Open(filename)
	if err != nil {
		return fmt.Errorf("failed to open file %s: %w", filename, err)
	}
	defer file.Close()
	
	data, err := readFileData(file)
	if err != nil {
		return fmt.Errorf("failed to read data: %w", err)
	}
	
	return nil
}
```

### Types and Interfaces
- Use type-safe interfaces
- Prefer small, focused interfaces
- Use struct tags for marshaling/unmarshaling
- Document exported types and methods

### Logging
- Use structured logging
- Log at appropriate levels (debug, info, warn, error)
- Include relevant context in log messages
- Avoid logging sensitive information

### Testing Conventions
- Name test functions after what they test:
    - `TestType_Method_description` for type methods
    - `TestMethod_description` for package-level functions
- Group logically close test cases that share setup/teardown steps into one test function
  with `t.Run("when_condition_then_expectation", ...)` subtests. `t.Run` does not imply a table:
  a few separate `t.Run` calls are fine
- Use a table only for plain cases that map an input to an expected outcome. Needing fields such as `wantErr`
  or `assertFn` is a code smell: write those cases as separate `t.Run` subtests instead
- Keep test code plain, without `if`/`switch`
- Give a test case with its own distinct flow its own function named `Test(Type_)Method_WhenCondition_ThenExpectation`
- Use Given-When-Then formula:
    - Given: Setup/preconditions
    - When: Action being tested
    - Then: Expected outcome
- Call `t.Parallel()` in every test function and subtest. E2e tests, tests that use `t.Setenv` / `t.Chdir`,
  tests that mutate package-level state, and tests that bind a port chosen in advance are the exceptions;
  each one has a comment explaining why
- Use test helpers for common setup/teardown and call `t.Helper()` first thing in every helper,
  so failures are reported at the calling test
- Test both success and error cases
- Use github.com/stretchr/testify/assert for assertions
- Use github.com/stretchr/testify/require for assertions that should stop test execution
- Mock external dependencies with testify/mock

```go
// Logically close cases that share the setup are grouped into one function.
// Each case is a plain t.Run subtest: a table would need wantErr or assertFn fields here.
func TestExecutor_Start_ReportsHowTheCommandEnded(t *testing.T) {
	t.Parallel()

	t.Run("when_command_succeeds_then_output_and_zero_exit_code_are_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		executor := command.New(command.Options{})

		// When
		output, exitCode, err := runCommand(t, executor, "echo", "OK")

		// Then
		require.NoError(t, err)
		require.NotNil(t, exitCode)
		assert.Equal(t, 0, *exitCode)
		assert.Equal(t, "OK\n", output)
	})

	t.Run("when_command_is_killed_by_signal_then_abnormal_termination_is_reported", func(t *testing.T) {
		t.Parallel()

		// Given
		executor := command.New(command.Options{})

		// When
		output, exitCode, err := runCommand(t, executor, "sh", "-c", "echo before; kill -TERM $$")

		// Then
		require.ErrorIs(t, err, command.ErrAbnormalTermination)
		require.NotNil(t, exitCode)
		assert.Negative(t, *exitCode)
		assert.Contains(t, output, "before")
	})
}

// A table fits only plain input -> expected outcome cases, without wantErr or assertFn fields.
func TestCalculateTotal_SumsNumbers(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		input    []int
		expected int
	}{
		{"when_input_is_empty_then_total_is_zero", []int{}, 0},
		{"when_input_has_single_number_then_total_is_that_number", []int{5}, 5},
		{"when_input_has_several_numbers_then_total_is_their_sum", []int{1, 2, 3}, 6},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			// When
			result := CalculateTotal(tt.input)

			// Then
			assert.Equal(t, tt.expected, result)
		})
	}
}

// A test case with its own distinct flow gets its own function.
func TestExecutor_Start_WhenProgramIsMissing_ThenErrorNamesProgram(t *testing.T) {
	t.Parallel()

	// Given
	executor := command.New(command.Options{})

	// When
	_, err := executor.Start(context.Background(), "missing-program")

	// Then
	require.ErrorContains(t, err, "missing-program")
}

// Helpers call t.Helper() first thing, so failures are reported at the calling test.
// runCommand is the setup the cases share: it starts the command and waits until it ends.
func runCommand(t *testing.T, executor *command.Executor, argv ...string) (string, *int, error) {
	t.Helper()

	execution, err := executor.Start(context.Background(), argv...)
	require.NoError(t, err)

	output, err := io.ReadAll(execution)
	require.NoError(t, err)

	exitCode, waitErr := execution.Wait()
	require.NoError(t, execution.Close())

	return string(output), exitCode, waitErr
}
```

### Go Common Practices
- Write idiomatic, modern code, according to the project's Go version
- Follow `Effective Go` principles
- Follow `Uber Go Style Guilde` recommendations
- Use context.Context for request-scoped values and cancellation
- Use sync package for concurrency control
- Implement graceful shutdown patterns
- Use environment variables for configuration
- Write meaningful Godoc comments

## Package Organization
- `cmd/habapm/` - habapm (process manager) entry point: runs the command tree that `internal/application/cli` builds and prints the command errors
- `cmd/habapa/` - habapa (process agent) entry point: configuration, server, graceful shutdown
- `internal/` - Private application code
- `internal/domain/` - Domain models, errors, services, repository interfaces, key store interface, job runner, operations catalog, server entry model
- `internal/application/api/` - ogen-generated HTTP layer, handlers, security handler, and router
- `internal/application/api/gen/` - ogen-generated server code
- `internal/application/cli/` - habapm command tree: server list, agent deploy with the password bootstrap, agent exec, agent status, agent forget-key, key show
- `internal/application/agentclient/` - ogen-generated agent client, SSH-tunnelled transport, operation table, job waiting
- `internal/application/agentclient/gen/` - ogen-generated client code
- `internal/application/deploy/` - deployment steps that install the agent on a server
- `internal/agentbin/` - embedded agent binaries for amd64 and arm64 (`embed_gen.go` and `dist/` are generated)
- `internal/agentbin/gen/` - generator that builds and compresses the agent binaries
- `internal/infrastructure/command/` - Local command executor
- `internal/infrastructure/inventory/` - JSON file server inventory
- `internal/infrastructure/keypair/` - The SSH key pair of habapm, kept next to the server list
- `internal/infrastructure/jobstore/` - In-memory job store
- `internal/infrastructure/sshx/` - SSH connections with host-key pinning, command runner, file upload
- `internal/infrastructure/sshx/sshxtest/` - In-process SSH server for tests
- `internal/domain/testutil/` - Generated mocks
- `tests/e2e/` - End-to-end tests and their Docker Compose environment (behind the `e2e` build tag)
- `docs/` - Embedded OpenAPI specification (`docs/embed.go`)
- `docs/openapi/` - OpenAPI specification
- `migrations/` - Database migration files

### Code Generation
- `go generate ./internal/application/api/...` - Regenerate the ogen server from `docs/openapi/openapi.yml`
- `go generate ./internal/application/agentclient/...` - Regenerate the ogen client from the same document
- `make build-habapm` - Build the agent binaries for linux/amd64 and linux/arm64 and embed them into `habapm` (sets `HABAPM_BUILD_AGENT`)
- `go tool mockery` - Regenerate mocks configured in `.mockery.yml`

`make generate` never rebuilds the agent binaries: the agentbin generator exits at once unless `HABAPM_BUILD_AGENT` is set, and only `make build-habapm` sets it. On a fresh checkout the embedded binaries are absent and every package still builds; `habapm` then reports that nothing is embedded when asked to deploy.

## Development Workflow
1. Run `go mod tidy` after adding dependencies
2. Run `go fmt` before committing
3. Run `go vet` and `go test` before pushing
4. Use Conventional Commits for all commit messages: `<type>(<optional scope>): <description>`
   - Types: `feat`, `fix`, `docs`, `style`, `refactor`, `perf`, `test`, `build`, `ci`, `chore`, `revert`
   - Example: `feat(agent): add echo_ok operation`
5. Follow semantic versioning for releases

## Verification
After making changes, always run lint and typecheck commands (e.g., `go vet`) to ensure code correctness.
Do not run tests until user explicitly ask it.

## Security Best Practices
- Never commit secrets or credentials
- Use environment variables for sensitive configuration
- Validate all input data
- Use prepared statements for database queries
- Implement proper authentication and authorization

This file will be updated as the project evolves and specific patterns are established.

