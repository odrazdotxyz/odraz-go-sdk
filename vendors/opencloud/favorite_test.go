package opencloud_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	odraz "github.com/odrazdotxyz/odraz-go-sdk"
	"github.com/odrazdotxyz/odraz-go-sdk/files"
)

// favServer is an OpenCloud with a personal space holding /a.jpg, whose favorite flag PROPPATCH changes, and the
// read-only Shares space.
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
		case r.URL.Path == "/graph/v1.0/me":
			io.WriteString(w, `{"id":"u1"}`)
		case r.URL.Path == "/graph/v1.0/me/drives":
			io.WriteString(w, `{"value":[{"id":"p1","name":"Me","driveType":"personal","root":{"webDavUrl":"https://public.example/dav/spaces/p1"}},{"id":"s3","name":"Shares","driveType":"virtual","root":{"webDavUrl":"https://public.example/dav/spaces/s3"}}]}`)
		case r.Method == "PROPPATCH":
			f.patch++
			b, _ := io.ReadAll(r.Body)
			f.fav = strings.Contains(string(b), "<oc:favorite>1</oc:favorite>")
			w.WriteHeader(207)
			io.WriteString(w, `<d:multistatus xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns"><d:response><d:href>`+r.URL.Path+`</d:href><d:propstat><d:prop><oc:favorite/></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`)
		case r.Method == "PROPFIND" && r.URL.Path == "/dav/spaces/p1/a.jpg":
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

func TestFavoriteIsListedButCannotBeSet(t *testing.T) {
	srv := newFavServer(t)
	srv.fav = true
	fs, err := openClient(t, srv.URL, "u", "x", nil).OpenDrive(ctx, "p1")
	if err != nil {
		t.Fatal(err)
	}
	if e, err := fs.Stat(ctx, "/a.jpg"); err != nil || !e.Favorite {
		t.Errorf("the listed flag: %+v %v", e, err)
	}
	if err := fs.(files.Favoriter).SetFavorite(ctx, "/a.jpg", false); !errors.Is(err, odraz.ErrUnsupported) {
		t.Errorf("got %v, want ErrUnsupported", err)
	}
	if srv.patch != 0 {
		t.Errorf("the server saw %d PROPPATCH", srv.patch)
	}
}

func TestFavoriteInTheReadOnlySharesSpace(t *testing.T) {
	srv := newFavServer(t)
	fs, err := openClient(t, srv.URL, "u", "x", nil).OpenDrive(ctx, "s3")
	if err != nil {
		t.Fatal(err)
	}
	if err := fs.(files.Favoriter).SetFavorite(ctx, "/a.jpg", true); !errors.Is(err, odraz.ErrUnsupported) {
		t.Errorf("got %v, want ErrUnsupported (OpenCloud cannot set the flag)", err)
	}
	if srv.patch != 0 {
		t.Errorf("the server saw %d PROPPATCH", srv.patch)
	}
}

// Real server: the library's throwaway OpenCloud (archive-companion/testenv, ODRAZ_TEST_OPENCLOUD_*). It lists the
// flag; if a newer server lets it be set, this test fails and the adapter should offer SetFavorite.
func TestRealFavorite(t *testing.T) {
	url, user, token := realEnv(t)
	cl := openClient(t, url, user, token, insecure)
	ds, err := cl.Drives(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var personal string
	for _, d := range ds {
		if d.Kind == files.DrivePersonal {
			personal = d.ID
		}
	}
	fs, err := cl.OpenDrive(ctx, personal)
	if err != nil {
		t.Fatal(err)
	}
	const name = "/odraz-favorite.txt"
	if err := files.Upload(ctx, fs, name, strings.NewReader("x"), files.WriteOptions{Size: 1, Overwrite: true}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = fs.Delete(ctx, name, false) })
	if e, err := fs.Stat(ctx, name); err != nil || e.Favorite {
		t.Errorf("a new file: %+v %v, want Favorite false", e, err)
	}
	if err := fs.(files.Favoriter).SetFavorite(ctx, name, true); !errors.Is(err, odraz.ErrUnsupported) {
		t.Errorf("SetFavorite: %v, want ErrUnsupported (the server refuses the flag)", err)
	}
}
