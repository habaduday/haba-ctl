package inventory_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-ctl/internal/domain"
	"github.com/habaduday/haba-ctl/internal/infrastructure/inventory"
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

// skipIfRoot skips the test when it runs as root, with the given reason.
func skipIfRoot(t *testing.T, reason string) {
	t.Helper()

	if os.Geteuid() == 0 {
		t.Skip(reason)
	}
}

func TestFileInventory_HandlesAnEmptyList(t *testing.T) {
	t.Parallel()

	t.Run("when_no_server_was_added_then_the_list_is_empty", func(t *testing.T) {
		t.Parallel()

		// Given
		inv := inventory.New(filepath.Join(t.TempDir(), "config.json"))

		// When
		servers, err := inv.List(context.Background())

		// Then
		require.NoError(t, err)
		assert.Empty(t, servers)
	})

	t.Run("when_the_name_is_unknown_then_get_update_and_remove_report_not_found", func(t *testing.T) {
		t.Parallel()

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
	})
}

func TestFileInventory_ManagesStoredServers(t *testing.T) {
	t.Parallel()

	t.Run("when_a_duplicate_name_is_added_then_the_error_is_reported_and_the_entry_is_unchanged", func(t *testing.T) {
		t.Parallel()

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
	})

	t.Run("when_a_server_is_removed_then_only_that_server_is_gone", func(t *testing.T) {
		t.Parallel()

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
	})

	t.Run("when_a_server_is_updated_then_its_fields_are_replaced", func(t *testing.T) {
		t.Parallel()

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
	})
}

func TestFileInventory_WhenServerAdded_ThenReadBackFromAnotherInstance(t *testing.T) {
	t.Parallel()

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

func TestFileInventory_WhenWritten_ThenFileAndDirectoryAreUserOnly(t *testing.T) {
	t.Parallel()

	// Given
	// The directory mode passes through the process umask, so only an
	// owner-clearing umask could fail the 0700 assertion.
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
	t.Parallel()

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
	t.Parallel()

	// Given
	skipIfRoot(t, "root may write to a read-only directory, so the rewrite succeeds")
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

// TestDefaultPath_ResolvesTheUserConfigurationDirectory is serial: every
// member arranges the process environment with t.Setenv.
//
//nolint:paralleltest // t.Setenv cannot run in parallel tests
func TestDefaultPath_ResolvesTheUserConfigurationDirectory(t *testing.T) {
	t.Run("when_xdg_config_home_is_set_then_the_path_is_under_that_directory", func(t *testing.T) {
		// Given
		t.Setenv("XDG_CONFIG_HOME", "/custom/config")

		// When
		path, err := inventory.DefaultPath()

		// Then
		require.NoError(t, err)
		assert.Equal(t, filepath.Join("/custom/config", "habapm", "config.json"), path)
	})

	t.Run("when_xdg_config_home_is_unset_then_the_path_is_under_home_dot_config", func(t *testing.T) {
		// Given
		t.Setenv("XDG_CONFIG_HOME", "")
		t.Setenv("HOME", "/home/tester")

		// When
		path, err := inventory.DefaultPath()

		// Then
		require.NoError(t, err)
		assert.Equal(t, filepath.Join("/home/tester", ".config", "habapm", "config.json"), path)
	})

	t.Run("when_no_config_directory_is_known_then_an_error_is_returned", func(t *testing.T) {
		// Given
		t.Setenv("XDG_CONFIG_HOME", "")
		t.Setenv("HOME", "")

		// When
		_, err := inventory.DefaultPath()

		// Then
		require.Error(t, err)
	})
}
