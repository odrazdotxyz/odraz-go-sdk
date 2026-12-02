package dav

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	odraz "github.com/odrazdotxyz/odraz-go-sdk"
)

var ctx = context.Background()

func TestParseFavorite(t *testing.T) {
	entry := func(name, fav string) string {
		return fmt.Sprintf(`<d:response><d:href>/dav/%s</d:href><d:propstat><d:prop><d:getetag>"e"</d:getetag>%s</d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response>`, name, fav)
	}
	data := `<d:multistatus xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns">` +
		entry("a.jpg", "<oc:favorite>1</oc:favorite>") + entry("b.jpg", "<oc:favorite>0</oc:favorite>") + entry("c.jpg", "") + `</d:multistatus>`
	rs, err := ParseMultistatus([]byte(data), "/dav")
	if err != nil || len(rs) != 3 {
		t.Fatalf("%v %v", rs, err)
	}
	if got := []bool{rs[0].Favorite, rs[1].Favorite, rs[2].Favorite}; got[0] != true || got[1] || got[2] {
		t.Errorf("favorites = %v, want [true false false]", got)
	}
}

func TestSetFavoriteSendsPropPatch(t *testing.T) {
	var method, path, body string
	h := func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		method, path, body = r.Method, r.URL.EscapedPath(), string(b)
		w.WriteHeader(http.StatusMultiStatus)
		fmt.Fprint(w, `<d:multistatus xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns"><d:response><d:href>/dav/x</d:href><d:propstat><d:prop><oc:favorite/></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`)
	}
	c, _ := newClient(t, http.HandlerFunc(h), nil)
	if err := c.SetFavorite(ctx, "/a b/ü#.jpg", true); err != nil {
		t.Fatal(err)
	}
	if method != "PROPPATCH" || path != "/dav/a%20b/%C3%BC%23.jpg" {
		t.Errorf("sent %s %s", method, path)
	}
	for _, want := range []string{`<oc:favorite>1</oc:favorite>`, `xmlns:oc="http://owncloud.org/ns"`} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %s: %s", want, body)
		}
	}
	if err := c.SetFavorite(ctx, "/a.jpg", false); err != nil || !strings.Contains(body, `<oc:favorite>0</oc:favorite>`) {
		t.Errorf("off: %v %s", err, body)
	}
}

func TestSetFavoriteUnknownProperty(t *testing.T) {
	propstat := func(status string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusMultiStatus)
			fmt.Fprintf(w, `<d:multistatus xmlns:d="DAV:" xmlns:oc="http://owncloud.org/ns"><d:response><d:href>/dav/x</d:href><d:propstat><d:prop><oc:favorite/></d:prop><d:status>%s</d:status></d:propstat></d:response></d:multistatus>`, status)
		})
	}
	c, _ := newClient(t, propstat("HTTP/1.1 404 Not Found"), nil)
	if err := c.SetFavorite(ctx, "/a.jpg", true); !errors.Is(err, odraz.ErrUnsupported) {
		t.Errorf("404 propstat: %v, want ErrUnsupported", err)
	}
	c, _ = newClient(t, propstat("HTTP/1.1 403 Forbidden"), nil)
	if err := c.SetFavorite(ctx, "/a.jpg", true); !errors.Is(err, odraz.ErrPermission) {
		t.Errorf("403 propstat: %v, want ErrPermission", err)
	}
	gone := httptest.NewServer(http.NotFoundHandler())
	defer gone.Close()
	c2, _ := New(Config{BaseURL: gone.URL + "/dav"})
	if err := c2.SetFavorite(ctx, "/a.jpg", true); !errors.Is(err, odraz.ErrNotFound) {
		t.Errorf("missing file: %v, want ErrNotFound", err)
	}
}
