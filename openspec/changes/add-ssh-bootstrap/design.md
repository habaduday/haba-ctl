# Design

## Context

See `proposal.md` for motivation and `specs/` for the required behavior.

This change builds on `add-habapa-deploy`, which is implemented and archived. What it provides, as found by reading the code:

- `sshx.Connect` (`internal/infrastructure/sshx/connect.go`) loads the private key from the entry's key path. A pinned server is dialed with a callback that refuses any other host key. A server without a pinned key is reached by a fetching connection that authenticates with the key and only records the presented key; the fingerprint is asked, stored through a callback, and the server is dialed again.
- A nil prompt makes an unpinned server fail instead of pinning silently. The command line hands a nil prompt when standard input is not a terminal, and asks on the command's streams otherwise, with the question on the error stream.
- Every command of a non-root user is prefixed with `env LC_ALL=C sudo -n --`, and uploads run as root as well (`run.go`, `upload.go`).
- `habapm agent deploy` resolves the server, opens the session and runs the deployment. A new server needs `--addr`, `--user` and `--key`, and enters the list when its host key is confirmed (`internal/application/cli/agent.go`).
- The other agent commands, `agent exec` and `agent status`, open their session through the same function.
- The server list is `config.json` in a `habapm` directory under the user's configuration directory. It is written atomically and readable by the user only (`internal/infrastructure/inventory/file.go`).
- The in-process SSH server of the tests authenticates one public key and runs commands with the local shell (`internal/infrastructure/sshx/sshxtest/server.go`).
- The end-to-end environment installs one public key for `root` and sets `PermitRootLogin prohibit-password`. Its terminal helper types one answer when `[y/N]` appears (`tests/e2e/`).
- `golang.org/x/term` is already a dependency, used to detect a terminal.

Facts found by reading `golang.org/x/crypto/ssh` (v0.62.0), which shape the approach:

- The host-key callback runs right after the key exchange and before any authentication. An error returned by it ends the handshake with that error, and nothing else is sent.
- Authentication tries `none` first, then the first method of the configuration that the server still allows and that was not tried yet, in the order of the list. With the key first and the password second, the password is requested only after the server refused the key.
- A server that allows no password login for the user does not list the password method. OpenSSH answers `publickey` alone for `root` when `PermitRootLogin` is `prohibit-password`, so a password callback is never called there.
- A method whose callback returns an error counts as a failed attempt, and the library moves on to the next method. A refused password is not tried again on the same connection.
- `password` and `keyboard-interactive` are two separate methods, and a server may offer only one of them. The keyboard-interactive callback receives the server's questions and returns one answer per question.
- An authentication failure is reported as an error without a type. It cannot be told from a transport failure by the error alone.

## Goals / Non-Goals

**Goals:**

- A fresh server with nothing but a password is deployed with one command, the password is typed once, and the run ends with `echo_ok` printing `OK`.
- No credential reaches a server whose host key was neither pinned nor confirmed.
- The password exists in memory only, for the time of one connection attempt.
- A server that already has the key is never asked for a password.

**Non-Goals:**

- Changing the `sshd` configuration of a server, in particular disabling password login once the key works.
- Using the password for `sudo`. A non-root user still needs passwordless `sudo`.
- A key per server, replacing or rotating the key pair, and importing a key the user already has.
- Servers whose keyboard-interactive login asks for something other than the password, such as a second factor.
- Servers whose `AuthorizedKeysFile` points somewhere else than the user's `.ssh` directory.

## Decisions

### 1. Command surface

```
habapm agent deploy <name> [--addr host:port] [--user user] [--key path] [--agent-bin path]
habapm key show
```

`--key` is optional. Without it the deployment uses `habapm`'s own key pair and may ask for the server's password. With it, a key the server refuses is an error and nothing is asked, as before.

When `agent deploy` generates the key pair, it prints one line to the error stream naming the key file. Standard output keeps carrying the output of the final check only.

`habapm key show` prints the public key as one line to standard output, and the same one-line notice to the error stream when it generates the pair.

Rationale: the standard output of `key show` must be paste-able into a panel and pipe-able to another command, so nothing else may be printed there. The notice on generation tells the user which file the servers come to depend on, without printing a key into the output of a deployment.

### 2. The key pair is kept next to the server list

A new package, `internal/infrastructure/keypair`, generates and keeps the pair:

```
<user config dir>/habapm/
  config.json      the server list
  id_ed25519       habapm's private key, OpenSSH format, 0600
```

