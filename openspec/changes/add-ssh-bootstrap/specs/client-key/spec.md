# Spec Delta

## Purpose

Defines the SSH key pair that `habapm` generates and keeps for all of its servers, so that one public key can be installed on every server and chosen in a provider's panel before a server exists.

## ADDED Requirements

### Requirement: habapm keeps one key pair

`habapm` SHALL keep one SSH key pair and use it for every server that is deployed without a key of the user's own. It SHALL generate the pair the first time it is needed and reuse it afterwards. It SHALL keep the private key in a file named `id_ed25519` in the directory of the server list, readable and writable by the current user only. `habapm` SHALL NOT replace an existing key file.

#### Scenario: Key pair does not exist yet
- **WHEN** `habapm` needs its key pair and the key file does not exist
- **THEN** it generates a key pair, writes the private key to the key file and uses that pair

#### Scenario: Key pair exists
- **WHEN** `habapm` needs its key pair and the key file exists
- **THEN** it uses the existing pair and leaves the file unchanged

#### Scenario: Key file permissions
- **WHEN** `habapm` writes the key file
- **THEN** the file's permissions allow only the current user to read and write it

#### Scenario: Key file cannot be read as a private key
- **WHEN** the key file exists but cannot be read as a private key
- **THEN** `habapm` reports an error naming the key file, makes no connection and leaves the file as it is

#### Scenario: Same key on every server
- **WHEN** several servers are deployed without a key of the user's own
- **THEN** their entries record the same key file

#### Scenario: Private key is never shown
- **WHEN** `habapm` prints its public key, lists the servers or reports an error about its key
- **THEN** the private key is not part of the output

### Requirement: Public key can be shown

`habapm` SHALL provide the command `habapm key show`. It SHALL print the public key of its key pair to standard output as one line that a server or a provider's panel accepts as an authorized key. When the key pair does not exist yet, the command SHALL generate it first.

#### Scenario: Key pair exists
- **WHEN** the user runs `habapm key show` and the key pair exists
- **THEN** `habapm` prints the public key as one line and generates no new key

#### Scenario: Key pair does not exist yet
- **WHEN** the user runs `habapm key show` and the key pair does not exist yet
- **THEN** `habapm` generates the pair and prints its public key

#### Scenario: Shown key is the key habapm authenticates with
- **WHEN** the printed public key is installed on a server as an authorized key
- **THEN** a deployment to that server without a key of the user's own authenticates with the key pair and asks for no password

#### Scenario: Private key is not shown
- **WHEN** `habapm key show` prints the public key
- **THEN** only the public key goes to standard output
