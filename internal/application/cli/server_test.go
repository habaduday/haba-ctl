package cli_test

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-proxy/internal/application/cli"
	"github.com/habaduday/haba-proxy/internal/domain"
)

func TestServerList_WhenServersExist_ThenFieldsPrintedAndTokenHidden(t *testing.T) {
	// Given
	var stdout, stderr bytes.Buffer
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
	root := cli.NewRootCommand(cli.Options{NewInventory: func() (domain.Inventory, error) { return inv, nil }})
	root.SetOut(&stdout)
	root.SetErr(&stderr)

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
}

func TestServerList_WhenNoServerAdded_ThenOnlyHeaderPrinted(t *testing.T) {
	// Given
	var stdout, stderr bytes.Buffer
	inv := testInventory(t)
	root := cli.NewRootCommand(cli.Options{NewInventory: func() (domain.Inventory, error) { return inv, nil }})
	root.SetOut(&stdout)
	root.SetErr(&stderr)

	// When
	err := cli.Execute(root, []string{"server", "list"})

	// Then
	require.NoError(t, err)
	assert.Equal(t, "NAME  ADDRESS  USER  PINNED\n", stdout.String())
	assert.Empty(t, stderr.String())
}

func TestServerRemove_WhenNamedServerRemoved_ThenOnlyThatServerIsGone(t *testing.T) {
	// Given
	var stdout, stderr bytes.Buffer
	inv := testInventory(t,
		domain.Server{Name: "proxy-1", Address: "192.0.2.10", Port: 22, User: "root", KeyPath: "/keys/one", Token: "token-one"},
		domain.Server{Name: "proxy-2", Address: "192.0.2.11", Port: 22, User: "root", KeyPath: "/keys/two"},
	)
	root := cli.NewRootCommand(cli.Options{NewInventory: func() (domain.Inventory, error) { return inv, nil }})
	root.SetOut(&stdout)
	root.SetErr(&stderr)

	// When
	err := cli.Execute(root, []string{"server", "remove", "proxy-1"})

	// Then
	require.NoError(t, err)
	servers, listErr := inv.List(context.Background())
	require.NoError(t, listErr)
	require.Len(t, servers, 1)
	assert.Equal(t, "proxy-2", servers[0].Name)
	assert.NotContains(t, stdout.String(), "token-one")
}

func TestServerRemove_WhenNameOmittedAndSingleServer_ThenThatServerIsRemoved(t *testing.T) {
	// Given
	var stdout, stderr bytes.Buffer
	inv := testInventory(t,
		domain.Server{Name: "proxy-1", Address: "192.0.2.10", Port: 22, User: "root", KeyPath: "/keys/one"},
	)
	root := cli.NewRootCommand(cli.Options{NewInventory: func() (domain.Inventory, error) { return inv, nil }})
	root.SetOut(&stdout)
	root.SetErr(&stderr)

	// When
	err := cli.Execute(root, []string{"server", "remove"})

	// Then
	require.NoError(t, err)
	servers, listErr := inv.List(context.Background())
	require.NoError(t, listErr)
	assert.Empty(t, servers)
}

func TestServerRemove_WhenUnknownName_ThenErrorWithoutConnection(t *testing.T) {
	// Given
	var stdout, stderr bytes.Buffer
	inv := testInventory(t, domain.Server{Name: "proxy-1"})
	root := cli.NewRootCommand(cli.Options{NewInventory: func() (domain.Inventory, error) { return inv, nil }})
	root.SetOut(&stdout)
	root.SetErr(&stderr)

	// When
	err := cli.Execute(root, []string{"server", "remove", "nope"})

	// Then
	require.Error(t, err)
	assert.ErrorContains(t, err, "proxy-1")
	servers, listErr := inv.List(context.Background())
	require.NoError(t, listErr)
	assert.Len(t, servers, 1)
}
