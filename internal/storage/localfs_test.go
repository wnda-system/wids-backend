package storage

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
)

func TestSafeJoin(t *testing.T) {
	root := t.TempDir()
	for _, k := range []string{"", "../x", "a/../../x", "/abs", "a//b", "a/./b", "..", `a\b`, "a/\x00", "evidence/.."} {
		if _, err := SafeJoin(root, k); !errors.Is(err, ErrInvalidKey) {
			t.Errorf("key %q accepted (err=%v)", k, err)
		}
	}
	p, err := SafeJoin(root, "evidence/12/abc.csv.gz")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(p, root) || filepath.Base(p) != "abc.csv.gz" {
		t.Fatalf("bad path %s", p)
	}
}

func TestLocalFSRoundTrip(t *testing.T) {
	fs, err := NewLocalFS(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := fs.Put(ctx, "evidence/1/a.csv.gz", strings.NewReader("hello")); err != nil {
		t.Fatal(err)
	}
	rc, err := fs.Open(ctx, "evidence/1/a.csv.gz")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "hello" {
		t.Fatalf("got %q", b)
	}
	if err := fs.Delete(ctx, "evidence/1/a.csv.gz"); err != nil {
		t.Fatal(err)
	}
	if err := fs.Delete(ctx, "evidence/1/a.csv.gz"); err != nil {
		t.Fatal("delete should be idempotent")
	}
	if _, err := fs.Open(ctx, "evidence/1/a.csv.gz"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if err := fs.Put(ctx, "../escape", strings.NewReader("x")); !errors.Is(err, ErrInvalidKey) {
		t.Fatal("escape allowed")
	}
}
