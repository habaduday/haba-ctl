# Design

## Context

See `proposal.md` for the why and `specs/` for the required behavior.

What `add-habapa-deploy` left in the code, as far as this change touches it:

- `sshx.Connect` (`internal/infrastructure/sshx/connect.go`) loads the private key from the entry's key path. It dials a server with a pinned key through a host-key callback that refuses any other key. For a server without a pinned key, `fetchHostKey` opens a connection that authenticates with the key and only records the presented key; `Connect` then asks for the fingerprint, stores the key through a callback and dials again.
- Without a prompt, `Connect` fails for a server without a pinned key instead of pinning the key silently. The commands pass a nil prompt when standard input is not a terminal, and a prompt that asks on the command's streams otherwise, with the question on the error stream.
- `sshx` prefixes every command of a non-root user with `env LC_ALL=C sudo -n --`, and runs uploads as root as well (`run.go`, `upload.go`).
- `habapm agent deploy` resolves the server, opens the session and runs the deployment. For a new server the user gives `--addr`, `--user` and `--key`, and `habapm` adds the server to the list once the user has confirmed the fingerprint (`internal/application/cli/agent.go`). `agent exec` and `agent status` open their session through the same function.
- The server list is `config.json` in a `habapm` directory under the user's configuration directory. `habapm` writes it atomically and makes it readable by the user only (`internal/infrastructure/inventory/file.go`).
- The end-to-end environment installs one public key for `root` and sets `PermitRootLogin prohibit-password` (`tests/e2e/`).

Facts about `golang.org/x/crypto/ssh` (v0.62.0) that the decisions below rely on:

- The host-key callback runs right after the key exchange and before any authentication. When it returns an error, the handshake ends with that error and nothing else is sent.
- The library tries `none` first, then the first method of the configuration that the server still allows and that was not tried yet, in the order of the list. With the key first and the password second, the library asks for the password only after the server refused the key.
- A server that allows no password login for the SSH user does not list the password method. OpenSSH answers `publickey` alone for `root` when `PermitRootLogin` is `prohibit-password`, so the library never asks for a password there.
- A method whose callback returns an error counts as a failed attempt, and the library moves on to the next method. It does not try a refused password again on the same connection.
- `password` and `keyboard-interactive` are two separate methods, and a server may offer only one of them. The keyboard-interactive callback receives the server's questions and returns one answer per question.
- The library returns an authentication failure as an error without a type, so the error alone does not tell an authentication failure from a transport failure.

## Decisions

### 1. The key pair is kept next to the server list, in the OpenSSH format, and is never replaced

A new package, `internal/infrastructure/keypair`, generates the pair and keeps the private key here:

```
<user config dir>/habapm/
  config.json      the server list
  id_ed25519       habapm's private key, OpenSSH format, 0600
```

- OpenSSH format, because an older `habapm` and the `ssh` command line can read the file as well. An older `habapm` still connects to the servers this change deployed, and rolling back leaves nothing behind but the public key in their authorized keys, where it does no harm.
- The directory of the server list, because the command tree derives it from the inventory path, so the key file and the server list always share one directory. The end-to-end tests then need nothing but `XDG_CONFIG_HOME`, which they already set.
- An exclusive create with mode `0600`, and we never replace an existing file, because every server deployed with it would stop accepting `habapm`. When two processes generate the pair at once, the second fails to create the file and reads the file the first wrote.

`habapm` reports a file that exists but cannot be read as a private key as an error that names the file, and leaves the file as it is.

We add a small `KeyStore` interface to `internal/domain`: the path of the key file, and the public key line, generated on first use. The commands take the store through their options, as they take the inventory. Mockery generates a mock for the tests.

What we give up: a key file that is not a private key stops every deployment until the user restores it, or removes it and deploys every server again. We also give up rotation and import: `habapm` neither replaces its pair nor takes a key the user already has as its own.

### 2. The notice about a generated key goes to the error stream

When `agent deploy` or `key show` generates the pair, `habapm` prints one line to the error stream naming the key file. The standard output of `key show` holds only the public key, and the standard output of a deployment only the output of the final check.

The user has to be able to paste the standard output of `key show` into a panel and pipe it to another command, so nothing else may go there. The notice still tells the user which file the servers depend on.

