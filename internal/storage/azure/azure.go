package azure

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Azure/azure-sdk-for-go/sdk/azidentity"
	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"

	"github.com/nweber23/dbtote/internal/storage"
)

func init() {
	storage.Register("azure", func(cfg map[string]string) (storage.Backend, error) {
		return New(cfg["account"], cfg["container"], cfg["prefix"])
	})
}

// Backend stores backups as blobs in an Azure Blob Storage container.
// If AZURE_STORAGE_CONNECTION_STRING is set it is used (this is how the
// Azurite emulator is reached); otherwise the standard Azure credential
// chain authenticates against https://<account>.blob.core.windows.net.
type Backend struct {
	client    *azblob.Client
	container string
	prefix    string
}

func New(account, container, prefix string) (*Backend, error) {
	if container == "" {
		return nil, fmt.Errorf("azure: config missing required %q", "container")
	}
	var (
		client *azblob.Client
		err    error
	)
	if cs := os.Getenv("AZURE_STORAGE_CONNECTION_STRING"); cs != "" {
		client, err = azblob.NewClientFromConnectionString(cs, nil)
	} else {
		if account == "" {
			return nil, fmt.Errorf("azure: config missing required %q", "account")
		}
		var cred *azidentity.DefaultAzureCredential
		if cred, err = azidentity.NewDefaultAzureCredential(nil); err == nil {
			client, err = azblob.NewClient(fmt.Sprintf("https://%s.blob.core.windows.net/", account), cred, nil)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("azure: create client: %w", err)
	}
	return &Backend{client: client, container: container, prefix: prefix}, nil
}

func (b *Backend) key(name string) string {
	if b.prefix == "" {
		return name
	}
	return strings.TrimSuffix(b.prefix, "/") + "/" + name
}

func (b *Backend) Store(ctx context.Context, name string, r io.Reader) error {
	if _, err := b.client.UploadStream(ctx, b.container, b.key(name), r, nil); err != nil {
		return fmt.Errorf("azure: upload %q: %w", name, err)
	}
	return nil
}

func (b *Backend) Retrieve(ctx context.Context, name string) (io.ReadCloser, error) {
	resp, err := b.client.DownloadStream(ctx, b.container, b.key(name), nil)
	if err != nil {
		return nil, fmt.Errorf("azure: get %q: %w", name, err)
	}
	return resp.Body, nil
}

func (b *Backend) List(ctx context.Context, prefix string) ([]storage.BackupMeta, error) {
	full := b.key(prefix)
	pager := b.client.NewListBlobsFlatPager(b.container, &azblob.ListBlobsFlatOptions{Prefix: &full})
	var metas []storage.BackupMeta
	for pager.More() {
		page, err := pager.NextPage(ctx)
		if err != nil {
			return nil, fmt.Errorf("azure: list: %w", err)
		}
		for _, item := range page.Segment.BlobItems {
			if item.Name == nil {
				continue
			}
			meta := storage.BackupMeta{Name: strings.TrimPrefix(strings.TrimPrefix(*item.Name, b.prefix), "/")}
			if item.Properties != nil {
				if item.Properties.ContentLength != nil {
					meta.Size = *item.Properties.ContentLength
				}
				if item.Properties.LastModified != nil {
					meta.Timestamp = *item.Properties.LastModified
				}
			}
			metas = append(metas, meta)
		}
	}
	return metas, nil
}

func (b *Backend) Delete(ctx context.Context, name string) error {
	if _, err := b.client.DeleteBlob(ctx, b.container, b.key(name), nil); err != nil {
		return fmt.Errorf("azure: delete %q: %w", name, err)
	}
	return nil
}
