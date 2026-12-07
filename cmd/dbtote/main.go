package main

import (
	"os"

	"github.com/nweber23/dbtote/internal/cli"

	_ "github.com/nweber23/dbtote/internal/db/mongodb"
	_ "github.com/nweber23/dbtote/internal/db/mysql"
	_ "github.com/nweber23/dbtote/internal/db/postgres"
	_ "github.com/nweber23/dbtote/internal/db/sqlite"
	_ "github.com/nweber23/dbtote/internal/storage/azure"
	_ "github.com/nweber23/dbtote/internal/storage/gcs"
	_ "github.com/nweber23/dbtote/internal/storage/local"
	_ "github.com/nweber23/dbtote/internal/storage/s3"
)

func main() {
	os.Exit(cli.Execute())
}
