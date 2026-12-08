# FAQ

**Why is my incremental backup refused?** The previous backup has no recorded basis (it was not a native dump), or the binary logs or oplog no longer reach back that far. Take a new full backup.

**Does Postgres support incremental backups?** No. dbtote dumps logically; WAL-based incrementals need physical backups and are not offered.

**The Docker image cannot replay MySQL 8 binlogs.** Its MariaDB client cannot read them; use a host with MySQL's own clients for incremental restores.

**Where do the credentials go?** Use the OS keyring or environment variables, not the config file.
