package files_test

import (
	"context"
	"errors"
	"testing"

	odraz "github.com/odrazdotxyz/odraz-go-sdk"
	"github.com/odrazdotxyz/odraz-go-sdk/files"
	"github.com/odrazdotxyz/odraz-go-sdk/internal/memfs"
)

// favFS is a minimal FS with the optional Favoriter.
type favFS struct {
	files.FS
	path string
	on   bool
	n    int
}

func (f *favFS) SetFavorite(_ context.Context, p string, on bool) error {
	f.path, f.on, f.n = p, on, f.n+1
	return nil
}

func TestWrapCleansFavoritePath(t *testing.T) {
	inner := &favFS{FS: memfs.New()}
	fs, ok := files.Wrap(inner).(files.Favoriter)
	if !ok {
		t.Fatal("Wrap lost the Favoriter")
	}
	if err := fs.SetFavorite(ctx, "//a/../b.jpg", true); err != nil || inner.path != "/b.jpg" || !inner.on {
		t.Fatalf("got %v, %q, %v", err, inner.path, inner.on)
	}
	if err := fs.SetFavorite(ctx, "../x", true); !errors.Is(err, odraz.ErrInvalidPath) || inner.n != 1 {
		t.Errorf("escape: %v (calls %d)", err, inner.n)
	}
	if err := fs.SetFavorite(ctx, "/", true); !errors.Is(err, odraz.ErrInvalidPath) {
		t.Errorf("root: %v", err)
	}
}

func TestWrapWithoutFavoriterIsUnsupported(t *testing.T) {
	fs, ok := files.Wrap(memfs.New()).(files.Favoriter)
	if !ok {
		t.Fatal("every wrapped FS has the method")
	}
	if err := fs.SetFavorite(ctx, "/a.jpg", true); !errors.Is(err, odraz.ErrUnsupported) {
		t.Errorf("got %v, want ErrUnsupported", err)
	}
}

// A favorite is the user's own flag, not a change to the drive: a read-only drive passes it on (Nextcloud lets a
// user star a file in a read-only share), and says ErrUnsupported where the backend keeps no such flag.
func TestReadOnlyPassesTheUsersOwnFavoriteOn(t *testing.T) {
	inner := &favFS{FS: memfs.New()}
	for name, fs := range map[string]files.FS{"readonly+wrap": files.ReadOnly(files.Wrap(inner)), "wrap+readonly": files.Wrap(files.ReadOnly(inner))} {
		inner.n = 0
		if err := fs.(files.Favoriter).SetFavorite(ctx, "/a/../b.jpg", true); err != nil || inner.n != 1 || inner.path != "/b.jpg" {
			t.Errorf("%s: %v (calls %d, path %q)", name, err, inner.n, inner.path)
		}
	}
	for name, fs := range map[string]files.FS{"readonly": files.ReadOnly(memfs.New()), "readonly+wrap": files.ReadOnly(files.Wrap(memfs.New()))} {
		if err := fs.(files.Favoriter).SetFavorite(ctx, "/a.jpg", true); !errors.Is(err, odraz.ErrUnsupported) {
			t.Errorf("%s without a flag: %v, want ErrUnsupported", name, err)
		}
	}
}
