package domain

import "context"

// Inventory is the local list of servers that habapm keeps. Entries are
// addressed by their unique name. Implementations must reject a duplicate
// name on Add and an unknown name on Get, Update and Remove.
type Inventory interface {
	// Add stores a new server entry.
	Add(ctx context.Context, server Server) error
	// Get returns the entry stored under the given name.
	Get(ctx context.Context, name string) (Server, error)
	// List returns every stored entry.
	List(ctx context.Context) ([]Server, error)
	// Update replaces the entry stored under the given entry's name.
	Update(ctx context.Context, server Server) error
	// Remove forgets the entry stored under the given name.
	Remove(ctx context.Context, name string) error
}
