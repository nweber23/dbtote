# dbtote

[![CI](https://github.com/nweber23/dbtote/actions/workflows/ci.yml/badge.svg)](https://github.com/nweber23/dbtote/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/nweber23/dbtote)](https://github.com/nweber23/dbtote/releases/latest)
[![Go version](https://img.shields.io/github/go-mod/go-version/nweber23/dbtote)](go.mod)
[![License: MIT](https://img.shields.io/github/license/nweber23/dbtote)](LICENSE)
[![Docs](https://img.shields.io/badge/docs-website-blue)](https://nweber23.github.io/dbtote/)

A cross-platform CLI tool for backing up and restoring databases, with compression, encryption at rest, and pluggable storage backends.

Documentation site: <https://nweber23.github.io/dbtote/> (built from this README). Design notes: [`docs/SPEC.md`](docs/SPEC.md).

## Features

- Engines: MySQL, PostgreSQL, SQLite and MongoDB, with full backup and restore, plus selective table/collection restore.
- Incremental and differential backups with point-in-time restore (MySQL binlog, MongoDB oplog).
- Pure-Go dumps for MySQL and PostgreSQL (`dump: native`), so no `mysqldump` or `pg_dump` is needed.
- gzip compression and age encryption; credentials in the OS keyring.
- Storage: local disk, S3, Google Cloud Storage and Azure Blob, with retention policies.
- YAML config with targets, an interactive `config init`, `test-connection`, and `list` backed by a local SQLite index.
- Scheduling via crontab or systemd generation, or the built-in `daemon`; Slack notifications.
- Shell completion, man pages, signed release binaries and a Docker image.

## Install

Download a prebuilt binary from the [latest release](https://github.com/nweber23/dbtote/releases/latest), or pull the Docker image:

```bash
docker pull ghcr.io/nweber23/dbtote:latest
```

Or install with Go (builds from source, so `dbtote --version` won't show a real version — use a prebuilt binary or the Docker image above if you need that):

```bash
go install github.com/nweber23/dbtote/cmd/dbtote@latest
```

Or build from a local clone:

```bash
git clone https://github.com/nweber23/dbtote.git
cd dbtote
go build -o bin/dbtote ./cmd/dbtote
```

Requires the `mysqldump`/`mysql` client binaries on `PATH` for MySQL targets, `pg_dump`/`pg_restore` for PostgreSQL targets, and `mongodump`/`mongorestore` (from [MongoDB Database Tools](https://www.mongodb.com/try/download/database-tools)) for MongoDB targets. SQLite needs no external binary — it's backed up via SQLite's own `VACUUM INTO`, run through the pure-Go `modernc.org/sqlite` driver.

## Quick start

1. Store the database password once:

   ```bash
   dbtote secret set --target prod-mysql
   ```

2. Run a backup:

   ```bash
   dbtote backup --target prod-mysql --host db.internal --user backup_svc --database app_production --output /var/backups/dbtote
   ```

3. Encrypt backups at rest with [age](https://github.com/FiloSottile/age):

   ```bash
   age-keygen -o identity.txt   # prints the matching public key
   dbtote backup --target prod-mysql --host db.internal --user backup_svc --database app_production \
     --output /var/backups/dbtote --encrypt --recipient age1...
   ```

4. Restore:

   ```bash
   dbtote restore --target prod-mysql --from /var/backups/dbtote/prod-mysql_full_....sql.gz.age \
     --host db.internal --user backup_svc --database app_production --decrypt-key identity.txt --yes
   ```

## Config file

Instead of passing `--host`/`--user`/`--database`/etc. on every command, define targets once in a YAML config file. CLI flags always override the config for that run.

1. Write a starter config:

   ```bash
   dbtote config init
   ```

   Prompts for a local storage path (and, optionally, a first database target) and writes `$XDG_CONFIG_HOME/dbtote/config.yaml` (or `--config <path>`).

2. Add a target under `targets:`, e.g.:

   ```yaml
   targets:
     prod-mysql:
       engine: mysql
       host: db1.internal
       port: 3306
       user: backup_svc
       database: app_production
       storage: local-main
   ```

3. Validate the config — checks storage references, age recipient keys, cron expressions, and that every target's credential resolves (`password_env` or OS keyring), without connecting to any database:

   ```bash
   dbtote config validate
   ```

4. Check connectivity and credentials for a specific target:

   ```bash
   dbtote test-connection --target prod-mysql
   ```

5. List known backups:

   ```bash
   dbtote list
   dbtote list --target prod-mysql --since 24h
   dbtote list --json
   ```

With a config file in place, `dbtote backup --target prod-mysql` and `dbtote restore --target prod-mysql --from <file> --yes` resolve engine, host, port, user, database, storage, and encryption recipients from the target's config entry — pass any of `--host`/`--user`/`--database`/etc. explicitly to override just that field for one run.

### PostgreSQL

Postgres is supported the same way MySQL is — set `engine: postgres` on a target. Requires the `pg_dump` and `pg_restore` client binaries on `PATH`.

### SQLite and MongoDB

SQLite targets use `path:` instead of `host`/`port`/`user`/`database`, and need no credential — there's no `password_env` or keyring entry to set up:

```yaml
targets:
  local-sqlite:
    engine: sqlite
    path: /var/backups/app.db
    storage: local-main
```

MongoDB targets use `uri_env:` — the name of an environment variable holding the full connection URI (including auth), never the URI itself in the config file:

```yaml
targets:
  prod-mongo:
    engine: mongodb
    uri_env: MONGO_URI
    database: app_production
    storage: s3-main
```

```bash
dbtote backup --target local-sqlite
MONGO_URI=mongodb://user:pass@mongo.internal:27017 dbtote backup --target prod-mongo
```

## S3 storage, retention, and notifications

Add an S3 (or S3-compatible) backend under `storage:` — credentials resolve via the standard AWS chain (env vars, shared config, instance/workload identity), never a dbtote-specific setting:

```yaml
storage:
  s3-main:
    type: s3
    bucket: prod-dbtote-backups
    region: us-east-1
    prefix: dbtote/
```

Set a retention policy under `defaults:` (applies to every target) and/or per-target — `keep_last` and `keep_days` are a union, a backup survives if it satisfies either:

```yaml
defaults:
  retention:
    keep_last: 7
    keep_days: 30
```

See what a policy would delete without deleting anything, then enforce it:

```bash
dbtote retention preview --target prod-mysql
dbtote retention apply --target prod-mysql
```

Get a Slack message on backup success and/or failure — `webhook_url_env` names an env var holding the webhook URL, never the URL itself in the config file:

```yaml
notify:
  slack:
    webhook_url_env: SLACK_WEBHOOK_URL
    on: [success, failure]
```

`dbtote backup` sends notifications by default when `notify.slack` is configured; pass `--notify=false` to skip one run without touching the config.

## GCS and Azure Blob storage

```yaml
storage:
  gcs-main:
    type: gcs
    bucket: my-backups
    prefix: dbtote/
  azure-main:
    type: azure
    account: mystorageaccount
    container: backups
    prefix: dbtote/
```

GCS authenticates with Application Default Credentials; Azure with the standard Azure credential chain (or `AZURE_STORAGE_CONNECTION_STRING` if set). `restore --from <name>` fetches the named backup from the target's configured storage when no local file of that name exists.

## Native (pure-Go) dumps

By default MySQL and Postgres targets shell out to `mysqldump`/`mysql` and `pg_dump`/`pg_restore`. Set `dump: native` on a MySQL or Postgres target to dump and restore with Go drivers alone, so those client tools need not be installed:

```yaml
targets:
  prod-pg:
    engine: postgres
    dump: native
    ...
```

Native dumps are plain SQL (one consistent snapshot, one transaction on restore for Postgres), with table rows streamed in batches. `restore --table` works on them too. Backups made in the other mode are not interchangeable: restore a `pg_dump` custom-format backup with the default mode and a native one with `dump: native`.

| | MySQL native | Postgres native |
|---|---|---|
| Covered | tables, rows, views, triggers, stored procedures and functions | schemas, extensions, enum types, sequences and their values, tables (defaults, identity and generated columns, UNLOGGED), constraints, indexes, views, functions and procedures, triggers |
| Not covered | events, users/grants | ownership, grants, comments, row-level security, tablespaces |
| Refused with an error | | partitioned or inherited tables, materialized and foreign views, domains, composite and range types, aggregates |

Anything the native Postgres dump cannot represent makes the backup fail instead of producing an incomplete one; keep the default mode for those databases.

## Incremental backups and point-in-time restore

```bash
dbtote backup --target prod-mysql --type full           # the anchor; records the binlog / oplog position
dbtote backup --target prod-mysql --type incremental    # changes since the previous backup of any kind
dbtote backup --target prod-mysql --type differential   # changes since the last full backup
dbtote restore --target prod-mysql --point-in-time 2026-09-22T14:30:00Z --yes
```

`--point-in-time` (RFC3339) restores the newest full backup at or before that time, then replays the incremental backups after it (the newest differential, if there is one, replaces the incrementals before it) up to the requested time. It reads the chain from the local state index, so run it on the machine that took the backups. `schedules:` entries take `type: incremental` as well.

| Engine | Incremental basis | Needs |
|---|---|---|
| MySQL | binary log position | `dump: native` on the target (so the full backup records the position it is consistent with); binary logging on; the `RELOAD` and `REPLICATION SLAVE` privileges; MySQL's own `mysqlbinlog` and `mysql` clients on `PATH`. The MariaDB client that Debian ships as `default-mysql-client` (and so the Docker image) cannot read MySQL 8 binary logs. |
| MongoDB | oplog timestamp | a replica set (standalone servers have no oplog); changes in multi-document transactions are not captured |
| PostgreSQL | WAL position (logical decoding) | `dump: native` and `wal: logical` on the target; `wal_level=logical`; the `REPLICATION` privilege; a publication (dbtote creates `FOR ALL TABLES`, which needs a superuser, or create a publication named `dbtote` yourself); a primary key on every table that changes. Incremental only, no differentials. Only row changes are captured: a schema change or a sequence value needs a new full backup. The replication slot keeps WAL on the server until the next incremental backup advances it, so drop `dbtote_<database>` if you stop taking them. |
| SQLite | none | full backups only |

An incremental backup fails, rather than producing a gap, if the binary logs or oplog entries it needs have already been purged; take a new full backup then.

## Selective restore

```bash
dbtote restore --target prod-mysql --from <backup> --table users --table orders --yes
```

`--table` (repeatable) restores only those tables, or MongoDB collections, and leaves everything else in the database alone. It works for MySQL (filters the dump), Postgres (`pg_restore --table`), MongoDB (`--nsInclude`) and SQLite (copies the table in via `ATTACH`; indexes and triggers on that table are not carried over).

## Scheduling

Schedules live in the config file under `schedules:` (`id`, `target`, `cron`, and `type`: `full` (default), `incremental` or `differential`).

```bash
dbtote schedule crontab                 # print crontab lines
dbtote schedule systemd --dir ./units   # write dbtote-<id>.service / .timer files
dbtote daemon                           # run all schedules in-process until Ctrl-C / SIGTERM
```

Each scheduled run executes `dbtote backup --target <target>`. A run still going at its next tick is skipped. `schedule systemd` rejects cron expressions that restrict both day-of-month and day-of-week, because cron ORs them and systemd ANDs them.

## Shell completion

```bash
dbtote completion bash|zsh|fish|powershell
```

## Man pages

```bash
dbtote man --dir /usr/local/share/man/man1
```

## Releasing

Pushing a `v*` tag triggers `.github/workflows/release.yml`: it gates on the full CI suite, then runs `goreleaser` to cross-compile binaries for linux/darwin/windows (amd64 + arm64, minus windows/arm64), checksum them, and publish a GitHub Release with an auto-generated changelog. Every release artifact is signed keylessly with [`cosign`](https://github.com/sigstore/cosign) (Sigstore's OIDC-based flow — no signing key to manage), and a multi-arch Docker image is published to `ghcr.io/nweber23/dbtote`:

```bash
docker run --rm ghcr.io/nweber23/dbtote:latest backup --target prod-mysql --host db.internal --user backup_svc --database app_production --output /backups
```

Homebrew isn't set up yet — it needs a separate `nweber23/homebrew-dbtote` tap repository and a `HOMEBREW_TAP_GITHUB_TOKEN` secret, neither of which exist yet (link here once they do).

## Contributing

Contributions are welcome. Start with [CONTRIBUTING.md](CONTRIBUTING.md); security reports go through [SECURITY.md](SECURITY.md). Everyone taking part follows the [Code of Conduct](CODE_OF_CONDUCT.md).

## Development

```bash
make build   # compile ./cmd/dbtote
make test    # unit tests
make test-integration   # requires Docker; spins up real MySQL via testcontainers
make lint    # golangci-lint
```

An opt-in load test dumps and restores a large MySQL table and logs throughput and peak heap:

```bash
DBTOTE_LOAD_ROWS=1000000 go test -tags=integration ./internal/db/mysql -run NativeLoad -v
```

On a laptop with Docker, 1M rows (199 MB) dumped at about 120 MB/s with a 7 MB peak heap and restored at about 22k rows/s.