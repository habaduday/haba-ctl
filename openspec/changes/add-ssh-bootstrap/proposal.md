# Proposal

## Why

`habapm agent deploy` needs a private key that the server already accepts. A fresh VPS often comes with nothing but a root password, or with no password at all and a provider panel where a public key is chosen when the server is created. In both cases a person has to generate a key and install it by hand before `habapm` can do anything. This change closes that gap: `habapm` keeps one key pair of its own, installs its public key with the server's password when it is asked for once, and prints the public key for the panel.

## What Changes

- `habapm` generates an ed25519 key pair the first time it needs one and keeps it next to the server list. Every server deployed without `--key` uses this pair.
- `--key` becomes optional for `habapm agent deploy`. Without it, the server entry records the path of `habapm`'s own key.
- When the server does not accept the key, `habapm agent deploy` asks for the SSH user's password, installs its public key on the server and connects again with the key. The password is typed in the terminal and is not kept: it is not a command-line flag, it is written nowhere, and it is never used for `sudo`.
- The password is asked for only after the server's fingerprint has been confirmed. Reading the fingerprint of a server without a pinned key therefore moves to a connection that stops right after the key exchange and sends no credential. This changes the order for `--key` as well: the fingerprint question now comes before a refused key is reported.
- New command `habapm key show` prints `habapm`'s public key, for a provider panel that takes the key when the VPS is created. It generates the pair when it does not exist yet.
- Only `agent deploy` asks for a password. The other commands keep connecting with the key alone.
- The end-to-end test environment gets a server state with a root password and no key.
- Not in this change: disabling password login or changing the `sshd` configuration, `sudo` with a password, a key per server, and a dialog for the password in the later GUI.

## Capabilities

### New Capabilities

- `client-key`: the SSH key pair that `habapm` generates, keeps for all of its servers and shows on request.

### Modified Capabilities

- `ssh-access`: the fingerprint of a server without a pinned key is confirmed before any authentication; a server that refuses the key can be reached with its password once, so that the key is installed; a key given with `--key` stays the only way in.
- `server-inventory`: a server entry can record `habapm`'s own key, so the key path of an entry is no longer necessarily the user's.
- `agent-deploy`: the key path becomes optional when deploying to a server that is not in the list yet.

## Impact

- Code: `internal/infrastructure/sshx` (the connection that sends no credential, the password fallback on a verified connection, installing the key as the SSH user), a new package that generates and keeps the key pair, `internal/application/cli` (the deploy flow and `habapm key show`), `internal/infrastructure/sshx/sshxtest` (password authentication), and `tests/e2e`.
- The behavior of the fingerprint question changes for every connection to a server without a pinned key, with or without `--key`.
- No new dependency: the terminal library is already used to detect a terminal.
- Depends on the change `add-habapa-deploy`, which is implemented and archived.
