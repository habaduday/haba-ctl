# Proposal

## Why

`habapm agent deploy` needs a private key that the server already accepts, and a fresh VPS has none: it comes with nothing but a root password, or with no password at all and a provider's panel where the public key is chosen when the server is created. Either way, the user has to generate a key and install it by hand before `habapm` can deploy.

## What Changes

- `--key` becomes optional for `habapm agent deploy`. Without it, the server entry records the path of `habapm`'s own key: an ed25519 pair that `habapm` generates the first time it needs one and keeps next to the server list.
- When the server does not accept the key, `habapm agent deploy` asks for the SSH user's password, installs its public key on the server and connects again with the key. The user types the password in the terminal, and `habapm` does not keep it: there is no command-line flag for it, `habapm` writes it nowhere and never uses it for `sudo`.
- `habapm agent deploy` asks for the password only after the user has confirmed the server's fingerprint. `habapm` therefore reads the host key of a server without a pinned key on a connection that stops right after the key exchange and sends no credential. This changes the order for `--key` as well: the fingerprint question now comes before `habapm` reports that the server does not accept the key.
- New command `habapm key show` prints `habapm`'s public key, for a provider's panel.
- Only `agent deploy` asks for a password; the other commands keep connecting with the key alone.
- The end-to-end test environment gets a server state with a root password and no key.
- Not in this change: disabling password login or changing the `sshd` configuration, `sudo` with a password, a key per server, and a dialog for the password in a future GUI.

## Capabilities

### New Capabilities

- `client-key`: `habapm`'s own key pair.

### Modified Capabilities

- `ssh-access`: the user confirms the fingerprint of a server without a pinned key before `habapm` sends any credential; when the server does not accept `habapm`'s own key, `habapm agent deploy` logs in with the password to install the key; with `--key`, `habapm` asks for no password.
- `server-inventory`: a server entry can record `habapm`'s own key, so the key path of an entry is no longer necessarily the user's.
- `agent-deploy`: the key path becomes optional when deploying to a server that is not in the list yet.

## Impact

- Code: `internal/infrastructure/sshx`, a new package that generates and keeps the key pair, `internal/application/cli`, `internal/infrastructure/sshx/sshxtest` and `tests/e2e`.
- No new dependency: the terminal library is already used to detect a terminal.
- Depends on the change `add-habapa-deploy`, which is implemented and archived.
