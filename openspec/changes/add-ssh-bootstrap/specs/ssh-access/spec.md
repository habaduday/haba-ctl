# Spec Delta

## MODIFIED Requirements

### Requirement: Connections use explicit settings

`habapm` SHALL connect with the address, port, user and private key stored for the server. The stored key is either one the user chose or `habapm`'s own key. `habapm` SHALL NOT use the user's SSH configuration file, the SSH agent or keys found automatically on the machine.

#### Scenario: Connect with stored settings
- **WHEN** `habapm` connects to a server
- **THEN** it connects to the stored address and port and authenticates as the stored user with the stored private key

#### Scenario: Key file missing
- **WHEN** the file of a private key chosen by the user does not exist
- **THEN** `habapm` reports an error naming the key file and makes no connection attempt

#### Scenario: habapm's own key is missing
- **WHEN** `habapm` connects to a server with its own key and the key file does not exist
- **THEN** it generates its key pair first and connects with the new key

### Requirement: Server identity is verified on every connection

`habapm` SHALL verify the server's host key on every connection. It SHALL compare the key presented by the server with the key pinned for that server, and SHALL send no credential to a server whose key is neither pinned nor confirmed.

#### Scenario: Pinned key matches
- **WHEN** the server presents the same key that is pinned for it
- **THEN** the connection continues

#### Scenario: Key has changed
- **WHEN** the server presents a key different from the one pinned for it
- **THEN** `habapm` refuses to connect, reports that the server's key has changed, and does not run any command on the server

#### Scenario: Server key not yet pinned
- **WHEN** `habapm` connects to a server for the first time
- **THEN** it shows the key's fingerprint and asks the user to confirm it before continuing

#### Scenario: No credential before the fingerprint is confirmed
- **WHEN** `habapm` reads the host key of a server without a pinned key
- **THEN** `habapm` ends that connection right after the key exchange and sends neither a private key nor a password to the server

#### Scenario: No host key is presented
- **WHEN** the connection that reads the host key fails before the server presents a key
- **THEN** `habapm` reports that failure, asks no fingerprint question and pins nothing

#### Scenario: The server does not accept the key before the fingerprint is asked
- **WHEN** the server does not accept the private key before `habapm` has asked for the fingerprint
- **THEN** `habapm` still asks for the fingerprint, stores the key as pinned when the user confirms it, and only then reports that the server does not accept the key

#### Scenario: User rejects the fingerprint
- **WHEN** the user does not confirm the shown fingerprint
- **THEN** `habapm` stops, pins nothing and runs no command on the server

#### Scenario: Fingerprint confirmed
- **WHEN** the user confirms the shown fingerprint
- **THEN** `habapm` stores the key as pinned for that server and continues

## ADDED Requirements

### Requirement: habapm uses the password once to install its key

When `habapm agent deploy` connects with `habapm`'s own key and the server does not accept it, `habapm` SHALL ask for the password of the SSH user, add its public key to the authorized keys of that user on the server and connect again with the key. The deployment SHALL continue on the connection made with the key only. No other command SHALL ask for a password.

#### Scenario: Key is not accepted
- **WHEN** `habapm agent deploy` connects with its own key and the server does not accept the key
- **THEN** `habapm` asks for the password of the SSH user

#### Scenario: Password accepted
- **WHEN** the server accepts the password
- **THEN** `habapm` adds its public key to the authorized keys of the SSH user on the server, closes that connection and connects again with the key

#### Scenario: Key is accepted after it was installed
- **WHEN** `habapm` connects again after adding its public key
- **THEN** the deployment continues on that connection, and `habapm` does not ask for a password again

#### Scenario: Key is still not accepted
- **WHEN** the server does not accept the key on the connection that follows the installation
- **THEN** `habapm` reports it, names possible causes, and the deployment does not continue

#### Scenario: Public key is already among the authorized keys
- **WHEN** the authorized keys of the SSH user already contain `habapm`'s public key
- **THEN** `habapm` leaves the file as it is

#### Scenario: Password refused
- **WHEN** the server does not accept the password
- **THEN** `habapm` asks again, three times at most, then reports that the server did not accept the password and adds nothing to the server

#### Scenario: Server allows no password login
- **WHEN** the server does not accept the key and offers no password authentication for the SSH user
- **THEN** `habapm` reports that the server accepts neither the key nor a password login, asks for no password and changes nothing on the server

#### Scenario: Password question canceled
- **WHEN** the user interrupts the password question or the input ends
- **THEN** `habapm` stops at once, asks nothing more and changes nothing on the server

#### Scenario: No terminal
- **WHEN** the server does not accept the key and `habapm` has no terminal to ask in
- **THEN** `habapm` reports that the server does not accept the key and how to install it, asks nothing and changes nothing on the server

#### Scenario: Key chosen by the user
- **WHEN** `habapm agent deploy` connects with a key chosen with `--key` and the server does not accept it
- **THEN** `habapm` reports that the server does not accept the key, asks for no password and changes nothing on the server

#### Scenario: Other commands
- **WHEN** a command other than `habapm agent deploy` connects to a server that does not accept the key
- **THEN** `habapm` reports that the server does not accept the key and asks for no password

### Requirement: The password is not kept

`habapm` SHALL read the password from the terminal without echoing it. It SHALL NOT take the password from the command line, SHALL NOT write it to any file, SHALL NOT include it in any output, and SHALL NOT use it for anything but the one authentication.

#### Scenario: Password is not echoed
- **WHEN** the user types the password
- **THEN** the typed characters do not appear on the terminal

#### Scenario: Password is not a command-line option
- **WHEN** `habapm agent deploy` is run with a `--password` option
- **THEN** `habapm` rejects the option as unknown and makes no connection

#### Scenario: Password is written nowhere
- **WHEN** a deployment that asked for the password has ended, with or without success
- **THEN** the password is in no file `habapm` wrote and in none of its output

#### Scenario: Password is not used for sudo
- **WHEN** `sudo` on the server asks for a password
- **THEN** `habapm` reports that root or passwordless `sudo` access is required, as before this change
