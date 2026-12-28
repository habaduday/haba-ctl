package agentbin

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setEmbeddedBinary replaces the package-level embeddedBinary with fn and
// restores the previous value when the test ends.
func setEmbeddedBinary(t *testing.T, fn func(arch string) (AgentBinary, bool)) {
	t.Helper()

	original := embeddedBinary
	embeddedBinary = fn
	t.Cleanup(func() { embeddedBinary = original })
}

// TestAgentForArch_ReportsAMissingBinary is serial: both members replace the
// package-level embeddedBinary.
//
//nolint:paralleltest // mutates the package-level embeddedBinary
func TestAgentForArch_ReportsAMissingBinary(t *testing.T) {
	t.Run("when_nothing_is_embedded_then_the_error_names_the_build_target", func(t *testing.T) {
		// Given
		setEmbeddedBinary(t, nil)

		// When
		_, err := AgentForArch("amd64")

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "make build-habapm")
	})

	t.Run("when_the_architecture_is_not_embedded_then_the_error_names_the_architecture", func(t *testing.T) {
		// Given
		setEmbeddedBinary(t, func(arch string) (AgentBinary, bool) { return AgentBinary{}, false })

		// When
		_, err := AgentForArch("mips64")

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "mips64")
	})
}
