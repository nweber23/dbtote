# FAQ

**Why is my incremental backup refused?** The previous backup has no recorded basis (it was not a native dump), or the binary logs or oplog no longer reach back that far. Take a new full backup.

**Does Postgres support incremental backups?** Yes, with `dump: native` and `wal: logical` on the target and `wal_level=logical` on the server. They are built from logical decoding, so they replay into a running database; see the README for the requirements.

**The Docker image cannot replay MySQL 8 binlogs.** Its MariaDB client cannot read them; use a host with MySQL's own clients for incremental restores.

**Where do the credentials go?** Use the OS keyring or environment variables, not the config file.
