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
// key pair when the file does not exist yet. The name is published
// exclusively together with its content, so of several stores that generate
// at once the one that published the file wins and the others read the key
// it wrote.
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

// generate creates a new ed25519 pair and publishes the private key at path
// in the OpenSSH format. The key is written to a temporary file in the same
// directory and then linked to its name: a name that appears only together
// with its full content cannot be read half-written, and a link never
// replaces an existing file, so the pair is never replaced. Of several
// stores that generate at once, the one whose link wins publishes the key
// and the others read the complete file it wrote.
func generate(path string) (gossh.Signer, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return nil, fmt.Errorf("failed to create the key directory: %w", err)
	}

	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("failed to generate a key pair: %w", err)
	}

	block, err := gossh.MarshalPrivateKey(priv, "")
	if err != nil {
		return nil, fmt.Errorf("failed to encode the private key: %w", err)
	}

	tmp, err := os.CreateTemp(dir, keyFile+".*.tmp")
	if err != nil {
		return nil, fmt.Errorf("failed to create a temporary file for the private key: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath) // Does nothing once the name was linked.

	// CreateTemp makes the file readable by the current user only.
	if _, err := tmp.Write(pem.EncodeToMemory(block)); err != nil {
		_ = tmp.Close()
		return nil, fmt.Errorf("failed to write the private key: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, fmt.Errorf("failed to write the private key: %w", err)
	}

	if err := os.Link(tmpPath, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return nil, os.ErrExist // Handled by the caller.
		}

		return nil, fmt.Errorf("failed to publish the private key %s: %w", path, err)
	}

	signer, err := gossh.NewSignerFromKey(priv)
	if err != nil {
		return nil, fmt.Errorf("failed to read back the private key %s: %w", path, err)
	}

	return signer, nil
}
