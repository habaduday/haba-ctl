// Package keypair keeps the SSH key pair of habapm itself next to the server
// list. The pair is generated the first time it is needed and reused
// afterwards; an existing private key file is never replaced.
package keypair

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	gossh "golang.org/x/crypto/ssh"
)

// keyFile is the name of the private key file in the directory of the server
// list.
const keyFile = "id_ed25519"

const (
	// keyPerm restricts the private key file to the current user.
	keyPerm = 0o600
	// dirPerm restricts the directory that holds it to the current user.
	dirPerm = 0o700
)

// Store keeps the key pair in the directory of the server list.
type Store struct {
	dir string

	once sync.Once
	path string
	line string
	err  error
}

// New returns a store that keeps the private key in the directory the server
// list is stored in.
func New(inventoryPath string) *Store {
	return &Store{dir: filepath.Dir(inventoryPath)}
}

// Path returns the path of the private key file.
func (s *Store) Path() string {
	return filepath.Join(s.dir, keyFile)
}

// PublicKeyLine returns the public key as one line in the format of an
// authorized_keys entry. The first call generates the key pair; later calls
// reuse it.
func (s *Store) PublicKeyLine() (string, error) {
	s.once.Do(s.load)

	return s.line, s.err
}

// load reads the existing private key file or generates the pair, and
// remembers the public key line or the failure.
func (s *Store) load() {
	s.path = s.Path()

	signer, err := readOrCreate(s.path)
	if err != nil {
		s.err = err

		return
	}

	s.line = strings.TrimSpace(string(gossh.MarshalAuthorizedKey(signer.PublicKey())))
}

// readOrCreate returns the signer of the private key at path, generating the
// key pair when the file does not exist yet. The file is created exclusively,
// so of several stores that generate at once the one that created the file
// wins and the others read the key it wrote.
func readOrCreate(path string) (gossh.Signer, error) {
	for {
		signer, readErr := readKey(path)
		if readErr == nil {
			return signer, nil
		}
		if !errors.Is(readErr, os.ErrNotExist) {
			return nil, readErr
		}

		signer, writeErr := generate(path)
		if writeErr == nil {
			return signer, nil
		}
		if !errors.Is(writeErr, os.ErrExist) {
			return nil, writeErr
		}

		// Another store created the file first: read the key it wrote.
	}
}

// readKey parses the private key at path. A file that cannot be parsed is
// reported by name and left as it is.
func readKey(path string) (gossh.Signer, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err // os.ErrNotExist is handled by the caller.
	}

	signer, err := gossh.ParsePrivateKey(data)
	if err != nil {
		return nil, fmt.Errorf("failed to parse the private key %s: %w", path, err)
	}

	return signer, nil
}

// generate creates a new ed25519 pair and writes the private key in the
// OpenSSH format to a new file at path. The directory is created when it is
// missing, as the server list creates its own. The file is created with an
// exclusive create and mode 0600; when the file exists, nothing is written.
func generate(path string) (gossh.Signer, error) {
	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		return nil, fmt.Errorf("failed to create the key directory: %w", err)
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("failed to generate a key pair: %w", err)
	}

	block, err := gossh.MarshalPrivateKey(priv, "")
	if err != nil {
		return nil, fmt.Errorf("failed to encode the private key %s: %w", path, err)
	}

	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, keyPerm)
	if err != nil {
		return nil, err // os.ErrExist is handled by the caller.
	}

	if _, err := file.Write(pem.EncodeToMemory(block)); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("failed to write the private key %s: %w", path, err)
	}
	if err := file.Close(); err != nil {
		return nil, fmt.Errorf("failed to write the private key %s: %w", path, err)
	}

	signer, err := gossh.NewSignerFromKey(priv)
	if err != nil {
		return nil, fmt.Errorf("failed to read back the private key %s: %w", path, err)
	}

	return signer, nil
}
