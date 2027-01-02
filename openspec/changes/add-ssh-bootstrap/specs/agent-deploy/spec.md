# Spec Delta

## MODIFIED Requirements

### Requirement: Deploy installs the agent on a server

The command `habapm agent deploy` SHALL install the agent on a server over SSH. When given a name that is not in the server list, it SHALL use the connection settings given on the command line, a key path being optional, and add the server to the list once its host key has been confirmed. Without a key path it SHALL use `habapm`'s own key. When given connection settings for a name that is already in the list, it SHALL report an error naming the stored settings and open no connection.

#### Scenario: Deploy to a new server
- **WHEN** `habapm agent deploy` is run with a name, address, user and key path that are not in the server list
- **THEN** the agent is installed on the server and, once its host key is confirmed, the server is added to the list

#### Scenario: Deploy to a new server without a key
- **WHEN** `habapm agent deploy` is run with a name, address and user that are not in the server list, and no key path
- **THEN** `habapm` uses its own key, installs it with the server's password when the server does not accept it yet, and installs the agent

#### Scenario: Deploy to a known server
- **WHEN** `habapm agent deploy` is run with the name of a server already in the list
- **THEN** the stored connection settings are used and the agent is installed or upgraded on that server

#### Scenario: First attempt fails before the host key is confirmed
- **WHEN** `habapm agent deploy` is run for a server that is not in the list and the deployment fails or is interrupted before the host key is confirmed
- **THEN** nothing is added to the server list

#### Scenario: Password not accepted
- **WHEN** the host key of a new server is confirmed but the server does not accept the password
- **THEN** `habapm` reports the failure, nothing is installed on the server, and the server stays in the list with its pinned key and no token

#### Scenario: Connection settings given for a known server
- **WHEN** `habapm agent deploy` is run with connection settings for the name of a server already in the list
- **THEN** `habapm` reports that the server is deployed with its stored settings and how to remove it, and opens no connection
