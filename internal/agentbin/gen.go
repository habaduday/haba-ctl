// Package agentbin provides the habapa agent binaries embedded in habapm.
//
// The binaries are built for linux/amd64 and linux/arm64, compressed with
// gzip and committed to neither git nor the repository's build outputs. They
// are produced by running the generator with HABAPM_BUILD_AGENT set, which
// the make build-habapm target does. Without the generated embed file the
// package still compiles, and AgentForArch reports that nothing is embedded.
package agentbin

//go:generate go run ./gen
