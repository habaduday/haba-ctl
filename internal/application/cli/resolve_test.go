package cli_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-proxy/internal/domain"
	"github.com/habaduday/haba-proxy/internal/infrastructure/inventory"

	"github.com/habaduday/haba-proxy/internal/application/cli"
)

// testInventory returns a file inventory in a temporary directory and a
// server entry added to it.
func testInventory(t *testing.T, servers ...domain.Server) domain.Inventory {
	t.Helper()

	inv := inventory.New(filepath.Join(t.TempDir(), "config.json"))
	for _, server := range servers {
		require.NoError(t, inv.Add(context.Background(), server))
	}

	return inv
}

func TestResolveServer_WhenNameGiven_ThenThatServerIsReturned(t *testing.T) {
	// Given
	want := domain.Server{Name: "proxy-1", Address: "192.0.2.10", Port: 22, User: "root", KeyPath: "/keys/one"}
	inv := testInventory(t, want, domain.Server{Name: "proxy-2"})

	// When
	got, err := cli.ResolveServer(context.Background(), inv, "proxy-1")

	// Then
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestResolveServer_WhenNameOmittedAndSingleServer_ThenThatServerIsReturned(t *testing.T) {
	// Given
	want := domain.Server{Name: "proxy-1", Address: "192.0.2.10", Port: 22, User: "root", KeyPath: "/keys/one"}
	inv := testInventory(t, want)

	// When
	got, err := cli.ResolveServer(context.Background(), inv, "")

	// Then
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestResolveServer_WhenNameOmittedAndSeveralServers_ThenErrorNamesThem(t *testing.T) {
	// Given
	inv := testInventory(t,
		domain.Server{Name: "proxy-1"},
		domain.Server{Name: "proxy-2"},
	)

	// When
	_, err := cli.ResolveServer(context.Background(), inv, "")

	// Then
	require.Error(t, err)
	assert.ErrorContains(t, err, "proxy-1, proxy-2")
}

func TestResolveServer_WhenNameOmittedAndNoServers_ThenError(t *testing.T) {
	// Given
	inv := testInventory(t)

	// When
	_, err := cli.ResolveServer(context.Background(), inv, "")

	// Then
	require.ErrorIs(t, err, domain.ErrServerNotFound)
}

func TestResolveServer_WhenNameUnknown_ThenErrorNamesAvailableServers(t *testing.T) {
	// Given
	inv := testInventory(t,
		domain.Server{Name: "proxy-1"},
		domain.Server{Name: "proxy-2"},
	)

	// When
	_, err := cli.ResolveServer(context.Background(), inv, "nope")

	// Then
	require.ErrorIs(t, err, domain.ErrServerNotFound)
	assert.ErrorContains(t, err, "proxy-1, proxy-2")
}
