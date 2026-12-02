package nextcloud_test

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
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
	login, poll  string
	begin        func(w http.ResponseWriter) bool // answers Begin itself if it returns true
	appPassword  string
	serverField  string // what the poll answer says the server is
	pollStatuses []int  // answers for the first polls: an HTTP status, or -1 for an HTML page
	pollAlways   int
	pollRedirect string
}

func newLoginServer(t *testing.T, prefix string) *loginServer {
	return startLoginServer(t, prefix, false)
}

func newLoginServerTLS(t *testing.T) *loginServer { return startLoginServer(t, "", true) }

func startLoginServer(t *testing.T, prefix string, tls bool) *loginServer {
	s := &loginServer{prefix: prefix, appPassword: "pw-1"}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
			if s.pollRedirect != "" {
				w.Header().Set("Location", s.pollRedirect)
				w.WriteHeader(http.StatusTemporaryRedirect)
				return
			}
			if s.pollAlways != 0 {
				w.WriteHeader(s.pollAlways)
				return
			}
			if len(s.pollStatuses) > 0 {
				code := s.pollStatuses[0]
				s.pollStatuses = s.pollStatuses[1:]
				if code == -1 {
					w.Header().Set("Content-Type", "text/html")
					io.WriteString(w, "<html>sign in to the wifi</html>")
				} else {
					w.WriteHeader(code)
				}
				return
			}
			r.ParseForm()
			if r.PostForm.Get("token") != "tok-123" || !s.done {
				w.WriteHeader(404)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			server := s.serverField
			if server == "" {
				server = s.URL + prefix + "/"
			}
			fmt.Fprintf(w, `{"server":%q,"loginName":"alice","appPassword":%q}`, server, s.appPassword)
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
	})
	if tls {
		s.Server = httptest.NewTLSServer(handler)
	} else {
		s.Server = httptest.NewServer(handler)
	}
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

// ---- from the final review ----

func TestLoginFlowUsesTheAddressTheUserGave(t *testing.T) {
	srv := newLoginServer(t, "")
	srv.serverField = "http://internal.example/" // a proxy that does not rewrite the server's own idea of its address
	f, _ := nextcloud.BeginLogin(ctx, nil, srv.URL+"/", "app")
	srv.finish()
	r, ok, err := f.Poll(ctx)
	if err != nil || !ok || r.Server != srv.URL {
		t.Fatalf("Server = %q (ok=%v err=%v), want %q", r.Server, ok, err, srv.URL)
	}
	data, _ := f.Marshal()
	g, err := nextcloud.ResumeLogin(data, nil)
	if err != nil {
		t.Fatal(err)
	}
	if r, ok, _ := g.Poll(ctx); !ok || r.Server != srv.URL {
		t.Errorf("after resuming: %q", r.Server)
	}
}

func TestLoginFlowRefusesDowngradeAndForeignRedirects(t *testing.T) {
	// An https server must not send the poll over plain http.
	tls := newLoginServerTLS(t)
	tls.poll = "http://" + strings.TrimPrefix(tls.URL, "https://") + "/index.php/login/v2/poll"
	if _, err := nextcloud.BeginLogin(ctx, tls.Client(), tls.URL, "app"); !errors.Is(err, odraz.ErrBlockedByProxy) {
		t.Errorf("downgrade: %v, want ErrBlockedByProxy", err)
	}
	// The same host with its default port written out is the same host.
	ok := newLoginServer(t, "")
	if _, err := nextcloud.BeginLogin(ctx, nil, ok.URL, "app"); err != nil {
		t.Fatal(err)
	}
	// A redirect to another host must not carry the request there.
	var elsewhere int
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { elsewhere++ }))
	defer other.Close()
	srv := newLoginServer(t, "")
	srv.begin = func(w http.ResponseWriter) bool {
		w.Header().Set("Location", other.URL+"/index.php/login/v2")
		w.WriteHeader(http.StatusTemporaryRedirect)
		return true
	}
	if _, err := nextcloud.BeginLogin(ctx, nil, srv.URL, "app"); err == nil {
		t.Error("a redirect to another host was followed")
	}
	srv2 := newLoginServer(t, "")
	f, _ := nextcloud.BeginLogin(ctx, nil, srv2.URL, "app")
	srv2.pollRedirect = other.URL + "/poll"
	if _, _, err := f.Poll(ctx); err == nil {
		t.Error("the poll followed a redirect to another host")
	}
	if elsewhere != 0 {
		t.Errorf("the other host received %d requests", elsewhere)
	}
}

func TestLoginFlowHTML404IsNotANextcloud(t *testing.T) {
	srv := newLoginServer(t, "")
	srv.begin = func(w http.ResponseWriter) bool {
		w.Header().Set("Content-Type", "text/html")
		w.WriteHeader(404)
		io.WriteString(w, "<html><body>404 Not Found (nginx)</body></html>")
		return true
	}
	if _, err := nextcloud.BeginLogin(ctx, nil, srv.URL, "app"); !errors.Is(err, odraz.ErrNotFound) {
		t.Errorf("got %v, want ErrNotFound", err)
	}
}

