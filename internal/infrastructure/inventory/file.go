// Package inventory stores the habapm server list on the user's machine.
package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"

	"github.com/habaduday/haba-proxy/internal/domain"
)

const (
	// dirPerm restricts the configuration directory to the current user.
	dirPerm = 0o700
)

// serverListFile is the on-disk shape of the server list.
type serverListFile struct {
	Servers []domain.Server `json:"servers"`
}

// FileInventory is a server inventory stored in a single JSON file. The file
// is read on every operation, so several instances on one path see the same
// data.
type FileInventory struct {
	path string
	mu   sync.Mutex
}

// New returns a file inventory stored at path.
func New(path string) *FileInventory {
	return &FileInventory{path: path}
}

// DefaultPath returns the path of the server list file: config.json inside a
// habapm directory under the user's configuration directory, as returned by
// Go's standard os.UserConfigDir function.
func DefaultPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("failed to resolve the user configuration directory: %w", err)
	}

	return filepath.Join(dir, "habapm", "config.json"), nil
}

// Add stores a new server entry. It fails when a server with the same name is
// already in the list.
func (f *FileInventory) Add(_ context.Context, server domain.Server) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	servers, err := f.load()
	if err != nil {
		return err
	}

	if indexOf(servers, server.Name) >= 0 {
		return fmt.Errorf("%w: %s", domain.ErrServerExists, server.Name)
	}

	return f.save(append(servers, server))
}

// Get returns the entry stored under the given name.
func (f *FileInventory) Get(_ context.Context, name string) (domain.Server, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	servers, err := f.load()
	if err != nil {
		return domain.Server{}, err
	}

	i := indexOf(servers, name)
	if i < 0 {
		return domain.Server{}, fmt.Errorf("%w: %s", domain.ErrServerNotFound, name)
	}

	return servers[i], nil
}

// List returns every stored entry.
func (f *FileInventory) List(_ context.Context) ([]domain.Server, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	servers, err := f.load()
	if err != nil {
		return nil, err
	}

	return append([]domain.Server(nil), servers...), nil
}

// Update replaces the entry stored under the given entry's name.
func (f *FileInventory) Update(_ context.Context, server domain.Server) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	servers, err := f.load()
	if err != nil {
		return err
	}

	i := indexOf(servers, server.Name)
	if i < 0 {
		return fmt.Errorf("%w: %s", domain.ErrServerNotFound, server.Name)
	}

	servers[i] = server

	return f.save(servers)
}

// Remove forgets the entry stored under the given name.
func (f *FileInventory) Remove(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	servers, err := f.load()
	if err != nil {
		return err
	}

	i := indexOf(servers, name)
	if i < 0 {
		return fmt.Errorf("%w: %s", domain.ErrServerNotFound, name)
	}

	return f.save(append(servers[:i], servers[i+1:]...))
}

// load reads and parses the server list file. A missing file is an empty
// list, not an error.
func (f *FileInventory) load() ([]domain.Server, error) {
	data, err := os.ReadFile(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("failed to read the server list: %w", err)
	}

	var state serverListFile
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("failed to parse the server list %s: %w", f.path, err)
	}

	return state.Servers, nil
}

// save writes the server list file, replacing the previous content. The list
// is written next to its file and renamed over it, so that a failure or an
// interruption cannot leave a truncated list behind: its tokens cannot be
// recovered without deploying every server again. The temporary file is
// created with user-only permissions, so every rewrite has the right mode
// without setting it again: the list holds the agent tokens in plain text.
func (f *FileInventory) save(servers []domain.Server) error {
	dir := filepath.Dir(f.path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("failed to create the server list directory: %w", err)
	}

	data, err := json.MarshalIndent(serverListFile{Servers: servers}, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to encode the server list: %w", err)
	}

	tmp, err := os.CreateTemp(dir, filepath.Base(f.path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("failed to write the server list: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath) // Does nothing once the file was renamed.

	if _, err := tmp.Write(append(data, '\n')); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to write the server list: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("failed to write the server list: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("failed to write the server list: %w", err)
	}
	if err := os.Rename(tmpPath, f.path); err != nil {
		return fmt.Errorf("failed to write the server list: %w", err)
	}

	return nil
}

// indexOf returns the position of the named server, or -1 when it is absent.
func indexOf(servers []domain.Server, name string) int {
	for i, server := range servers {
		if server.Name == name {
			return i
		}
	}

	return -1
}
