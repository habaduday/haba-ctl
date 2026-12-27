package domain

// RunResult reports how a remote command ended.
type RunResult struct {
	// Output is the combined standard output and error of the command.
	Output string
	// ExitCode is the exit status of the command. It is only meaningful when
	// Signal is empty.
	ExitCode int
	// Signal names the signal that terminated the command. It is empty when
	// the command ended with an exit status.
	Signal string
}
