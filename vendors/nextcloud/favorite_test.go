package nextcloud_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	odraz "github.com/odrazdotxyz/odraz-go-sdk"
	"github.com/odrazdotxyz/odraz-go-sdk/files"
)

// favServer is a Nextcloud with one file, /a.jpg, whose favorite flag PROPPATCH changes, a read-only team
// folder, and a count of the PROPPATCHes it saw.
type favServer struct {
	*httptest.Server
	mu    sync.Mutex
	fav   bool
	patch int
}

func newFavServer(t *testing.T) *favServer {
	f := &favServer{}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		switch {
		case r.URL.Path == "/ocs/v2.php/cloud/user":
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"ocs":{"data":{"id":"alice","displayname":"Alice"}}}`)
		case r.Method == "PROPPATCH":
			f.patch++
			b, _ := io.ReadAll(r.Body)
			f.fav = strings.Contains(string(b), "<oc:favorite>1</oc:favorite>")
			w.WriteHeader(207)
			io.WriteString(w, `<d:multistatus xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns"><d:response><d:href>`+r.URL.Path+`</d:href><d:propstat><d:prop><oc:favorite/></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`)
		case r.Method == "PROPFIND" && r.URL.Path == "/remote.php/dav/files/alice/":
			w.WriteHeader(207)
			io.WriteString(w, `<multistatus xmlns="DAV:" xmlns:oc="http://owncloud.org/ns" xmlns:nc="http://nextcloud.org/ns">`+
				entry("/remote.php/dav/files/alice/", true, "", "RGDNVCK", 1, -3)+
				entry("/remote.php/dav/files/alice/Handbook/", true, "group", "MG", 0, 500)+`</multistatus>`)
		case r.Method == "PROPFIND" && r.URL.Path == "/remote.php/dav/files/alice/a.jpg":
			v := "0"
			if f.fav {
				v = "1"
			}
			w.WriteHeader(207)
			fmt.Fprintf(w, `<d:multistatus xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns"><d:response><d:href>%s</d:href><d:propstat><d:prop><d:resourcetype/><d:getetag>"e"</d:getetag><oc:favorite>%s</oc:favorite></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`, r.URL.Path, v)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.Close)
	return f
}

func TestFavoriteRoundTrip(t *testing.T) {
	srv := newFavServer(t)
	fs, err := openClient(t, srv.URL, "alice", "x").OpenDrive(ctx, "personal")
	if err != nil {
		t.Fatal(err)
	}
	fav, ok := fs.(files.Favoriter)
	if !ok {
		t.Fatal("a Nextcloud drive must offer favorites")
	}
	for _, on := range []bool{true, false} {
		if err := fav.SetFavorite(ctx, "/a.jpg", on); err != nil {
			t.Fatal(err)
		}
		if e, err := fs.Stat(ctx, "/a.jpg"); err != nil || e.Favorite != on {
			t.Errorf("after SetFavorite(%v): %+v %v", on, e, err)
		}
	}
}

// The flag is the user's own: it can be set in a team folder they cannot write to.
func TestFavoriteInAReadOnlyTeamFolder(t *testing.T) {
	srv := newFavServer(t)
	fs, err := openClient(t, srv.URL, "alice", "x").OpenDrive(ctx, "team:Handbook")
	if err != nil {
		t.Fatal(err)
	}
	if !fs.Capabilities().ReadOnly {
		t.Fatal("the team folder should be read-only")
	}
	if err := fs.(files.Favoriter).SetFavorite(ctx, "/a.jpg", true); err != nil {
		t.Errorf("got %v", err)
	}
	if srv.patch != 1 {
		t.Errorf("the server saw %d PROPPATCH, want 1", srv.patch)
	}
}

// Real server: the library's throwaway one (archive-companion/testenv) or the SDK's own.
func TestRealFavorite(t *testing.T) {
	url := realURL(t)
	user, pass := "alice", "alice-pass-123"
	if u := os.Getenv("ODRAZ_TEST_NEXTCLOUD_USER"); u != "" {
		user, pass = u, os.Getenv("ODRAZ_TEST_NEXTCLOUD_PASSWORD")
	}
	fs, err := openClient(t, url, user, pass).OpenDrive(ctx, "personal")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"/odraz-favorite.txt", "/odraz fav ü #1.txt"} {
		if err := files.Upload(ctx, fs, name, strings.NewReader("x"), files.WriteOptions{Size: 1, Overwrite: true}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = fs.Delete(ctx, name, false) })
		fav := fs.(files.Favoriter)
		for _, on := range []bool{true, false} {
			if err := fav.SetFavorite(ctx, name, on); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			es, err := fs.List(ctx, "/")
			if err != nil {
				t.Fatal(err)
			}
			seen := false
			for _, e := range es {
				if e.Path == name {
					seen = true
					if e.Favorite != on {
						t.Errorf("%s: listed Favorite=%v after SetFavorite(%v)", name, e.Favorite, on)
					}
				}
			}
			if !seen {
				t.Errorf("%s not listed", name)
			}
		}
	}
	if err := fs.(files.Favoriter).SetFavorite(ctx, "/odraz-no-such-file.txt", true); !errors.Is(err, odraz.ErrNotFound) {
		t.Errorf("missing file: %v, want ErrNotFound", err)
	}
}