- The pair is ed25519. The private key is written in the OpenSSH format, so an older `habapm` and the `ssh` command line can use the file as well. The public key is produced as an authorized-key line.
- The directory is the directory of the server list file. The command tree derives it from the inventory path, so the two files cannot drift apart, and the end-to-end tests need nothing but `XDG_CONFIG_HOME`, which they already set.
- The file is created with an exclusive create and mode `0600`. An existing file is never replaced: every server deployed with it would stop accepting `habapm`. When two processes generate the pair at once, the one that loses reads the file the other wrote.
- A file that exists but cannot be read as a private key is an error that names the file. `habapm` does not replace it. The user decides whether to restore it, or to remove it and deploy every server again.

The package is reached through a small interface in `internal/domain` with two methods: the path of the key file, and the public key line, generated on first use. The commands take the store through their options as they take the inventory, and a mock is generated for the tests.

### 3. The host key is read on a connection that sends no credential

The fetching connection of `add-habapa-deploy` becomes a probe. Its host-key callback records the presented key and returns an error, which ends the handshake. Nothing after the key exchange is sent: no private key and no password. The rest is unchanged: the fingerprint is shown, stored on confirmation, and the server is dialed again against the pinned key.

The probe is used for every server without a pinned key, with or without `--key`. For `--key` this changes the order: the fingerprint is asked first, and a refused key is reported after it with the confirmed key staying pinned.

Rationale: the password must not be typed before the fingerprint is confirmed, and a fresh server has no key that could authenticate a fetching connection. One probe for every connection is simpler than a second path for the password case.

Alternative considered: keeping the authenticating fetch when a key exists and probing only when the password is needed. Rejected: it makes two ways to read a host key, and the difference is invisible to the user.

Alternative considered: authenticating with the password on the fetching connection and asking for the fingerprint afterwards. Rejected: it sends the password to a server whose key was not confirmed.

Alternative considered: asking for the fingerprint inside the callback, on one connection. Rejected: the handshake is bounded by the connect timeout, which would end the connection while the user thinks, and a refused fingerprint would be reported from inside the handshake.

On trust: before this change the fingerprint was asked after the key authenticated. That step proved nothing about the server, because a server that presents its own key can also accept any key. The confirmed fingerprint was and is the only anchor, as on a first connection with OpenSSH.

### 4. The key is tried first and the password second, on one verified connection

The verified dial takes a list of authentication methods instead of one signer:

```
[ public key ]                                   the usual connection
[ public key, password, keyboard-interactive ]   when the bootstrap is enabled
```

The library tries them in order and skips a method the server does not allow. So the user is asked for a password only when the server refused the key and allows a password login. The host key was verified before any of this.

A password source belongs to one connection. The first method that asks reads the password through the prompt. A second method that asks gets an error, so the password is sent once per connection at most: when the `password` method failed, the same password fails through `keyboard-interactive` as well. A prompt that the user canceled is remembered, so the next method fails at once instead of asking again.

A failed dial is told apart without parsing error texts:

- The public-key method is built from a callback, which records that the key was offered.
- The password source records whether it was asked.
- A canceled prompt is a sentinel error that survives the handshake.

| Key offered | Password asked | Handshake failed with | Reported as |
|---|---|---|---|
| no | no | anything | a connection failure, as today |
| yes | no | anything | the server accepts neither the key nor a password login |
| yes | yes | the cancel error | canceled, with no retry |
| yes | yes | anything else | the password was refused, next attempt |

The report that a server accepts neither the key nor a password login names the way out: choose the public key in the provider's panel, which `habapm key show` prints, or use a user that may log in with a password.

Each attempt is a new connection, so a refused password is asked again at most three times in total. A new connection verifies the host key again, which costs nothing.

When the password authenticated, `habapm` installs the key on that connection, closes it and dials again with the key alone. The deployment runs on that connection. A dial with the key alone cannot ask for a password, so a key that is still refused is reported with its possible causes (decision 6).

Rationale: one connection verifies the host key once per attempt, and the password appears only when it is needed. A user whose key is on the server never sees a password question.

Alternative considered: a separate password connection after the key connection failed. Rejected: it doubles the connections in the common case of a key the server does not have yet, and gains nothing, since the library already falls through the methods.

Alternative considered: retrying the password on the same connection. Rejected: the library does not try a refused method again, and working around it means driving the authentication by hand.

### 5. Only `agent deploy` bootstraps

