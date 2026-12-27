package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/habaduday/haba-proxy/internal/domain"
)

// ResolveServer returns the server a command works with. An explicit name is
// looked up directly; without a name, the single configured server is used
// and any other inventory state produces an error that names the configured
// servers.
func ResolveServer(ctx context.Context, inv domain.Inventory, name string) (domain.Server, error) {
	servers, err := inv.List(ctx)
	if err != nil {
		return domain.Server{}, fmt.Errorf("failed to read the server list: %w", err)
	}

	if name != "" {
		server, err := inv.Get(ctx, name)
		if err != nil {
			return domain.Server{}, fmt.Errorf("%w; available servers: %s", err, serverNames(servers))
		}

		return server, nil
	}

	switch len(servers) {
	case 0:
		return domain.Server{}, fmt.Errorf("%w: no servers are configured", domain.ErrServerNotFound)
	case 1:
		return servers[0], nil
	default:
		return domain.Server{}, fmt.Errorf("a server name is required; available servers: %s", serverNames(servers))
	}
}

// serverNames joins the names of the given servers for an error message.
func serverNames(servers []domain.Server) string {
	names := make([]string, len(servers))
	for i, server := range servers {
		names[i] = server.Name
	}

	return strings.Join(names, ", ")
}
