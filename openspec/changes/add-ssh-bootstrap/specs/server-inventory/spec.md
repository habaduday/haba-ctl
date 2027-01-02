# Spec Delta

## MODIFIED Requirements

### Requirement: habapm keeps a list of servers

Each entry in the server list SHALL have a name that is unique in the list and SHALL record the address, the SSH port, the SSH user and the path of the SSH private key. The key is either one the user chose or `habapm`'s own key; an entry records the path of `habapm`'s own key when the user chose no key.

#### Scenario: Empty list
- **WHEN** no server has been added yet
- **THEN** the list of servers is empty

#### Scenario: Server added
- **WHEN** a server is added with a name, address, port, user and key path
- **THEN** that server appears in the list with exactly those values

#### Scenario: Server added with habapm's own key
- **WHEN** a server is added with a name, address, port and user but no key path
- **THEN** that server appears in the list with the path of `habapm`'s own key as its key path

#### Scenario: Duplicate name rejected
- **WHEN** a server is added with a name that already exists in the list
- **THEN** `habapm` reports an error and the existing entry is unchanged
