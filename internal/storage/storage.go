// Package storage abstracts where evidence files live.
package storage

import (
	"context"
	"io"
)

// BlobStore stores opaque files by key. Keys are always server-generated.
type BlobStore interface {
	Put(ctx context.Context, key string, r io.Reader) error
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
}
