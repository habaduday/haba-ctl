package inventory_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-proxy/internal/domain"
	"github.com/habaduday/haba-proxy/internal/infrastructure/inventory"
)

// testServer returns a fully populated server entry.
func testServer(name string) domain.Server {
	return domain.Server{
		Name:    name,
		Address: "192.0.2.10",
		Port:    22,
		User:    "root",
		KeyPath: "/keys/" + name,
	}
}

func TestFileInventory_WhenNoServerAdded_ThenListIsEmpty(t *testing.T) {
	// Given
	inv := inventory.New(filepath.Join(t.TempDir(), "config.json"))

	// When
	servers, err := inv.List(context.Background())

	// Then
	require.NoError(t, err)
	assert.Empty(t, servers)
}

func TestFileInventory_WhenServerAdded_ThenReadBackFromAnotherInstance(t *testing.T) {
	// Given
	path := filepath.Join(t.TempDir(), "habapm", "config.json")
	inv := inventory.New(path)
	want := testServer("proxy-1")

	// When
	require.NoError(t, inv.Add(context.Background(), want))
	got, err := inventory.New(path).Get(context.Background(), "proxy-1")

	// Then
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

func TestFileInventory_WhenDuplicateNameAdded_ThenErrorAndEntryUnchanged(t *testing.T) {
	// Given
	inv := inventory.New(filepath.Join(t.TempDir(), "config.json"))
	ctx := context.Background()
	require.NoError(t, inv.Add(ctx, testServer("proxy-1")))

	// When
	err := inv.Add(ctx, testServer("proxy-1"))

	// Then
	require.ErrorIs(t, err, domain.ErrServerExists)
	servers, listErr := inv.List(ctx)
	require.NoError(t, listErr)
	require.Len(t, servers, 1)
	assert.Equal(t, testServer("proxy-1"), servers[0])
}

func TestFileInventory_WhenServerRemoved_ThenOnlyThatServerIsGone(t *testing.T) {
	// Given
	inv := inventory.New(filepath.Join(t.TempDir(), "config.json"))
	ctx := context.Background()
	require.NoError(t, inv.Add(ctx, testServer("proxy-1")))
	require.NoError(t, inv.Add(ctx, testServer("proxy-2")))

	// When
	err := inv.Remove(ctx, "proxy-1")

	// Then
	require.NoError(t, err)
	servers, listErr := inv.List(ctx)
	require.NoError(t, listErr)
	require.Len(t, servers, 1)
	assert.Equal(t, "proxy-2", servers[0].Name)
}

func TestFileInventory_WhenUnknownNameUsed_ThenNotFound(t *testing.T) {
	// Given
	inv := inventory.New(filepath.Join(t.TempDir(), "config.json"))
	ctx := context.Background()

	// When
	_, getErr := inv.Get(ctx, "missing")
	_, listErr := inv.List(ctx)
	updateErr := inv.Update(ctx, testServer("missing"))
	removeErr := inv.Remove(ctx, "missing")

	// Then
	require.NoError(t, listErr)
	assert.ErrorIs(t, getErr, domain.ErrServerNotFound)
	assert.ErrorIs(t, updateErr, domain.ErrServerNotFound)
	assert.ErrorIs(t, removeErr, domain.ErrServerNotFound)
}

func TestFileInventory_WhenServerUpdated_ThenFieldsAreReplaced(t *testing.T) {
	// Given
	inv := inventory.New(filepath.Join(t.TempDir(), "config.json"))
	ctx := context.Background()
	require.NoError(t, inv.Add(ctx, testServer("proxy-1")))
	want := testServer("proxy-1")
	want.PinnedKey = "ssh-ed25519 AAAA key comment"
	want.Token = "secret-token"

	// When
	err := inv.Update(ctx, want)
	got, getErr := inv.Get(ctx, "proxy-1")

	// Then
	require.NoError(t, err)
	require.NoError(t, getErr)
	assert.Equal(t, want, got)
}

func TestFileInventory_WhenWritten_ThenFileAndDirectoryAreUserOnly(t *testing.T) {
	// Given
	dir := t.TempDir()
	inv := inventory.New(filepath.Join(dir, "habapm", "config.json"))

	// When
	require.NoError(t, inv.Add(context.Background(), testServer("proxy-1")))
	fileInfo, statErr := os.Stat(filepath.Join(dir, "habapm", "config.json"))
	dirInfo, dirStatErr := os.Stat(filepath.Join(dir, "habapm"))

	// Then
	require.NoError(t, statErr)
	require.NoError(t, dirStatErr)
	assert.Equal(t, os.FileMode(0o600), fileInfo.Mode().Perm())
	assert.Equal(t, os.FileMode(0o700), dirInfo.Mode().Perm())
}

func TestFileInventory_WhenWritten_ThenOnlyTheListFileIsLeft(t *testing.T) {
	// Given
	dir := t.TempDir()
	inv := inventory.New(filepath.Join(dir, "config.json"))
	ctx := context.Background()
	want := testServer("proxy-1")
	require.NoError(t, inv.Add(ctx, want))

	// When
	updated := want
	updated.Token = "secret-token"
	require.NoError(t, inv.Update(ctx, updated))
	require.NoError(t, inv.Remove(ctx, "proxy-1"))
	require.NoError(t, inv.Add(ctx, testServer("proxy-2")))

	// Then
	entries, readErr := os.ReadDir(dir)
	require.NoError(t, readErr)
	require.Len(t, entries, 1, "no temporary file must be left behind")
	assert.Equal(t, "config.json", entries[0].Name())
}

func TestFileInventory_WhenRewriteFails_ThenPreviousListIsKept(t *testing.T) {
	// A read-only directory holds back the temporary file, and root ignores
	// the directory mode, so the test needs an unprivileged user.
	if os.Geteuid() == 0 {
		t.Skip("root may write to a read-only directory, so the rewrite succeeds")
	}

	// Given
	dir := t.TempDir()
	inv := inventory.New(filepath.Join(dir, "config.json"))
	ctx := context.Background()
	want := testServer("proxy-1")
	want.PinnedKey = "ssh-ed25519 AAAA key comment"
	require.NoError(t, inv.Add(ctx, want))
	require.NoError(t, os.Chmod(dir, 0o500))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	// When
	err := inv.Update(ctx, testServer("proxy-1"))

	// Then
	require.Error(t, err)
	got, getErr := inv.Get(ctx, "proxy-1")
	require.NoError(t, getErr)
	assert.Equal(t, want, got, "the previous list must be kept")
}

func TestDefaultPath_WhenXDGConfigHomeSet_ThenUnderThatDirectory(t *testing.T) {
	// Given
	t.Setenv("XDG_CONFIG_HOME", "/custom/config")

	// When
	path, err := inventory.DefaultPath()

	// Then
	require.NoError(t, err)
	assert.Equal(t, filepath.Join("/custom/config", "habapm", "config.json"), path)
}

func TestDefaultPath_WhenXDGConfigHomeNotSet_ThenUnderDotConfig(t *testing.T) {
	// Given
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "/home/tester")

	// When
	path, err := inventory.DefaultPath()

	// Then
	require.NoError(t, err)
	assert.Equal(t, filepath.Join("/home/tester", ".config", "habapm", "config.json"), path)
}

func TestDefaultPath_WhenNoConfigDirectoryKnown_ThenError(t *testing.T) {
	// Given
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")

	// When
	_, err := inventory.DefaultPath()

	// Then
	require.Error(t, err)
}
