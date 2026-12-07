//go:build integration

package azure

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"testing"

	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

// Azurite's published, fixed development account; not a secret.
const azuriteKey = "Eby8vdM02xNOcqFlqUwJPLlmEtlCDXJ1OUzFT50uSRZ6IFsuFq2UVErCz4I6tq/K1SZFPTOtr/KBHBeksoGMGw=="

func TestAzureBackend_StoreRetrieveListDelete_AgainstAzurite(t *testing.T) {
	ctx := context.Background()

	container, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:        "mcr.microsoft.com/azure-storage/azurite:latest",
			Cmd:          []string{"azurite-blob", "--blobHost", "0.0.0.0", "--skipApiVersionCheck"},
			ExposedPorts: []string{"10000/tcp"},
			WaitingFor:   wait.ForListeningPort("10000/tcp"),
		},
		Started: true,
	})
	if err != nil {
		t.Fatalf("start azurite container: %v", err)
	}
	defer container.Terminate(ctx)

	host, err := container.Host(ctx)
	if err != nil {
		t.Fatalf("container host: %v", err)
	}
	port, err := container.MappedPort(ctx, "10000/tcp")
	if err != nil {
		t.Fatalf("mapped port: %v", err)
	}
	t.Setenv("AZURE_STORAGE_CONNECTION_STRING", fmt.Sprintf(
		"DefaultEndpointsProtocol=http;AccountName=devstoreaccount1;AccountKey=%s;BlobEndpoint=http://%s:%s/devstoreaccount1;",
		azuriteKey, host, port.Port()))

	backend, err := New("", "dbtote-test", "dbtote/")
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := backend.client.CreateContainer(ctx, backend.container, nil); err != nil {
		t.Fatalf("create container: %v", err)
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
