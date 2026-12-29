# Proposal

## Why

`habapm agent deploy` needs a private key that the server already accepts, and a fresh VPS has none: it comes with nothing but a root password, or with no password at all and a provider panel where the public key is chosen when the server is created. Either way, a person has to generate a key and install it by hand before `habapm` can do anything.

## What Changes

- `--key` becomes optional for `habapm agent deploy`. Without it, the server entry records the path of `habapm`'s own key: an ed25519 pair that `habapm` generates the first time it needs one and keeps next to the server list.
- When the server does not accept the key, `habapm agent deploy` asks for the SSH user's password, installs its public key on the server and connects again with the key. The password is typed in the terminal and is not kept: it is not a command-line flag, it is written nowhere, and it is never used for `sudo`.
- The password is asked for only after the server's fingerprint has been confirmed. Reading the fingerprint of a server without a pinned key therefore moves to a connection that stops right after the key exchange and sends no credential. This changes the order for `--key` as well: the fingerprint question now comes before a refused key is reported.
- New command `habapm key show` prints `habapm`'s public key, for the provider panel.
- Only `agent deploy` asks for a password; the other commands keep connecting with the key alone.
- The end-to-end test environment gets a server state with a root password and no key.
- Not in this change: disabling password login or changing the `sshd` configuration, `sudo` with a password, a key per server, and a dialog for the password in the later GUI.

## Capabilities

### New Capabilities

- `client-key`: `habapm`'s own key pair.

### Modified Capabilities

- `ssh-access`: the fingerprint of a server without a pinned key is confirmed before any authentication; a server that refuses the key can be reached with its password once, so that the key is installed; a key given with `--key` stays the only way in.
- `server-inventory`: a server entry can record `habapm`'s own key, so the key path of an entry is no longer necessarily the user's.
- `agent-deploy`: the key path becomes optional when deploying to a server that is not in the list yet.

## Impact

- Code: `internal/infrastructure/sshx`, a new package that generates and keeps the key pair, `internal/application/cli`, `internal/infrastructure/sshx/sshxtest` and `tests/e2e`.
- No new dependency: the terminal library is already used to detect a terminal.
- Depends on the change `add-habapa-deploy`, which is implemented and archived.
