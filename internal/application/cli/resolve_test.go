package cli_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-ctl/internal/domain"
	"github.com/habaduday/haba-ctl/internal/infrastructure/inventory"

	"github.com/habaduday/haba-ctl/internal/application/cli"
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

// inventoryRoot returns command options that serve the given inventory.
func inventoryRoot(inv domain.Inventory) cli.Options {
	return cli.Options{
		NewInventory: func() (domain.Inventory, error) { return inv, nil },
	}
}

func TestResolveServer_ResolvesTheServerToWorkWith(t *testing.T) {
	t.Parallel()

	t.Run("when_a_name_is_given_then_that_server_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		want := domain.Server{Name: "proxy-1", Address: "192.0.2.10", Port: 22, User: "root", KeyPath: "/keys/one"}
		inv := testInventory(t, want, domain.Server{Name: "proxy-2"})

		// When
		got, err := cli.ResolveServer(context.Background(), inv, "proxy-1")

		// Then
		require.NoError(t, err)
		assert.Equal(t, want, got)
	})

	t.Run("when_the_name_is_omitted_and_there_is_one_server_then_that_server_is_returned", func(t *testing.T) {
		t.Parallel()

		// Given
		want := domain.Server{Name: "proxy-1", Address: "192.0.2.10", Port: 22, User: "root", KeyPath: "/keys/one"}
		inv := testInventory(t, want)

		// When
		got, err := cli.ResolveServer(context.Background(), inv, "")

		// Then
		require.NoError(t, err)
		assert.Equal(t, want, got)
	})

	t.Run("when_the_name_is_omitted_and_there_are_several_servers_then_the_error_names_them", func(t *testing.T) {
		t.Parallel()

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
	})

	t.Run("when_the_name_is_omitted_and_there_are_no_servers_then_the_error_is_reported", func(t *testing.T) {
		t.Parallel()

		// Given
		inv := testInventory(t)

		// When
		_, err := cli.ResolveServer(context.Background(), inv, "")

		// Then
		require.ErrorIs(t, err, domain.ErrServerNotFound)
	})

	t.Run("when_the_name_is_unknown_then_the_error_names_the_available_servers", func(t *testing.T) {
		t.Parallel()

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
	})
}