`sshx.Options` gets an optional bootstrap setting: the password prompt, the public key line to install and a writer for short notices. `Connect` falls back to the password only when it is set.

`agent deploy` enables it when the deployment uses `habapm`'s own key and there is a terminal to ask in. The other agent commands open their session without it: a server that refuses the key is reported with a hint to deploy again.

An entry tells `habapm`'s own key from the user's by its path, compared with the key store's. No field is added to the server list, so lists written before this change load unchanged. A missing file is generated when it is `habapm`'s own, and is an error when the user chose it, as today.

Rationale: `agent exec` and `agent status` must not change a server. The path comparison needs no new field and no migration.

Alternative considered: a field in the entry that marks `habapm`'s key. Rejected: an older `habapm` would read entries whose key path it does not account for, and the path already says which key it is.

### 6. The key is installed as the SSH user

The installation is one command on the password-authenticated connection. It is the only command that runs as the SSH user without `sudo`: `~/.ssh/authorized_keys` has to belong to that user, and `sudo` may need a password on that server.

The key line is passed as an argument and never put into the script text:

```
sh -c <script> sh <key line>

set -eu
umask 077
mkdir -p "$HOME/.ssh"
file="$HOME/.ssh/authorized_keys"
touch "$file"
grep -qxF -- "$1" "$file" || printf '%s\n' "$1" >> "$file"
```

- `$HOME` is set by `sshd` to the user's home directory, the same directory it resolves `~/.ssh/authorized_keys` against.
- `umask 077` makes a new `.ssh` directory `0700` and a new file `0600`. Files that exist keep their mode: tightening the mode of a file the user already had is not this change's business, and `sshd` refuses only files that others may write.
- `grep -qxF` matches the whole line, so running the installation again adds nothing.
- Every argument is quoted by the function every other command uses.

The connection is closed afterwards, and the key has to authenticate on a new one. When it does not, the error names the key file and the causes: `PubkeyAuthentication no`, an `AuthorizedKeysFile` elsewhere, a home directory or `.ssh` directory that others may write, which `StrictModes` refuses, and `PermitRootLogin no`.

Notices go to the error stream: one line before the password is asked, saying that the server does not accept the key, and one line when the key is installed.

Rationale: success is reported only after `habapm` connected again with the key. Installing first and deploying on the password connection would leave an agent that `habapm` cannot reach afterwards when the key is not accepted.

Alternative considered: uploading the file as root and changing its owner. Rejected: it needs `sudo` at the one moment it may not be available, and the ownership of an existing file is easy to get wrong.

### 7. The password is read from the terminal

A `PasswordPrompt` interface sits next to the fingerprint prompt. The terminal implementation prints `Password for <user>@<host>: ` to the error stream, reads the answer with echo turned off and prints a newline. An ended input or a failed read is a canceled prompt.

There is no option for the password and no environment variable. The password lives in one string for the time of one attempt. While it is asked, the interrupt key keeps its default effect, as it does for the fingerprint: the command ends at once and nothing is installed.

Without a terminal the bootstrap is not enabled. The refused key is then reported with a hint to run the command in a terminal to install the key with the server's password, as an unpinned server is reported today.

### 8. Package layout

```
internal/domain/
  keypair.go                         KeyStore interface (new)
internal/infrastructure/keypair/
  keypair.go                         generates and keeps habapm's key pair (new)
internal/infrastructure/sshx/
  connect.go                         the probe, the method list and the bootstrap (changed)
  bootstrap.go                       the password source and the installation command (new)
  run.go                             a command run as the SSH user (changed)
  sshxtest/server.go                 password and keyboard-interactive authentication (changed)
internal/application/cli/
  root.go                            the key store in Options; the key command group (changed)
  key.go                             habapm key show (new)
  agent.go                           optional --key; enables the bootstrap for deploy (changed)
tests/e2e/
  e2e_test.go                        several answers in the terminal helper; server states (changed)
  bootstrap_test.go                  the password flow (new)
.mockery.yml                         KeyStore added
README.md, AGENTS.md, openspec/changes/roadmap.md
```

### 9. Tests

Unit tests:

