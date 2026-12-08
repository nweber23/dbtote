# Security Policy

## Supported versions

Security fixes go into the latest release of the current major version (1.x). Please upgrade before reporting a problem you found in an older release.

## Reporting a vulnerability

Please do not open a public issue or pull request for a security problem.

Report it privately through GitHub: open the repository's **Security** tab and choose **Report a vulnerability** (private vulnerability reporting). Include:

- the affected version and how you installed it,
- the steps or a minimal configuration that reproduces the problem,
- what an attacker could achieve.

You can expect an acknowledgement within 7 days and a status update within 30 days. Once a fix is released, the report is disclosed in the release notes and you are credited unless you prefer not to be.

## Scope

dbtote handles database credentials and backups, so these areas matter most:

- credential handling (config file, OS keyring, `MYSQL_PWD`-style environment passing to child processes),
- encryption of backups with age, and key handling,
- storage backend access (S3, GCS, Azure Blob) and the permissions they need,
- restore paths that execute SQL or replay logs (binlog, oplog).

Problems in a database server, a cloud provider or a third-party dependency belong with their maintainers; tell us as well if dbtote's use of them makes it worse.

## Using dbtote safely

- Give the backup user the least privilege it needs; incremental MySQL backups need RELOAD and REPLICATION SLAVE, plain dumps do not.
- Encrypt backups that leave your machine, and keep the age identity separate from the backups.
- Keep secrets out of the config file; use the OS keyring or environment variables.
- Verify release downloads: archives are signed with cosign (keyless) and published with checksums.

## Contributor guidelines

Internal rules for working on security-sensitive changes are in [docs/SECURITY.md](docs/SECURITY.md).
