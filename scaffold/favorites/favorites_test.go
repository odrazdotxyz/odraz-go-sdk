package favorites_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	odraz "github.com/odrazdotxyz/odraz-go-sdk"
	"github.com/odrazdotxyz/odraz-go-sdk/files"
	"github.com/odrazdotxyz/odraz-go-sdk/internal/memfs"
	"github.com/odrazdotxyz/odraz-go-sdk/scaffold/favorites"
)

var ctx = context.Background()

func hash(c byte) string { return strings.Repeat(string(c), 64) } // "aaaa..." is a valid hash

func marker(c byte, path string) favorites.Marker {
	return favorites.Marker{SHA256: hash(c), Path: path, Name: "x.jpg", Size: 10, Since: time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)}
}

func put(t *testing.T, fs files.FS, name, body string) {
	t.Helper()
	if err := files.Upload(ctx, fs, favorites.Dir+"/"+name, strings.NewReader(body), files.WriteOptions{Size: int64(len(body)), Overwrite: true}); err != nil {
		t.Fatal(err)
	}
}

func TestSetListUnset(t *testing.T) {
	fs := memfs.New()
	if err := favorites.Set(ctx, fs, marker('a', "/Pictures/a.jpg")); err != nil {
		t.Fatal(err)
	}
	if err := favorites.Set(ctx, fs, marker('b', "/Pictures/b.jpg")); err != nil {
		t.Fatal(err)
	}
	hs, err := favorites.Hashes(ctx, fs)
	if err != nil || len(hs) != 2 || !hs[hash('a')] || !hs[hash('b')] {
		t.Fatalf("Hashes = %v %v", hs, err)
	}
	ms, problems, err := favorites.List(ctx, fs)
	if err != nil || len(problems) != 0 || len(ms) != 2 || ms[0].Path != "/Pictures/a.jpg" || ms[0].Version != 1 {
		t.Fatalf("List = %+v %v %v", ms, problems, err)
	}
	if err := favorites.Unset(ctx, fs, hash('a')); err != nil {
		t.Fatal(err)
	}
	if err := favorites.Unset(ctx, fs, hash('a')); err != nil {
		t.Errorf("unsetting twice: %v", err)
	}
	if hs, _ := favorites.Hashes(ctx, fs); len(hs) != 1 || !hs[hash('b')] {
		t.Errorf("after Unset: %v", hs)
	}
}

func TestSetKeepsTheFirstMarker(t *testing.T) {
	fs := memfs.New()
	first := marker('a', "/Pictures/a.jpg")
	later := marker('a', "/Pictures/moved.jpg")
	later.Since = first.Since.Add(time.Hour)
	if err := favorites.Set(ctx, fs, first); err != nil {
		t.Fatal(err)
	}
	if err := favorites.Set(ctx, fs, later); err != nil {
		t.Fatalf("setting the same favorite again: %v", err)
	}
	ms, _, _ := favorites.List(ctx, fs)
	if len(ms) != 1 || ms[0].Path != "/Pictures/a.jpg" || !ms[0].Since.Equal(first.Since) {
		t.Errorf("List = %+v, want the first marker kept", ms)
	}
}

func TestMissingFolderIsEmpty(t *testing.T) {
	fs := memfs.New()
	if hs, err := favorites.Hashes(ctx, fs); err != nil || len(hs) != 0 {
		t.Errorf("Hashes = %v %v", hs, err)
	}
	if ms, ps, err := favorites.List(ctx, fs); err != nil || len(ms) != 0 || len(ps) != 0 {
		t.Errorf("List = %v %v %v", ms, ps, err)
	}
}

