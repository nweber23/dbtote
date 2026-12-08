# Backup types and point-in-time restore

| Engine | Full | Incremental / differential | Needs |
| --- | --- | --- | --- |
| MySQL | yes | yes (binlog) | `dump: native`, binary logging, RELOAD and REPLICATION SLAVE, MySQL's `mysqlbinlog` and `mysql` clients |
| MongoDB | yes | yes (oplog) | a replica set |
| PostgreSQL | yes | incremental (logical decoding) | `dump: native`, `wal: logical`, `wal_level=logical`, REPLICATION, primary keys |
| SQLite | yes | no | |

Choose with `dbtote backup --type full|incremental|differential`. Restore a chain up to a moment with `dbtote restore --point-in-time <timestamp>`. Restore one table or collection with `--table`.

Native dumps (`dump: native`) work without `mysqldump` or `pg_dump`. Unsupported objects such as Postgres partitions are refused with an error rather than skipped silently.
