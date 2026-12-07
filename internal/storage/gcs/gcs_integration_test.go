//go:build integration

package gcs

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"testing"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

func TestGCSBackend_StoreRetrieveListDelete_AgainstFakeGCS(t *testing.T) {
	ctx := context.Background()

	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "fsouza/fake-gcs-server:latest",
			Cmd:          []string{"-scheme", "http", "-port", "4443"},
			ExposedPorts: []string{"4443/tcp"},
			WaitingFor:   wait.ForListeningPort("4443/tcp"),
		},
		Started: true,
	})
	if err != nil {
		t.Fatalf("start fake-gcs-server container: %v", err)
	}
	defer container.Terminate(ctx)

	host, err := container.Host(ctx)
	if err != nil {
		t.Fatalf("container host: %v", err)
	}
	port, err := container.MappedPort(ctx, "4443/tcp")
	if err != nil {
		t.Fatalf("mapped port: %v", err)
	}
	t.Setenv("STORAGE_EMULATOR_HOST", fmt.Sprintf("http://%s:%s", host, port.Port()))

	backend, err := New(ctx, "dbtote-test-bucket", "dbtote/")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := backend.bucket.Create(ctx, "test-project", nil); err != nil {
		t.Fatalf("create bucket: %v", err)
	}

	const name = "target_full_2026-09-22T02-00-00Z.sql.gz"
	if err := backend.Store(ctx, name, bytes.NewBufferString("dump contents")); err != nil {
		t.Fatalf("Store: %v", err)
	}
	r, err := backend.Retrieve(ctx, name)
	if err != nil {
		t.Fatalf("Retrieve: %v", err)
	}
	got, _ := io.ReadAll(r)
	r.Close()
	if string(got) != "dump contents" {
		t.Errorf("got %q, want %q", got, "dump contents")
	}
	metas, err := backend.List(ctx, "")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(metas) != 1 || metas[0].Name != name {
		t.Errorf("unexpected List result: %+v", metas)
	}
	if err := backend.Delete(ctx, name); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := backend.Retrieve(ctx, name); err == nil {
		t.Error("expected Retrieve to fail after Delete")
	}
}
