package gcs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	gcstorage "cloud.google.com/go/storage"
	"google.golang.org/api/iterator"

	"github.com/nweber23/dbtote/internal/storage"
)

func init() {
	storage.Register("gcs", func(cfg map[string]string) (storage.Backend, error) {
		return New(context.Background(), cfg["bucket"], cfg["prefix"])
	})
}

// Backend stores backups as objects in a Google Cloud Storage bucket.
// Credentials come from Application Default Credentials; set
// STORAGE_EMULATOR_HOST to point it at an emulator.
type Backend struct {
	bucket *gcstorage.BucketHandle
	prefix string
}

func New(ctx context.Context, bucket, prefix string) (*Backend, error) {
	if bucket == "" {
		return nil, fmt.Errorf("gcs: config missing required %q", "bucket")
	}
	client, err := gcstorage.NewClient(ctx, gcstorage.WithJSONReads())
	if err != nil {
		return nil, fmt.Errorf("gcs: create client: %w", err)
	}
	return &Backend{bucket: client.Bucket(bucket), prefix: prefix}, nil
}

func (b *Backend) key(name string) string {
	if b.prefix == "" {
		return name
	}
	return strings.TrimSuffix(b.prefix, "/") + "/" + name
}

func (b *Backend) Store(ctx context.Context, name string, r io.Reader) error {
	w := b.bucket.Object(b.key(name)).NewWriter(ctx)
	if _, err := io.Copy(w, r); err != nil {
		w.Close()
		return fmt.Errorf("gcs: upload %q: %w", name, err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("gcs: upload %q: %w", name, err)
	}
	return nil
}

func (b *Backend) Retrieve(ctx context.Context, name string) (io.ReadCloser, error) {
	r, err := b.bucket.Object(b.key(name)).NewReader(ctx)
	if err != nil {
		return nil, fmt.Errorf("gcs: get %q: %w", name, err)
	}
	return r, nil
}

func (b *Backend) List(ctx context.Context, prefix string) ([]storage.BackupMeta, error) {
	var metas []storage.BackupMeta
	it := b.bucket.Objects(ctx, &gcstorage.Query{Prefix: b.key(prefix)})
	for {
		attrs, err := it.Next()
		if errors.Is(err, iterator.Done) {
			return metas, nil
		}
		if err != nil {
			return nil, fmt.Errorf("gcs: list: %w", err)
		}
		name := strings.TrimPrefix(strings.TrimPrefix(attrs.Name, b.prefix), "/")
		metas = append(metas, storage.BackupMeta{Name: name, Size: attrs.Size, Timestamp: attrs.Updated})
	}
}

func (b *Backend) Delete(ctx context.Context, name string) error {
	if err := b.bucket.Object(b.key(name)).Delete(ctx); err != nil {
		return fmt.Errorf("gcs: delete %q: %w", name, err)
	}
	return nil
}
