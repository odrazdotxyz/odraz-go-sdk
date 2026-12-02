package nextcloud_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	odraz "github.com/odrazdotxyz/odraz-go-sdk"
	"github.com/odrazdotxyz/odraz-go-sdk/accounts"
	"github.com/odrazdotxyz/odraz-go-sdk/vendors/nextcloud"
)

// loginServer is a Nextcloud that speaks Login Flow v2 under an optional sub-path.
type loginServer struct {
	*httptest.Server
	prefix string
	mu     sync.Mutex
	done   bool
	ua     string
	polls  int
	// what the server advertises, to be bent by a test
	login, poll string
	begin       func(w http.ResponseWriter) bool // answers Begin itself if it returns true
	appPassword string
}

func newLoginServer(t *testing.T, prefix string) *loginServer {
	s := &loginServer{prefix: prefix, appPassword: "pw-1"}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		switch {
		case r.Method == "POST" && r.URL.Path == prefix+"/index.php/login/v2":
			s.ua = r.UserAgent()
			if s.begin != nil && s.begin(w) {
				return
			}
			login, poll := s.login, s.poll
			if login == "" {
				login = s.URL + prefix + "/index.php/login/v2/flow/tok-123"
			}
			if poll == "" {
				poll = s.URL + prefix + "/index.php/login/v2/poll"
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"poll":{"token":"tok-123","endpoint":%q},"login":%q}`, poll, login)
		case r.Method == "POST" && r.URL.Path == prefix+"/index.php/login/v2/poll":
			s.polls++
			r.ParseForm()
			if r.PostForm.Get("token") != "tok-123" || !s.done {
				w.WriteHeader(404)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"server":%q,"loginName":"alice","appPassword":%q}`, s.URL+prefix+"/", s.appPassword)
		case r.URL.Path == prefix+"/ocs/v2.php/cloud/user":
			if u, p, _ := r.BasicAuth(); u != "alice" || p != "pw-1" {
				w.WriteHeader(401)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			io.WriteString(w, `{"ocs":{"data":{"id":"alice","displayname":"Alice"}}}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *loginServer) finish() { s.mu.Lock(); s.done = true; s.mu.Unlock() }

func (s *loginServer) pollCount() int { s.mu.Lock(); defer s.mu.Unlock(); return s.polls }

func TestLoginFlowEndToEnd(t *testing.T) {
	srv := newLoginServer(t, "")
	f, err := nextcloud.BeginLogin(ctx, nil, srv.URL, "ogram on Pixel")
	if err != nil {
		t.Fatal(err)
	}
	if f.LoginURL != srv.URL+"/index.php/login/v2/flow/tok-123" || f.Token != "tok-123" {
		t.Errorf("flow = %+v", f)
	}
	if srv.ua != "ogram on Pixel" {
		t.Errorf("user agent = %q", srv.ua)
	}
	if _, ok, err := f.Poll(ctx); ok || err != nil {
		t.Fatalf("before the user is done: ok=%v err=%v", ok, err)
	}
	srv.finish()
	r, ok, err := f.Poll(ctx)
	if err != nil || !ok || r != (nextcloud.LoginResult{Server: srv.URL, LoginName: "alice", AppPassword: "pw-1"}) {
		t.Fatalf("result = %+v ok=%v err=%v", r, ok, err)
	}
	// What an app does with it.
	st := accounts.NewMemoryStore()
	acc, err := accounts.Configure(ctx, st, accounts.Account{ID: "nc", Label: "NC", Adapter: nextcloud.Name}, "app-password",
		map[string]string{"url": r.Server, accounts.SecretUsername: r.LoginName, accounts.SecretPassword: r.AppPassword})
	if err != nil {
		t.Fatal(err)
	}
	if err := accounts.Validate(ctx, acc, st); err != nil {
		t.Errorf("the new account does not validate: %v", err)
	}
}

func TestLoginFlowSubPath(t *testing.T) {
	srv := newLoginServer(t, "/nextcloud")
	f, err := nextcloud.BeginLogin(ctx, nil, srv.URL+"/nextcloud/", "app")
	if err != nil {
		t.Fatal(err)
	}
	srv.finish()
	r, ok, err := f.Poll(ctx)
	if err != nil || !ok || r.Server != srv.URL+"/nextcloud" {
		t.Fatalf("%+v ok=%v err=%v", r, ok, err)
	}
}

func TestLoginFlowResume(t *testing.T) {
	srv := newLoginServer(t, "")
	f, err := nextcloud.BeginLogin(ctx, nil, srv.URL, "app")
	if err != nil {
		t.Fatal(err)
	}
	data, err := f.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	srv.finish()
	g, err := nextcloud.ResumeLogin(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r, ok, err := g.Poll(ctx); err != nil || !ok || r.LoginName != "alice" {
		t.Fatalf("%+v %v %v", r, ok, err)
	}
	for _, bad := range []string{"", "{", `{"Token":"t"}`} {
		if _, err := nextcloud.ResumeLogin([]byte(bad), nil); err == nil {
			t.Errorf("ResumeLogin(%q) succeeded", bad)
		}
	}
}

func TestLoginFlowWaitEndsWithContext(t *testing.T) {
	srv := newLoginServer(t, "")
	f, _ := nextcloud.BeginLogin(ctx, nil, srv.URL, "app")
	c, cancel := context.WithTimeout(ctx, 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := f.Wait(c, 10*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Second {
		t.Errorf("Wait = %v after %v", err, time.Since(start))
	}
	if n := srv.pollCount(); n < 3 {
		t.Errorf("polled only %d times", n)
	}
	go func() { time.Sleep(50 * time.Millisecond); srv.finish() }()
	if r, err := f.Wait(ctx, 10*time.Millisecond); err != nil || r.LoginName != "alice" {
		t.Errorf("Wait after the user finished: %+v %v", r, err)
	}
}

func TestLoginFlowRefusals(t *testing.T) {
	for name, set := range map[string]func(*loginServer){
		"login url on another host": func(s *loginServer) { s.login = "http://evil.example/flow/x" },
		"poll url on another host":  func(s *loginServer) { s.poll = "http://evil.example/poll" },
		"login url that is no http": func(s *loginServer) { s.login = "javascript:alert(1)" },
		"html instead of json": func(s *loginServer) {
			s.begin = func(w http.ResponseWriter) bool {
				w.Header().Set("Content-Type", "text/html")
				io.WriteString(w, "<html>please sign in to the proxy</html>")
				return true
			}
		},
	} {
		srv := newLoginServer(t, "")
		set(srv)
		if _, err := nextcloud.BeginLogin(ctx, nil, srv.URL, "app"); !errors.Is(err, odraz.ErrBlockedByProxy) {
			t.Errorf("%s: %v, want ErrBlockedByProxy", name, err)
		}
	}
	// Not a Nextcloud.
	other := httptest.NewServer(http.NotFoundHandler())
	defer other.Close()
	if _, err := nextcloud.BeginLogin(ctx, nil, other.URL, "app"); !errors.Is(err, odraz.ErrNotFound) {
		t.Errorf("404: %v, want ErrNotFound", err)
	}
	// A finished flow that hands back no password is an error, and the answer is not echoed.
	srv := newLoginServer(t, "")
	srv.appPassword = ""
	f, _ := nextcloud.BeginLogin(ctx, nil, srv.URL, "app")
	srv.finish()
	if _, ok, err := f.Poll(ctx); ok || err == nil {
		t.Errorf("empty app password: ok=%v err=%v", ok, err)
	}
	b, _ := json.Marshal(f)
	if strings.Contains(string(b), "pw-1") {
		t.Error("the flow holds a password")
	}
}

// Real server (the library's throwaway Nextcloud): a flow can be started, its addresses are the server's own, and
// polling before anyone has signed in answers "not yet". Signing in and granting access needs a browser: see
// examples/nextcloud-login.
func TestRealLoginFlowBegins(t *testing.T) {
	url := realURL(t)
	f, err := nextcloud.BeginLogin(ctx, nil, url, "odraz-go-sdk test")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(f.LoginURL, url) || !strings.HasPrefix(f.PollEndpoint, url) {
		t.Errorf("addresses %q %q are not under %q", f.LoginURL, f.PollEndpoint, url)
	}
	if _, ok, err := f.Poll(ctx); ok || err != nil {
		t.Errorf("before anyone signed in: ok=%v err=%v", ok, err)
	}
	data, err := f.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	g, err := nextcloud.ResumeLogin(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := g.Poll(ctx); ok || err != nil {
		t.Errorf("resumed: ok=%v err=%v", ok, err)
	}
}