- The in-process SSH server learns to authenticate a password. Options set the `password` method, the `keyboard-interactive` method (one question, no echo) or both, for one user.
- The probe: a server records that the client attempted no authentication, the fingerprint is asked, and a server that presents no key fails without a question.
- The methods in order: a server that has the key signs in and the password prompt is not called; a server with the password alone asks; a server offering only keyboard-interactive asks; a server offering both receives the password once; a refused password is asked again, three times in total, and then reported; a server offering neither is reported without a question; a canceled prompt stops at once and is not asked again; with no bootstrap a refused key is reported without a question.
- The installation command, run for real with `HOME` set to a temporary directory, so that it writes there and never into the developer's own `~/.ssh`: the file and its mode, no second line when it runs again, a key line that needs quoting. A recording handler checks that the command carries no `sudo` prefix.
- The connection after the installation offers the key only, and a server that still refuses it produces the error that names the causes.
- The key store: generates on first use and reuses the file, mode `0600`, never replaces a file it cannot read, and the public key belongs to the private key.
- The commands: `key show` prints the line and keeps standard output to it; `agent deploy` without `--key` records the key store's path and enables the bootstrap, with `--key` it does not; a known server deployed with `habapm`'s key bootstraps and one deployed with the user's key does not; without a terminal no bootstrap is passed.

End-to-end tests. The entry point stays as it is. A helper switches the running server to the password state through `docker compose exec`: it sets the password of `root`, removes the authorized key, sets `PermitRootLogin yes` and restarts `ssh`. Another helper restores the key state, and a test that used the password state restores it when it ends.

The terminal helper answers several questions: it takes pairs of a marker and an answer and types each answer when its marker appears, first `[y/N]`, then `Password:`.

The tests live in `tests/e2e/bootstrap_test.go`:

1. `TestDeploy_WhenServerHasOnlyAPassword_ThenKeyIsInstalledAndAgentWorks`. The server is in the password state and the list is empty. `agent deploy <name> --addr <addr> --user root` runs in a pseudo-terminal and answers the fingerprint, then types the password. `habapm` exits with status 0 and prints `OK`. The key file exists under the configuration directory of the run with mode `0600`, and the entry's key path is that file. On the server, `/root/.ssh/authorized_keys` is owned by `root` with mode `0600` and holds the output of `habapm key show` exactly once. The terminal output does not contain the password. A second deployment without a terminal asks nothing.
2. `TestDeploy_WhenPublicKeyWasChosenInAdvance_ThenNoPasswordIsAsked`. The server is in the key state, with the output of `habapm key show` as the authorized key of `root`, as a provider's panel installs it. A deployment without `--key` in a pseudo-terminal that answers the fingerprint only succeeds, and no password is asked.
3. `TestDeploy_WhenPasswordIsWrongOnce_ThenItIsAskedAgain`. A wrong password, then the right one. The deployment succeeds.
4. `TestDeploy_WhenPasswordIsWrongThreeTimes_ThenNothingIsInstalled`. Three wrong answers. `habapm` exits with a non-zero status, reports that the password was not accepted, and `/root/.ssh/authorized_keys` does not exist.

Rationale: states of one stack instead of a second container. The stack is started once, and each test brings the server to the state it needs, as the tests of `add-habapa-deploy` do.

## Risks / Trade-offs

- [The password goes to a server that was verified by a fingerprint the user confirmed] → That is the trust of a first connection with OpenSSH. Nothing is sent before the confirmation, the password is not echoed and is stored nowhere.
- [Three refused passwords can trip a blocker such as fail2ban] → At most three attempts and one password per connection. The key is tried first, so a server that has it never sees a password attempt.
- [A keyboard-interactive login asks for something else, such as a second factor] → The password answers every question. Such a server fails as a refused password and is reported. Not supported.
- [A unit test runs the real installation command] → The tests set `HOME` to a temporary directory, and a recording handler covers the flow. The end-to-end tests are the real check.
- [The server keeps the key but still refuses it] → The connection with the key alone fails, and the error names the key file and the causes from decision 6.
- [With `--key`, the fingerprint is asked before a refused key is reported] → The confirmed key stays pinned, so a retry with the right key asks nothing.
- [Password login stays enabled on the server] → Left to a later agent operation, because disabling it can lock the user out.
- [The key file is lost] → `habapm` generates a new pair and bootstraps every server again with its password. The notice on generation says when that happened. The file is never replaced silently.
- [Windows does not enforce mode bits] → The same as for the server list: the configuration directory is readable by the user alone by default.

## Migration Plan

The server list does not change. An older `habapm` connects to the servers this change deployed, because the key file is an ordinary OpenSSH private key at the stored path. Rolling back leaves the public key in the authorized keys of the servers, where it does no harm.

## Open Questions

- None.
