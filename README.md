# HABA-CTL

[![Go Version][go-version-badge]][go-version-link]
[![CI][ci-badge]][ci-link]
[![Code Coverage][codecov-badge]][codecov-link]

[go-version-badge]: https://img.shields.io/github/go-mod/go-version/habaduday/haba-ctl?label=Go&logo=go
[go-version-link]: https://go.dev/dl/
[ci-badge]: https://github.com/habaduday/haba-ctl/actions/workflows/ci.yml/badge.svg
[ci-link]: https://github.com/habaduday/haba-ctl/actions/workflows/ci.yml
[codecov-badge]: https://codecov.io/gh/habaduday/haba-ctl/graph/badge.svg
[codecov-link]: https://codecov.io/gh/habaduday/haba-ctl

The repository holds two programs:

- `habapa` is the process agent that runs on a server. It runs operations from its catalog as background jobs and answers an HTTP API on the loopback interface only.
- `habapm` is the process manager that runs on the user's machine. It installs the agent on a server over SSH and talks to the installed agent through the same SSH connection.

## Building

The usual targets build and test the whole repository:

```sh
make build
make test
```

Building `habapm` embeds the agent binaries for amd64 and arm64, so it has its own target:

```sh
make build-habapm
```

The plain `make build` and `make generate` do not build the agent for other architectures. Only `build-habapm` sets the environment variable that turns the embedded-binary generator on.

## Managing a server

`habapm` keeps a list of servers in the user's configuration directory. A server is added by deploying to it:

```sh
./bin/habapm agent deploy proxy-1 --addr 192.0.2.10 --user root
```

Without `--key` the deployment uses the key pair of `habapm` itself (see below); `--key` selects a private key of the user's own instead.

On the first connection `habapm` shows the server's host key fingerprint and asks for confirmation. The deployment installs the agent as a systemd service, generates an API token for it and checks that the agent works by running the `echo_ok` operation. Running the same command again upgrades the agent and keeps the token.

Every later command addresses the server by name; when only one server is configured, the name can be left out:

```sh
./bin/habapm agent exec echo_ok proxy-1
./bin/habapm agent status proxy-1
./bin/habapm server list
./bin/habapm server remove proxy-1
```

The connection flags `--addr` and `--user` are for a server that is not in the list yet; a server that is already configured is deployed with its stored settings.

When the agent version differs from the `habapm` version, the command fails; `--allow-version-mismatch` runs it anyway. After the server was rebuilt and its host key changed, forget the pinned key so the next connection asks for confirmation again:

```sh
./bin/habapm agent forget-key proxy-1
```

## The key pair of habapm

`habapm` keeps its own SSH key pair next to the server list and uses it for every server that is deployed without a key of the user's own. The private key is `id_ed25519` in the directory of the server list, readable by the user only; an existing file is never replaced. The command prints the public key for a provider's panel, so that the key can be chosen when a server is created:

```sh
./bin/habapm key show
```

## Deploying to a server that has only a password

A fresh server often comes with nothing but a root password. When `habapm agent deploy` runs without `--key` in a terminal and the server does not accept the key of `habapm` yet, it asks for the password of the SSH user, adds its public key to the authorized keys of that user and connects again with the key. The question comes after the fingerprint has been confirmed, so the password only goes to a server the user accepted. A refused password is asked again, three times at most. Only `agent deploy` asks for a password; the other commands report a key the server does not accept and point to `agent deploy`.

The password is read from the terminal with the echo turned off and is not kept: it is not a command-line option, `habapm` writes it nowhere, and it is used for nothing but that one authentication. Without a terminal nothing can be asked, so `habapm` reports the refused key and how to install it instead.

## End-to-end tests

The end-to-end tests run the real `habapm` against a fresh server in a Docker container. They need Docker and take minutes, so they live behind the `e2e` build tag and run through their own target:

```sh
make test-e2e
```

To try `habapm` against the test server by hand, start it without the tests:

```sh
docker compose -f tests/e2e/compose.yaml up -d --wait
```

The container runs `sshd` with a fresh set of host keys and accepts root login with the public key passed in the `E2E_SSH_PUBKEY` environment variable.