func TestLoginFlowWaitRidesOutTransientFailures(t *testing.T) {
	srv := newLoginServer(t, "")
	f, _ := nextcloud.BeginLogin(ctx, nil, srv.URL, "app")
	srv.pollStatuses = []int{503, 429, -1} // a proxy that is down, a rate limit, a captive portal's page
	go func() { time.Sleep(150 * time.Millisecond); srv.finish() }()
	c0, cancel0 := context.WithTimeout(ctx, 5*time.Second)
	defer cancel0()
	r, err := f.Wait(c0, 10*time.Millisecond)
	if err != nil || r.LoginName != "alice" {
		t.Fatalf("Wait: %+v %v", r, err)
	}
	// If it never recovers the caller learns why, not only that time ran out.
	srv2 := newLoginServer(t, "")
	f2, _ := nextcloud.BeginLogin(ctx, nil, srv2.URL, "app")
	srv2.pollAlways = 503
	c, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	_, err = f2.Wait(c, 10*time.Millisecond)
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "503") {
		t.Errorf("got %v, want a deadline error that mentions HTTP 503", err)
	}
}

func TestLoginFlowWaitStopsOnAnUntrustedCertificate(t *testing.T) {
	tls := newLoginServerTLS(t)
	f, err := nextcloud.BeginLogin(ctx, tls.Client(), tls.URL, "app")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := f.Marshal()
	g, _ := nextcloud.ResumeLogin(data, nil)             // the default client does not trust the test certificate
	c, cancel := context.WithTimeout(ctx, 3*time.Second) // a failing Wait would otherwise never end
	defer cancel()
	start := time.Now()
	_, err = g.Wait(c, 10*time.Millisecond)
	var bad x509.UnknownAuthorityError
	if err == nil || !errors.As(err, &bad) || time.Since(start) > 2*time.Second {
		t.Errorf("got %v after %v, want an immediate certificate error", err, time.Since(start))
	}
}

func TestLoginFlowErrorsNeverCarryTheToken(t *testing.T) {
	for name, set := range map[string]func(*loginServer){
		"login url on another host": func(s *loginServer) { s.login = "http://evil.example/login/v2/flow/tok-123?x=tok-123" },
		"poll url on another host":  func(s *loginServer) { s.poll = "http://evil.example/login/v2/poll/tok-123" },
	} {
		srv := newLoginServer(t, "")
		set(srv)
		_, err := nextcloud.BeginLogin(ctx, nil, srv.URL, "app")
		if err == nil || strings.Contains(err.Error(), "tok-123") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Real server and a browser: the library's throwaway Nextcloud, and a Playwright with Chromium (ODRAZ_TEST_PLAYWRIGHT
// is the path of its @playwright/test/index.mjs, for example ../odraz-ui/node_modules/@playwright/test/index.mjs).
// A headless browser plays the user: it signs in and presses "Grant access" (testenv/nextcloud/grant-login.mjs).
func TestRealLoginFlowGrant(t *testing.T) {
	url := realURL(t)
	pw := os.Getenv("ODRAZ_TEST_PLAYWRIGHT")
	if pw == "" {
		t.Skip("ODRAZ_TEST_PLAYWRIGHT not set")
	}
	user, pass := "alice", "alice-pass-123"
	if u := os.Getenv("ODRAZ_TEST_NEXTCLOUD_USER"); u != "" {
		user, pass = u, os.Getenv("ODRAZ_TEST_NEXTCLOUD_PASSWORD")
	}
	c, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	f, err := nextcloud.BeginLogin(c, nil, url, "odraz-go-sdk test")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(c, "node", "../../testenv/nextcloud/grant-login.mjs")
	cmd.Env = append(os.Environ(), "LOGIN_URL="+f.LoginURL, "LOGIN_USER="+user, "LOGIN_PASSWORD="+pass)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the browser: %v\n%s", err, out)
	}
	r, err := f.Wait(c, 500*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	if r.Server != url || r.LoginName != user || r.AppPassword == "" || r.AppPassword == pass {
		t.Fatalf("result = %+v", r)
	}
	// The app password works, and is not the account password.
	if err := validate(r.Server, r.LoginName, r.AppPassword); err != nil {
		t.Errorf("the app password does not work: %v", err)
	}
	fs, err := openClient(t, r.Server, r.LoginName, r.AppPassword).OpenDrive(ctx, "personal")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fs.List(ctx, "/"); err != nil {
		t.Errorf("listing with the app password: %v", err)
	}
	// A flow can be collected once: the server forgets it after handing the result over.
	if _, ok, _ := f.Poll(ctx); ok {
		t.Error("the same flow handed over a second app password")
	}
}
