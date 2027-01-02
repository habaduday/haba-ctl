package keypair_test

import (
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gossh "golang.org/x/crypto/ssh"

	"github.com/habaduday/haba-ctl/internal/infrastructure/keypair"
)

// newStore returns a store whose key file lives in a temporary directory,
// named as the directory of an inventory file would be.
func newStore(t *testing.T) *keypair.Store {
	t.Helper()

	return keypair.New(filepath.Join(t.TempDir(), "config.json"))
}

// parseSigner parses the private key file at path.
func parseSigner(t *testing.T, path string) gossh.Signer {
	t.Helper()

	data, err := os.ReadFile(path)
	require.NoError(t, err)

	signer, err := gossh.ParsePrivateKey(data)
	require.NoError(t, err)

	return signer
}

// authorizedLine returns the public key of the signer as one authorized-key
// line without the trailing newline.
func authorizedLine(t *testing.T, signer gossh.Signer) string {
	t.Helper()

	line := string(gossh.MarshalAuthorizedKey(signer.PublicKey()))
	require.NotEmpty(t, line)

	return line[:len(line)-1]
}

func TestStore_PublicKeyLine_GeneratesAndReusesThePair(t *testing.T) {
	t.Parallel()

	t.Run("when_the_key_file_is_missing_then_a_pair_is_generated_with_its_mode_and_matching_public_key", func(t *testing.T) {
		t.Parallel()

		// Given
		store := newStore(t)

		// When
		line, err := store.PublicKeyLine()

		// Then
		require.NoError(t, err)
		assert.NotEmpty(t, line)
		assert.NotContains(t, line, "\n", "the public key must be one line")

		info, statErr := os.Stat(store.Path())
		require.NoError(t, statErr)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

		parsed := parseSigner(t, store.Path())
		assert.Equal(t, authorizedLine(t, parsed), line, "the public key must belong to the private key in the file")
	})

	t.Run("when_the_key_file_exists_then_the_pair_is_reused_and_the_file_is_unchanged", func(t *testing.T) {
		t.Parallel()

		// Given
		store := newStore(t)
		first, err := store.PublicKeyLine()
		require.NoError(t, err)
		info, statErr := os.Stat(store.Path())
		require.NoError(t, statErr)

		// When
		second, err := keypair.New(filepath.Join(filepath.Dir(store.Path()), "config.json")).PublicKeyLine()

		// Then
		require.NoError(t, err)
		assert.Equal(t, first, second, "the existing pair must be reused")

		infoAfter, statErr := os.Stat(store.Path())
		require.NoError(t, statErr)
		assert.Equal(t, info.ModTime(), infoAfter.ModTime(), "the file must not be rewritten")
		assert.Equal(t, info.Mode(), infoAfter.Mode())
	})

	t.Run("when_the_key_file_is_not_a_private_key_then_the_error_names_the_file_and_the_file_is_left_as_it_is", func(t *testing.T) {
		t.Parallel()

		// Given
		store := newStore(t)
		junk := "this is not a private key\n"
		require.NoError(t, os.WriteFile(store.Path(), []byte(junk), 0o600))

		// When
		_, err := store.PublicKeyLine()

		// Then
		require.Error(t, err)
		assert.ErrorContains(t, err, store.Path())
		data, readErr := os.ReadFile(store.Path())
		require.NoError(t, readErr)
		assert.Equal(t, junk, string(data), "the file must be left as it is")
	})

	t.Run("when_two_stores_generate_at_once_then_both_end_with_the_same_key", func(t *testing.T) {
		t.Parallel()

		// Given two stores on the same key file location
		dir := t.TempDir()
		inventoryPath := filepath.Join(dir, "config.json")
		a, b := keypair.New(inventoryPath), keypair.New(inventoryPath)

		// When both read the public key at once
		var (
			wg      sync.WaitGroup
			lineA   string
			lineB   string
			errA    error
			errB    error
			start   = make(chan struct{})
			answers sync.WaitGroup
		)
		answers.Add(2)
		wg.Add(2)
		go func() {
			defer wg.Done()
			answers.Done()
			<-start
			lineA, errA = a.PublicKeyLine()
		}()
		go func() {
			defer wg.Done()
			answers.Done()
			<-start
			lineB, errB = b.PublicKeyLine()
		}()
		answers.Wait()
		close(start)
		wg.Wait()

		// Then
		require.NoError(t, errA)
		require.NoError(t, errB)
		assert.Equal(t, lineA, lineB, "the store that lost the create must read the key the winner wrote")

		parsed := parseSigner(t, a.Path())
		assert.Equal(t, authorizedLine(t, parsed), lineA)
		info, statErr := os.Stat(a.Path())
		require.NoError(t, statErr)
		assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	})
}

func TestStore_Path_IsInTheDirectoryOfTheServerList(t *testing.T) {
	t.Parallel()

	// Given
	inventoryPath := filepath.Join(t.TempDir(), "habapm", "config.json")

	// When
	store := keypair.New(inventoryPath)

	// Then
	assert.Equal(t, filepath.Join(filepath.Dir(inventoryPath), "id_ed25519"), store.Path())
}
