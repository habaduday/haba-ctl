package agentbin

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAgentForArch_WhenNothingIsEmbedded_ThenErrorNamesTheBuildTarget(t *testing.T) {
	// Given
	original := embeddedBinary
	embeddedBinary = nil
	t.Cleanup(func() { embeddedBinary = original })

	// When
	_, err := AgentForArch("amd64")

	// Then
	require.Error(t, err)
	assert.ErrorContains(t, err, "make build-habapm")
}

func TestAgentForArch_WhenArchitectureIsNotEmbedded_ThenError(t *testing.T) {
	// Given
	original := embeddedBinary
	embeddedBinary = func(arch string) (AgentBinary, bool) { return AgentBinary{}, false }
	t.Cleanup(func() { embeddedBinary = original })

	// When
	_, err := AgentForArch("mips64")

	// Then
	require.Error(t, err)
	assert.ErrorContains(t, err, "mips64")
}
