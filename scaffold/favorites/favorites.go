// Package favorites keeps the user's favorite pictures as marker files in the drive, so that every application that
// opens the drive (the web page, the phone app, a desktop app, your own) shows the same favorites, on any storage:
// WebDAV, S3 or a local folder alike. It needs only a files.FS.
//
// A favorite is one small file, Dir/<sha256>.json, named by the content hash of the picture, which also holds the
// picture's path as a hint. Starring creates the file and un-starring deletes it, so two devices never overwrite
// each other, and the whole set can be listed with one request (Hashes). The hash keeps the star when the picture is
// moved or renamed. Markers belong to the drive, not to a user: on a drive shared by several people they share
// favorites, so use it on a personal drive.
//
// Everything read from the drive is untrusted. A file that is not a valid marker is reported as a Problem and
// ignored, never trusted and never a failure.
package favorites

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	odraz "github.com/odrazdotxyz/odraz-go-sdk"
	"github.com/odrazdotxyz/odraz-go-sdk/files"
	"github.com/odrazdotxyz/odraz-go-sdk/scaffold"
)

// Dir is the folder of the markers.
const Dir = scaffold.Dir + "/favorites"

const (
	version     = 1
	maxMarker   = 4 << 10 // a marker is a few hundred bytes
	maxNameLen  = 255
	concurrency = 8
)

var hashRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Marker is one favorite.
type Marker struct {
	Version int       `json:"version"`
	SHA256  string    `json:"sha256"` // the picture's content hash, 64 lower-case hex characters
	Path    string    `json:"path"`   // where the picture was, a hint: a clean path outside scaffold.Dir
	Name    string    `json:"name"`
	Size    int64     `json:"size"`
	Since   time.Time `json:"since"`
}

// Problem is a file of Dir that is not a valid marker.
type Problem struct {
	Name string
	Err  error
}

func bad(format string, a ...any) error {
	return fmt.Errorf(format+": %w", append(a, odraz.ErrInvalidPath)...)
}

func markerPath(hash string) string { return Dir + "/" + hash + ".json" }

// validate checks a marker, whether it is about to be written or has just been read; name is the file it is in, or
// empty for a new one.
func validate(m Marker, name string) error {
	switch {
	case !hashRE.MatchString(m.SHA256):
		return bad("favorite: %q is not a SHA-256 in lower-case hex", m.SHA256)
	case name != "" && name != m.SHA256+".json":
		return bad("favorite: the hash %s is not the file name %s", m.SHA256, name)
	case m.Path == "" || scaffold.Inside(m.Path):
		return bad("favorite: %q is not a path in the drive outside %s", m.Path, scaffold.Dir)
	case m.Size < 0:
		return bad("favorite: a negative size")
	case len(m.Name) > maxNameLen || strings.ContainsAny(m.Name, "/\x00"):
		return bad("favorite: %q is not a file name", m.Name)
	}
	if c, err := files.CleanPath(m.Path); err != nil || c != m.Path {
		return bad("favorite: %q is not a clean path", m.Path)
	}
	return nil
}

// Set marks a picture as a favorite. A picture that already is one keeps its first marker: nothing is overwritten.
func Set(ctx context.Context, fs files.FS, m Marker) error {
	m.Version = version
	if m.Since.IsZero() {
		m.Since = time.Now()
	}
	m.Since = m.Since.UTC().Truncate(time.Second)
	if m.Name == "" {
		_, m.Name = files.Split(m.Path)
	}
	if err := validate(m, ""); err != nil {
		return err
	}
	data, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := fs.Mkdir(ctx, Dir); err != nil {
		return err
	}
	err = files.Upload(ctx, fs, markerPath(m.SHA256), bytes.NewReader(data), files.WriteOptions{Size: int64(len(data))})
	if errors.Is(err, odraz.ErrExists) {
		return nil
	}
	return err
}

