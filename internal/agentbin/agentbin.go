package agentbin

import "fmt"

// AgentBinary is the agent binary for one architecture, stored compressed
// with gzip. Size is the size of the decompressed content, which an upload
// checks against.
type AgentBinary struct {
	// Data is the gzip-compressed binary.
	Data []byte
	// Size is the size of the decompressed binary.
	Size int64
}

// embeddedBinary returns the compressed agent binary for arch and reports
// whether one is embedded. It is set by embed_gen.go, which the generator
// writes when the agent binaries are built.
var embeddedBinary func(arch string) (AgentBinary, bool)

// AgentForArch returns the compressed agent binary for the given
// architecture, one of amd64 and arm64. It fails when the binaries are not
// embedded, which means habapm was not built with make build-habapm.
func AgentForArch(arch string) (AgentBinary, error) {
	if embeddedBinary == nil {
		return AgentBinary{}, fmt.Errorf("no agent binaries are embedded; build habapm with make build-habapm")
	}

	binary, ok := embeddedBinary(arch)
	if !ok {
		return AgentBinary{}, fmt.Errorf("no agent binary for the architecture %s", arch)
	}

	return binary, nil
}
