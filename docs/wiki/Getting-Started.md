# Getting started

1. Install a release binary or the Docker image (see the README, Install).
2. Run `dbtote config init`. It asks for a storage path and can add your first database target.
3. Check the connection: `dbtote test-connection --target <name>`.
4. Back up: `dbtote backup --target <name>`.
5. List backups: `dbtote list`.
6. Restore: `dbtote restore --target <name> --from <file> --yes`.

Encrypt with an age recipient and restore with the matching identity (`--decrypt-key`). Keep the identity apart from the backups.

Schedule runs with `dbtote schedule crontab`, `dbtote schedule systemd` or the built-in `dbtote daemon`.