// Unset removes the favorite with this content hash. That it was not one is not an error.
func Unset(ctx context.Context, fs files.FS, sha256 string) error {
	if !hashRE.MatchString(sha256) {
		return bad("favorite: %q is not a SHA-256 in lower-case hex", sha256)
	}
	err := fs.Delete(ctx, markerPath(sha256), false)
	if errors.Is(err, odraz.ErrNotFound) {
		return nil
	}
	return err
}

// entries lists Dir; a drive without it has no favorites.
func entries(ctx context.Context, fs files.FS) ([]files.Entry, error) {
	es, err := fs.List(ctx, Dir)
	if errors.Is(err, odraz.ErrNotFound) {
		return nil, nil
	}
	return es, err
}

func hashOfName(name string) (string, bool) {
	h, ok := strings.CutSuffix(name, ".json")
	return h, ok && hashRE.MatchString(h)
}

// Hashes returns the content hashes of all favorites, from one listing and without reading any file. A file that
// does not have a marker's name is left out; List says what is wrong with it.
func Hashes(ctx context.Context, fs files.FS) (map[string]bool, error) {
	es, err := entries(ctx, fs)
	if err != nil {
		return nil, err
	}
	out := map[string]bool{}
	for _, e := range es {
		if h, ok := hashOfName(e.Name); ok && !e.IsDir {
			out[h] = true
		}
	}
	return out, nil
}

// List reads the markers, oldest first. Files that are not valid markers are returned as problems.
func List(ctx context.Context, fs files.FS) ([]Marker, []Problem, error) {
	es, err := entries(ctx, fs)
	if err != nil {
		return nil, nil, err
	}
	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		markers  []Marker
		problems []Problem
		slots    = make(chan struct{}, concurrency)
	)
	fail := func(name string, err error) {
		mu.Lock()
		problems = append(problems, Problem{name, err})
		mu.Unlock()
	}
	for _, e := range es {
		if _, ok := hashOfName(e.Name); !ok || e.IsDir {
			fail(e.Name, bad("favorite: %q is not a marker", e.Name))
			continue
		}
		if e.Size > maxMarker {
			fail(e.Name, bad("favorite: %s is %d bytes, a marker is at most %d", e.Name, e.Size, maxMarker))
			continue
		}
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			m, err := read(ctx, fs, e.Name)
			if err != nil {
				fail(e.Name, err)
				return
			}
			mu.Lock()
			markers = append(markers, m)
			mu.Unlock()
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	sort.Slice(markers, func(i, j int) bool {
		if !markers[i].Since.Equal(markers[j].Since) {
			return markers[i].Since.Before(markers[j].Since)
		}
		return markers[i].SHA256 < markers[j].SHA256
	})
	sort.Slice(problems, func(i, j int) bool { return problems[i].Name < problems[j].Name })
	return markers, problems, nil
}

func read(ctx context.Context, fs files.FS, name string) (Marker, error) {
	rc, err := fs.Read(ctx, Dir+"/"+name, 0, -1)
	if err != nil {
		return Marker{}, err
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxMarker+1))
	if err != nil {
		return Marker{}, err
	}
	if len(data) > maxMarker {
		return Marker{}, bad("favorite: %s is longer than %d bytes", name, maxMarker)
	}
	var m Marker
	if err := json.Unmarshal(data, &m); err != nil {
		return Marker{}, bad("favorite: %s is not valid JSON: %v", name, err)
	}
	if m.Version != version {
		return Marker{}, bad("favorite: %s has version %d, this code reads %d", name, m.Version, version)
	}
	if err := validate(m, name); err != nil {
		return Marker{}, err
	}
	return m, nil
}

// Starred reports whether the picture at path, of this size and, if known, this content hash, is a favorite. The hash
// decides when it is known (so a moved picture keeps its star, and another file in the same place does not get
// it); without a hash, the path and size must match a marker's.
func Starred(marks []Marker, path string, size int64, sha256 string) bool {
	for _, m := range marks {
		if sha256 != "" {
			if m.SHA256 == sha256 {
				return true
			}
			continue
		}
		if m.Path == path && m.Size == size {
			return true
		}
	}
	return false
}
