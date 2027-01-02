package sshx

import (
	"context"
	"fmt"
)

// installScript adds one public key line to the authorized keys of the SSH
// user. The key line arrives as the first argument, so that it never becomes
// part of the script text. The umask keeps a new .ssh directory at 0700 and
// a new authorized_keys at 0600, and grep adds the line only when it is not
// there yet, so that running the installation again changes nothing.
const installScript = `set -eu
umask 077
mkdir -p "$HOME/.ssh"
file="$HOME/.ssh/authorized_keys"
touch "$file"
grep -qxF -- "$1" "$file" || printf '%s\n' "$1" >> "$file"`

// installKey adds the public key line to the authorized keys of the SSH user
// on the given connection. It runs as the user itself, without sudo.
func installKey(ctx context.Context, client *Client, publicKeyLine string) error {
	if _, err := client.RunAsUser(ctx, []string{"sh", "-c", installScript, "sh", publicKeyLine}); err != nil {
		return fmt.Errorf("the installation command failed: %w", err)
	}

	return nil
}
