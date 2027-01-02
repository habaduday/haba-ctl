package cli_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/habaduday/haba-ctl/internal/application/cli"
	"github.com/habaduday/haba-ctl/internal/domain"
	"github.com/habaduday/haba-ctl/internal/domain/testutil"
)

// keyStoreOpts builds the command options around a key store.
func keyStoreOpts(store domain.KeyStore) cli.Options {
	return cli.Options{NewKeyStore: func() (domain.KeyStore, error) { return store, nil }}
}

func TestKeyShow_PrintsThePublicKey(t *testing.T) {
	t.Parallel()

	t.Run("when_the_pair_exists_then_the_public_key_is_printed_alone_on_standard_output", func(t *testing.T) {
		t.Parallel()

		// Given a key file that exists, so that nothing is generated
		keyPath := filepath.Join(t.TempDir(), "id_ed25519")
		require.NoError(t, os.WriteFile(keyPath, []byte("private key"), 0o600))
		store := testutil.NewMockKeyStore(t)
		store.EXPECT().Path().Return(keyPath)
		store.EXPECT().PublicKeyLine().Return("ssh-ed25519 AAAA habapm", nil)
		root, stdout, stderr := newTestRoot(t, keyStoreOpts(store))

		// When
		err := cli.Execute(root, []string{"key", "show"})

		// Then
		require.NoError(t, err)
		assert.Equal(t, "ssh-ed25519 AAAA habapm\n", stdout.String(), "nothing else may go to standard output")
		assert.Empty(t, stderr.String(), "an existing pair generates no notice")
	})

	t.Run("when_the_pair_is_missing_then_it_is_generated_and_the_notice_goes_to_the_error_stream", func(t *testing.T) {
		t.Parallel()

		// Given a key file that does not exist yet
		keyPath := filepath.Join(t.TempDir(), "id_ed25519")
		store := testutil.NewMockKeyStore(t)
		store.EXPECT().Path().Return(keyPath)
		store.EXPECT().PublicKeyLine().Return("ssh-ed25519 AAAA new", nil)
		root, stdout, stderr := newTestRoot(t, keyStoreOpts(store))

		// When
		err := cli.Execute(root, []string{"key", "show"})

		// Then
		require.NoError(t, err)
		assert.Equal(t, "ssh-ed25519 AAAA new\n", stdout.String())
		assert.Equal(t, "Generated a new key pair in "+keyPath+"\n", stderr.String())
	})

	t.Run("when_the_key_file_cannot_be_read_as_a_private_key_then_the_error_names_the_file_and_standard_output_stays_empty", func(t *testing.T) {
		t.Parallel()

		// Given
		keyPath := filepath.Join(t.TempDir(), "id_ed25519")
		require.NoError(t, os.WriteFile(keyPath, []byte("not a private key\n"), 0o600))
		store := testutil.NewMockKeyStore(t)
		store.EXPECT().Path().Return(keyPath)
		store.EXPECT().PublicKeyLine().Return("", errors.New("failed to parse the private key "+keyPath+": no key found"))
		root, stdout, stderr := newTestRoot(t, keyStoreOpts(store))

		// When
		err := cli.Execute(root, []string{"key", "show"})

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, keyPath)
		assert.Empty(t, stdout.String(), "the failure must leave standard output empty")
		assert.Contains(t, stderr.String(), keyPath)
	})
}

// This test reads the default store location, which the environment decides:
// it sets the user configuration directory and therefore cannot run in
// parallel with other tests.
func TestKeyShow_UsesTheDefaultStoreNextToTheServerList(t *testing.T) {
	// Given no store override, with the user configuration directory pointed
	// at a temporary directory
	configDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configDir)
	root, _, _ := newTestRoot(t, cli.Options{})

	// When
	require.NoError(t, cli.Execute(root, []string{"key", "show"}))

	// Then
	data, err := os.ReadFile(filepath.Join(configDir, "habapm", "id_ed25519"))
	require.NoError(t, err, "the pair must be generated in the directory of the server list")
	assert.Contains(t, string(data), "BEGIN OPENSSH PRIVATE KEY")
}
