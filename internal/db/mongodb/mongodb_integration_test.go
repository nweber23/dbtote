//go:build integration

package mongodb

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	tcmongodb "github.com/testcontainers/testcontainers-go/modules/mongodb"

	"github.com/nweber23/dbtote/internal/driver"
)

func TestMongoBackupRestoreRoundTrip_RealServer(t *testing.T) {
	ctx := context.Background()

	container, err := tcmongodb.Run(ctx, "mongo:7")
	if err != nil {
		t.Fatalf("start mongo container: %v", err)
	}
	defer container.Terminate(ctx)

	uri, err := container.ConnectionString(ctx)
	if err != nil {
		t.Fatalf("connection string: %v", err)
	}

	seedClient, err := mongo.Connect(ctx, options.Client().ApplyURI(uri))
	if err != nil {
		t.Fatalf("seed connect: %v", err)
	}
	defer seedClient.Disconnect(ctx)
	coll := seedClient.Database("dbtote_it").Collection("widgets")
	if _, err := coll.InsertMany(ctx, []any{
		bson.D{{Key: "name", Value: "a"}},
		bson.D{{Key: "name", Value: "b"}},
		bson.D{{Key: "name", Value: "c"}},
	}); err != nil {
		t.Fatalf("seed rows: %v", err)
	}

	cfg := driver.ConnectionConfig{Database: "dbtote_it", Extra: map[string]string{"uri": uri}}

	_, backuper, _ := New(cfg)
	var dump bytes.Buffer
	if _, err := backuper.Backup(ctx, driver.BackupOptions{Database: cfg.Database, Output: &dump}); err != nil {
		t.Fatalf("Backup: %v", err)
	}
	if dump.Len() == 0 {
		t.Fatal("expected a non-empty archive")
	}

	if err := coll.Drop(ctx); err != nil {
		t.Fatalf("drop collection to simulate loss: %v", err)
	}

	_, _, restorer := New(cfg)
	if err := restorer.Restore(ctx, driver.RestoreOptions{Database: cfg.Database, Input: bytes.NewReader(dump.Bytes())}); err != nil {
		t.Fatalf("Restore: %v", err)
	}

	count, err := coll.CountDocuments(ctx, bson.D{})
	if err != nil {
		t.Fatalf("count documents: %v", err)
	}
	if count != 3 {
		t.Errorf("count = %d, want 3", count)
	}
}

func TestMongoOplogIncrementalAndPointInTime_RealServer(t *testing.T) {
	ctx := context.Background()
	container, err := tcmongodb.Run(ctx, "mongo:7", tcmongodb.WithReplicaSet("rs0"))
	if err != nil {
		t.Fatalf("start mongo replica set: %v", err)
	}
	defer container.Terminate(ctx)
	uri, err := container.ConnectionString(ctx)
	if err != nil {
		t.Fatalf("connection string: %v", err)
	}

	// The replica set advertises its in-container address; talk to the mapped port directly.
	uri += "&directConnection=true"
	cfg := driver.ConnectionConfig{Database: "dbtote_inc", Extra: map[string]string{"uri": uri}}
	conn, backuper, restorer := New(cfg)
	if err := conn.Connect(ctx, cfg); err != nil {
		t.Fatalf("Connect: %v", err)
	}
	defer conn.Close()
	e := backuper.(*Engine)
	coll := e.client.Database("dbtote_inc").Collection("items")

	insert := func(name string) any {
		t.Helper()
		res, err := coll.InsertOne(ctx, bson.D{{Key: "name", Value: name}})
		if err != nil {
			t.Fatalf("insert %s: %v", name, err)
		}
		return res.InsertedID
	}
	idA, idB := insert("a"), insert("b")

	head, err := e.oplogEnd(ctx, true)
	if err != nil {
		t.Fatalf("oplogEnd: %v", err)
	}
	basis := formatTS(head) // what a full backup taken now would record

	idC := insert("c")
	insert("d")
	coll.UpdateOne(ctx, bson.D{{Key: "_id", Value: idA}}, bson.D{{Key: "$set", Value: bson.D{{Key: "name", Value: "a2"}}}})
	coll.DeleteOne(ctx, bson.D{{Key: "_id", Value: idB}})
	var inc1, inc2 bytes.Buffer
	r1, err := backuper.Backup(ctx, driver.BackupOptions{Database: "dbtote_inc", Output: &inc1, Type: "incremental", Since: basis})
	if err != nil || r1.Basis == "" || r1.Basis == basis {
		t.Fatalf("incremental 1: basis=%q err=%v", r1.Basis, err)
	}

	insert("e")
	time.Sleep(2 * time.Second)
	pit := time.Now().UTC()
	time.Sleep(2 * time.Second)
	insert("f")
	if _, err := backuper.Backup(ctx, driver.BackupOptions{Database: "dbtote_inc", Output: &inc2, Type: "incremental", Since: r1.Basis}); err != nil {
		t.Fatalf("incremental 2: %v", err)
	}

	names := func() string {
		t.Helper()
		cur, err := coll.Find(ctx, bson.D{}, options.Find().SetSort(bson.D{{Key: "name", Value: 1}}))
		if err != nil {
			t.Fatal(err)
		}
		var docs []struct{ Name string }
		if err := cur.All(ctx, &docs); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, d := range docs {
			out = append(out, d.Name)
		}
		return strings.Join(out, ",")
	}
	// The restored "full backup": a and b as they were, plus c, which an overlapping
	// write during the dump would have left in both the dump and the oplog slice.
	reset := func() {
		t.Helper()
		if err := coll.Drop(ctx); err != nil {
			t.Fatal(err)
		}
		coll.InsertMany(ctx, []any{bson.D{{Key: "_id", Value: idA}, {Key: "name", Value: "a"}}, bson.D{{Key: "_id", Value: idB}, {Key: "name", Value: "b"}}, bson.D{{Key: "_id", Value: idC}, {Key: "name", Value: "c"}}})
	}
	applier := restorer.(driver.IncrementalApplier)
	apply := func(until time.Time) {
		t.Helper()
		for _, inc := range []*bytes.Buffer{&inc1, &inc2} {
			if err := applier.ApplyIncrement(ctx, driver.ApplyOptions{Database: "dbtote_inc", Input: bytes.NewReader(inc.Bytes()), Until: until}); err != nil {
				t.Fatalf("ApplyIncrement: %v", err)
			}
		}
	}

	reset()
	apply(time.Time{})
	if got := names(); got != "a2,c,d,e,f" { // replaying the insert of c over the pre-seeded c is a tolerated duplicate
		t.Errorf("full chain: %q", got)
	}
	reset()
	apply(pit)
	if got := names(); got != "a2,c,d,e" {
		t.Errorf("point in time: %q (f came after it)", got)
	}
}
