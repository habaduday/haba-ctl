package cli_test

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gossh "golang.org/x/crypto/ssh"

	"github.com/habaduday/haba-proxy/internal/application/cli"
	"github.com/habaduday/haba-proxy/internal/domain"
	"github.com/habaduday/haba-proxy/internal/infrastructure/inventory"
	"github.com/habaduday/haba-proxy/internal/infrastructure/sshx"
	"github.com/habaduday/haba-proxy/internal/infrastructure/sshx/sshxtest"
)

func TestAgentForgetKey_WhenPinnedKeyForgotten_ThenEntryCleared(t *testing.T) {
	// Given
	inv := inventory.New(filepath.Join(t.TempDir(), "config.json"))
	ctx := context.Background()
	require.NoError(t, inv.Add(ctx, domain.Server{
		Name:      "srv-1",
		Address:   "192.0.2.10",
		Port:      22,
		User:      "root",
		KeyPath:   "/keys/srv-1",
		PinnedKey: "ssh-ed25519 AAAA pinned",
	}))
	var stdout, stderr bytes.Buffer
	root := cli.NewRootCommand(cli.Options{NewInventory: func() (domain.Inventory, error) { return inv, nil }})
	root.SetOut(&stdout)
	root.SetErr(&stderr)

	// When
	err := cli.Execute(root, []string{"agent", "forget-key", "srv-1"})

	// Then
	require.NoError(t, err)
	stored, getErr := inv.Get(ctx, "srv-1")
	require.NoError(t, getErr)
	assert.Empty(t, stored.PinnedKey)
}

func TestAgentForgetKey_WhenNextConnection_ThenFingerprintAskedAgain(t *testing.T) {
	// Given a server whose key is pinned and then forgotten
	s := sshxtest.New(t, nil)
	entry := domain.Server{
		Name:      "srv-1",
		Address:   "127.0.0.1",
		Port:      s.Port(),
		User:      "root",
		KeyPath:   s.ClientKeyFile(),
		PinnedKey: s.HostKeyLine(),
	}
	inv := inventory.New(filepath.Join(t.TempDir(), "config.json"))
	require.NoError(t, inv.Add(context.Background(), entry))
	var stdout, stderr bytes.Buffer
	root := cli.NewRootCommand(cli.Options{NewInventory: func() (domain.Inventory, error) { return inv, nil }})
	root.SetOut(&stdout)
	root.SetErr(&stderr)

	require.NoError(t, cli.Execute(root, []string{"agent", "forget-key", "srv-1"}))
	stored, getErr := inv.Get(context.Background(), "srv-1")
	require.NoError(t, getErr)
	stored.KeyPath = s.ClientKeyFile()
	require.NoError(t, inv.Update(context.Background(), stored))

	prompt := &recordPrompt{answer: true}

	// When the next connection is made
	client, err := sshx.Connect(context.Background(), sshx.Options{
		Server: stored,
		Prompt: prompt,
		Save: func(pinnedKey string) error {
			stored.PinnedKey = pinnedKey

			return inv.Update(context.Background(), stored)
		},
	})

	// Then
	require.NoError(t, err)
	defer client.Close()
	require.Len(t, prompt.hosts, 1, "the fingerprint must be asked for again")
	hostKey, _, _, _, parseErr := gossh.ParseAuthorizedKey([]byte(s.HostKeyLine()))
	require.NoError(t, parseErr)
	assert.Equal(t, gossh.FingerprintSHA256(hostKey), prompt.fingerprints[0])
}

// recordPrompt is a fingerprint prompt that answers with a canned value and
// records what it was asked.
type recordPrompt struct {
	answer       bool
	hosts        []string
	fingerprints []string
}

func (p *recordPrompt) Confirm(host, fingerprint string) (bool, error) {
	p.hosts = append(p.hosts, host)
	p.fingerprints = append(p.fingerprints, fingerprint)

	return p.answer, nil
}
