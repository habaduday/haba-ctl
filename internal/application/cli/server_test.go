package cli_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-ctl/internal/application/cli"
	"github.com/habaduday/haba-ctl/internal/domain"
)

func TestServerList_PrintsTheServerList(t *testing.T) {
	t.Parallel()

	t.Run("when_servers_exist_then_their_fields_are_printed_and_the_token_is_hidden", func(t *testing.T) {
		t.Parallel()

		// Given
		pinned := domain.Server{
			Name:      "proxy-1",
			Address:   "192.0.2.10",
			Port:      22,
			User:      "root",
			KeyPath:   "/keys/one",
			PinnedKey: "ssh-ed25519 AAAA pinned",
			Token:     "token-one",
		}
		fresh := domain.Server{
			Name:    "proxy-2",
			Address: "db.example.com",
			Port:    2222,
			User:    "deploy",
			KeyPath: "/keys/two",
			Token:   "token-two",
		}
		inv := testInventory(t, pinned, fresh)
		root, stdout, _ := newTestRoot(t, inventoryRoot(inv))

		// When
		err := cli.Execute(root, []string{"server", "list"})

		// Then
		require.NoError(t, err)
		out := stdout.String()
		assert.Contains(t, out, "proxy-1")
		assert.Contains(t, out, "192.0.2.10:22")
		assert.Contains(t, out, "proxy-2")
		assert.Contains(t, out, "db.example.com:2222")
		assert.Contains(t, out, "root")
		assert.Contains(t, out, "deploy")
		assert.Contains(t, out, "yes")
		assert.Contains(t, out, "no")
		assert.NotContains(t, out, "token-one")
		assert.NotContains(t, out, "token-two")
		assert.NotContains(t, out, "AAAA pinned")
	})

	t.Run("when_no_server_is_added_then_only_the_header_is_printed", func(t *testing.T) {
		t.Parallel()

		// Given
		inv := testInventory(t)
		root, stdout, stderr := newTestRoot(t, inventoryRoot(inv))

		// When
		err := cli.Execute(root, []string{"server", "list"})

		// Then
		require.NoError(t, err)
		assert.Equal(t, "NAME  ADDRESS  USER  PINNED\n", stdout.String())
		assert.Empty(t, stderr.String())
	})
}

func TestServerRemove_RemovesAServerFromTheList(t *testing.T) {
	t.Parallel()

	t.Run("when_a_server_is_named_then_only_that_server_is_removed", func(t *testing.T) {
		t.Parallel()

		// Given
		inv := testInventory(t,
			domain.Server{Name: "proxy-1", Address: "192.0.2.10", Port: 22, User: "root", KeyPath: "/keys/one", Token: "token-one"},
			domain.Server{Name: "proxy-2", Address: "192.0.2.11", Port: 22, User: "root", KeyPath: "/keys/two"},
		)
		root, stdout, _ := newTestRoot(t, inventoryRoot(inv))

		// When
		err := cli.Execute(root, []string{"server", "remove", "proxy-1"})

		// Then
		require.NoError(t, err)
		servers, listErr := inv.List(context.Background())
		require.NoError(t, listErr)
		require.Len(t, servers, 1)
		assert.Equal(t, "proxy-2", servers[0].Name)
		assert.NotContains(t, stdout.String(), "token-one")
	})

	t.Run("when_the_name_is_omitted_and_there_is_one_server_then_that_server_is_removed", func(t *testing.T) {
		t.Parallel()

		// Given
		inv := testInventory(t,
			domain.Server{Name: "proxy-1", Address: "192.0.2.10", Port: 22, User: "root", KeyPath: "/keys/one"},
		)
		root, _, _ := newTestRoot(t, inventoryRoot(inv))

		// When
		err := cli.Execute(root, []string{"server", "remove"})

		// Then
		require.NoError(t, err)
		servers, listErr := inv.List(context.Background())
		require.NoError(t, listErr)
		assert.Empty(t, servers)
	})

	t.Run("when_the_name_is_unknown_then_the_error_names_it_and_nothing_is_removed", func(t *testing.T) {
		t.Parallel()

		// Given
		inv := testInventory(t, domain.Server{Name: "proxy-1"})
		root, _, _ := newTestRoot(t, inventoryRoot(inv))

		// When
		err := cli.Execute(root, []string{"server", "remove", "nope"})

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, "proxy-1")
		servers, listErr := inv.List(context.Background())
		require.NoError(t, listErr)
		assert.Len(t, servers, 1)
	})
}