What we give up: a script that reads only the standard output of a deployment cannot tell that a key was generated.

### 3. A probe that sends no credential reads the host key

The fetching connection becomes a probe. Its host-key callback records the presented key and returns an error, which ends the handshake. We give the probe no authentication method, so it sends nothing after the key exchange: no private key and no password. The rest is unchanged: `habapm` shows the fingerprint, stores the key once the user confirms it and dials again with the key pinned.

We use the probe for every server without a pinned key, with or without `--key`.

We chose this because the user must not type the password before the fingerprint is confirmed, and a fresh server has no key that could authenticate a fetching connection. One way to read a host key is also simpler than two.

What we give up: with `--key`, the user answers a fingerprint question even when the server refuses the key. The key stays pinned, so a retry with the right key asks nothing.

On trust: before this change, `habapm` asked for the fingerprint only after the key authenticated. A successful authentication proved nothing about the server, because a server that presents its own key can also accept any key. The fingerprint the user confirmed was and is the only check of the server's identity, as on a first connection with OpenSSH.

Alternatives we rejected:

- Keeping the authenticating fetch when a key exists and probing only when the password is needed: it leaves two ways to read a host key, and the difference is invisible to the user.
- Authenticating with the password on the fetching connection and asking for the fingerprint afterwards: it sends the password to a server whose fingerprint the user has not confirmed.
- Asking for the fingerprint inside the callback, on one connection: the handshake is bounded by the connect timeout, which would end the connection while the user decides, and a fingerprint the user rejects would be reported from inside the handshake.

### 4. The key is tried first and the password second, on one connection with the host key verified

The verified dial (`dialVerified`) takes a list of authentication methods instead of one signer:

```
[ public key ]                                   the usual connection
[ public key, password, keyboard-interactive ]   when the bootstrap is enabled
```

The library tries the methods in order and skips one the server does not allow. So the user types a password only when the server refused the key and allows a password login. The host key was verified before any of this. We chose one connection because it verifies the host key once per attempt, and because `habapm` reads the password only when the server refused the key.

One password source belongs to one connection. The first method that asks the source reads the password through the prompt. A second method that asks gets an error, so `habapm` sends the password at most once per connection: when the `password` method failed, the same password fails through `keyboard-interactive` as well. The source remembers a canceled prompt, so the next method fails at once instead of asking again.

We tell the failure cases apart without parsing error texts:

- We build the public-key method from a callback, which records that we offered the key.
- The password source records whether it was asked.
- A canceled prompt returns a sentinel error, which the handshake returns unchanged.

| Key offered | Password asked | Handshake failed with | Reported as |
|---|---|---|---|
| no | no | anything | a connection failure, as today |
| yes | no | anything | the server accepts neither the key nor a password login |
| yes | yes | the cancel error | canceled, with no retry |
| yes | yes | anything else | the password was refused, next attempt |

The report that a server accepts neither the key nor a password login tells the user what to do: choose the public key in the provider's panel, which `habapm key show` prints, or use an SSH user that may log in with a password.

Each attempt is a new connection, so `habapm` asks again for a refused password at most three times in total. The new connection verifies the host key again, which costs nothing.

When the password authenticates, `habapm` installs the key on that connection (decision 6), closes it and dials again with the key alone. The deployment runs on the new connection. The new connection has no password method, so a key that is still refused is reported with its possible causes.

The password comes from a `PasswordPrompt` interface next to the fingerprint prompt. `sshx` calls it only when the server refused the key, so the user types no password when the server has the key. The terminal implementation prints `Password for <user>@<host>: ` to the error stream, reads the answer with echo turned off and prints a newline. `habapm` treats an ended input or a failed read as a canceled prompt. There is no option for the password and no environment variable; the password stays in one string for the time of one attempt. While `habapm` waits for the answer, the interrupt key keeps its default effect, as it does for the fingerprint: the command ends at once and nothing is installed.

What we give up: each refused password leads to a new connection. Without a terminal nobody can answer the prompt, so `habapm` turns the bootstrap off and reports the refused key with a hint to run the command in a terminal to install the key with the server's password, as it reports a server without a pinned key today.

Alternatives we rejected:

- A separate password connection after the key connection failed: it doubles the connections in the common case of a key the server does not have yet, and gains nothing, since the library already falls through the methods.
- Retrying the password on the same connection: the library does not try a refused method again, and working around it means handling the authentication handshake ourselves.

### 5. Only `agent deploy` bootstraps

We add an optional bootstrap setting to `sshx.Options`: the password prompt, the public key line to install and a writer for short notices. `Connect` falls back to the password only when it is set.

`agent deploy` sets it when the deployment uses `habapm`'s own key and there is a terminal to ask in. `agent exec` and `agent status` open their session without it and report a server that refuses the key with a hint to deploy again. Those commands must not change a server.

`habapm` recognizes its own key by the entry's key path, which it compares with the key store's path. We add no field to the server list, so `habapm` loads lists written before this change unchanged. `agent deploy` bootstraps only when the two paths match. When the key file is missing, `habapm` generates it if it is `habapm`'s own and reports it as an error if it is the user's, as today.

What we give up: an explicit marker in the entry. We rejected a field that marks `habapm`'s key because an older `habapm` would read entries whose key path it does not account for, and the path already says which key it is.

### 6. The key is installed as the SSH user, without `sudo`

`habapm` installs the key with one command on the connection that authenticated with the password. It is the only command that runs as the SSH user without `sudo`. `~/.ssh/authorized_keys` has to belong to that user, and `sudo` may need a password on that server.

We pass the key line as an argument and never put it into the script text:

```
sh -c <script> sh <key line>

set -eu
umask 077
mkdir -p "$HOME/.ssh"
file="$HOME/.ssh/authorized_keys"
touch "$file"
grep -qxF -- "$1" "$file" || printf '%s\n' "$1" >> "$file"
```

- `sshd` sets `$HOME` to the user's home directory, the same directory it resolves `~/.ssh/authorized_keys` against.
- `umask 077` makes a new `.ssh` directory `0700` and a new file `0600`.
- `grep -qxF` matches the whole line, so running the installation again adds nothing.
- We quote every argument with the function that quotes the arguments of every other command.

Notices go to the error stream: one line before `habapm` asks for the password, saying that the server refused the key, and one line when the key is installed.

`habapm` then closes that connection, and the key has to authenticate on a new one. When the server still refuses the key, the error names the key file and the possible causes: `PubkeyAuthentication no`, an `AuthorizedKeysFile` elsewhere, a home directory or `.ssh` directory that others may write, which `StrictModes` refuses, and `PermitRootLogin no`.

We require a new connection because `habapm` reports success only after it connected with the key. Installing the key first and deploying on the connection that authenticated with the password would leave an agent that `habapm` cannot connect to afterwards, if the server still refuses the key.

What we give up: this one command runs without the `sudo` prefix that every other command has, and files that exist keep their mode. Changing the mode of a file the user already had is not part of this change; `sshd` refuses only files that others may write.

Alternative we rejected: uploading the file as root and changing its owner. It needs `sudo` at the moment `sudo` may need a password, and it is easy to get the ownership of an existing file wrong.

### 7. The end-to-end tests switch one server between two states

A helper switches the running server to the password state through `docker compose exec`: it sets the password of `root`, removes the authorized key, sets `PermitRootLogin yes` and restarts `ssh`. Another helper restores the key state.

We chose states of one stack over a second container: the harness starts the stack once, and each test brings the server to the state it needs, as the tests of `add-habapa-deploy` do.

What we give up: every test that changes the state has to restore it.

## Risks / Trade-offs

- [Three refused passwords can trigger a ban by a tool such as fail2ban] → At most three attempts with one password per connection. We try the key first, so a server that has the key never gets a password attempt.
- [The keyboard-interactive questions ask for something else, such as a second factor] → `habapm` returns the password as the answer to every question. Such a server then refuses the password, and `habapm` reports that. Not supported.
- [Password login stays enabled on the server] → We leave it to a later agent operation, because disabling it can lock the user out.
- [The key file is lost] → `habapm` generates a new pair and bootstraps every server again with its password. The notice on generation tells the user that it happened.
- [Windows does not enforce mode bits] → The same as for the server list: the configuration directory is readable by the user alone by default.