func TestSetRefusesBadInput(t *testing.T) {
	fs := memfs.New()
	for name, m := range map[string]favorites.Marker{
		"short hash":     {SHA256: "abc", Path: "/a.jpg"},
		"upper-case":     {SHA256: strings.Repeat("A", 64), Path: "/a.jpg"},
		"not hex":        {SHA256: strings.Repeat("g", 64), Path: "/a.jpg"},
		"no path":        {SHA256: hash('a')},
		"outside drive":  {SHA256: hash('a'), Path: "/../etc/passwd"},
		"inside .odraz":  {SHA256: hash('a'), Path: "/.odraz/manifest.json"},
		"negative size":  {SHA256: hash('a'), Path: "/a.jpg", Size: -1},
		"name with path": {SHA256: hash('a'), Path: "/a.jpg", Name: "../x"},
	} {
		if err := favorites.Set(ctx, fs, m); !errors.Is(err, odraz.ErrInvalidPath) {
			t.Errorf("%s: %v, want ErrInvalidPath", name, err)
		}
	}
	if err := favorites.Unset(ctx, fs, "../../x"); !errors.Is(err, odraz.ErrInvalidPath) {
		t.Errorf("Unset with a bad hash: %v", err)
	}
	if hs, _ := favorites.Hashes(ctx, fs); len(hs) != 0 {
		t.Errorf("something was written: %v", hs)
	}
}

// Whatever sits in the folder is untrusted: it is skipped and reported, never trusted and never a crash.
func TestHostileFilesAreProblems(t *testing.T) {
	fs := memfs.New()
	if err := favorites.Set(ctx, fs, marker('a', "/Pictures/good.jpg")); err != nil {
		t.Fatal(err)
	}
	good := func(c byte, path string) string {
		b, _ := json.Marshal(map[string]any{"version": 1, "sha256": hash(c), "path": path, "name": "x.jpg", "size": 1, "since": "2026-12-02T10:00:00Z"})
		return string(b)
	}
	put(t, fs, strings.Repeat("A", 64)+".json", good('A', "/x.jpg"))                                     // upper-case name
	put(t, fs, strings.Repeat("c", 63)+".json", good('c', "/x.jpg"))                                     // 63 characters
	put(t, fs, hash('d')+".txt", good('d', "/x.jpg"))                                                    // not .json
	put(t, fs, "..json", good('e', "/x.jpg"))                                                            // not a hash at all
	put(t, fs, hash('f')+".json", good('9', "/x.jpg"))                                                   // the hash inside differs from the name
	put(t, fs, hash('1')+".json", good('1', "/../etc/passwd"))                                           // leaves the drive
	put(t, fs, hash('2')+".json", good('2', "/.odraz/manifest.json"))                                    // inside the reserved folder
	put(t, fs, hash('3')+".json", good('3', "/x.jpg")+strings.Repeat(" ", 5000))                         // over 4 KiB
	put(t, fs, hash('4')+".json", "not json at all")                                                     //
	put(t, fs, hash('5')+".json", strings.Replace(good('5', "/x.jpg"), `"version":1`, `"version":2`, 1)) // another version
	if err := fs.Mkdir(ctx, favorites.Dir+"/"+hash('6')+".json"); err != nil {                           // a folder with a good name
		t.Fatal(err)
	}
	ms, problems, err := favorites.List(ctx, fs)
	if err != nil {
		t.Fatal(err)
	}
	if len(ms) != 1 || ms[0].Path != "/Pictures/good.jpg" {
		t.Errorf("List returned %+v, want only the good marker", ms)
	}
	if len(problems) < 9 {
		t.Errorf("only %d problems reported: %+v", len(problems), problems)
	}
	hs, err := favorites.Hashes(ctx, fs)
	if err != nil || len(hs) == 0 {
		t.Fatalf("Hashes: %v %v", hs, err)
	}
	for h := range hs {
		if len(h) != 64 || h != strings.ToLower(h) {
			t.Errorf("Hashes returned %q", h)
		}
	}
}

func TestStarred(t *testing.T) {
	marks := []favorites.Marker{
		{SHA256: hash('a'), Path: "/Pictures/a.jpg", Size: 10},
		{SHA256: hash('b'), Path: "/Pictures/b.jpg", Size: 20},
	}
	for name, c := range map[string]struct {
		path string
		size int64
		hash string
		want bool
	}{
		"by hash":                  {"/anywhere/else.jpg", 99, hash('a'), true},
		"moved, same hash":         {"/Moved/a.jpg", 10, hash('a'), true},
		"hash unknown, same place": {"/Pictures/b.jpg", 20, "", true},
		"hash unknown, other size": {"/Pictures/b.jpg", 21, "", false},
		"hash known and different": {"/Pictures/b.jpg", 20, hash('c'), false}, // the file there is not the one starred
		"nothing matches":          {"/x.jpg", 1, "", false},
	} {
		if got := favorites.Starred(marks, c.path, c.size, c.hash); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
}
