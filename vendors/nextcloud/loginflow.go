package nextcloud

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	odraz "github.com/odrazdotxyz/odraz-go-sdk"
)

// Login Flow v2 is Nextcloud's browser login for apps: the app asks for a login address, the user signs in there
// (with whatever the server offers: password, two factors, single sign-on) and grants the app access, and the
// app, which has been polling, receives an app password for that user. The SDK never opens a browser; the app does:
//
//	flow, _ := nextcloud.BeginLogin(ctx, nil, "https://cloud.example.org", "ogram on Pixel 8")
//	// open flow.LoginURL in the system browser (ASWebAuthenticationSession, Custom Tabs, ...)
//	res, err := flow.Wait(ctx, time.Second)
//	acc, _ := accounts.Configure(ctx, store, accounts.Account{ID: "home", Adapter: nextcloud.Name}, "app-password",
//	    map[string]string{"url": res.Server, accounts.SecretUsername: res.LoginName, accounts.SecretPassword: res.AppPassword})
//
// The app password appears in the user's Security settings under the name given to BeginLogin, where it can be
// revoked. A login must be finished within about twenty minutes of beginning.

// LoginFlow is one login attempt. It can be saved with Marshal while the user is in the browser (the app may be
// suspended) and restored with ResumeLogin.
//
// Treat it as a secret until the login is over: whoever holds the Token can poll and receive the app password the
// moment the user grants access. Keep a marshalled flow in the keychain, not in ordinary files or logs, and delete
// it when Wait returns. No error of this package contains the token.
type LoginFlow struct {
	LoginURL     string `json:"login_url"`     // open this in a browser
	PollEndpoint string `json:"poll_endpoint"` // where the result appears
	Token        string `json:"token"`
	ServerURL    string `json:"server_url"` // the address the user gave: LoginResult.Server

	hc *http.Client
}

// LoginResult is what a finished flow hands over.
type LoginResult struct {
	Server      string // the address given to BeginLogin, without a trailing slash (not what the server says it is)
	LoginName   string
	AppPassword string
}

// errTransient marks a failure worth waiting out: no connection, a proxy that is down, a rate limit, a captive portal.
var errTransient = errors.New("nextcloud: login flow: the server could not be reached for now")

// loginClient is a copy of hc (or a default client) that follows redirects only within the same host and never from
// https to http, so that the poll token and the app password cannot be sent elsewhere.
func loginClient(hc *http.Client) *http.Client {
	var c http.Client
	if hc != nil {
		c = *hc
	} else {
		c = http.Client{Timeout: 30 * time.Second}
	}
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("nextcloud: login flow: too many redirects")
		}
		if !sameServer(via[0].URL, req.URL) {
			return fmt.Errorf("%w: the login flow was redirected to %s", odraz.ErrBlockedByProxy, req.URL.Host)
		}
		return nil
	}
	return &c
}

// sameServer reports whether b is the server a is: the same host and port (default ports spelled out or not), and
// not plain http where a was https.
func sameServer(a, b *url.URL) bool {
	port := func(u *url.URL) string {
		if p := u.Port(); p != "" {
			return p
		}
		if strings.EqualFold(u.Scheme, "https") {
			return "443"
		}
		return "80"
	}
	if strings.EqualFold(a.Scheme, "https") && !strings.EqualFold(b.Scheme, "https") {
		return false
	}
	return strings.EqualFold(a.Hostname(), b.Hostname()) && port(a) == port(b)
}

// BeginLogin starts a login on the server. appName is shown to the user in the browser and in their device list.
func BeginLogin(ctx context.Context, hc *http.Client, serverURL, appName string) (*LoginFlow, error) {
	su, err := url.Parse(strings.TrimSpace(serverURL))
	if err != nil || (su.Scheme != "http" && su.Scheme != "https") || su.Host == "" {
		return nil, fmt.Errorf("nextcloud: login flow: invalid server URL %q: %w", serverURL, odraz.ErrInvalidPath)
	}
	endpoint, err := url.JoinPath(serverURL, "index.php/login/v2")
	if err != nil {
		return nil, fmt.Errorf("nextcloud: login flow: %w", err)
	}
	var out struct {
		Poll struct {
			Token    string `json:"token"`
			Endpoint string `json:"endpoint"`
		} `json:"poll"`
		Login string `json:"login"`
	}
	status, err := postJSON(ctx, loginClient(hc), endpoint, appName, nil, &out)
	switch {
	case err != nil:
		return nil, err
	case status == http.StatusNotFound:
		return nil, fmt.Errorf("nextcloud: %s offers no browser login (not Nextcloud, or too old): %w", serverURL, odraz.ErrNotFound)
	case status != http.StatusOK:
		return nil, fmt.Errorf("nextcloud: login flow: the server answered HTTP %d", status)
	}
	f := &LoginFlow{LoginURL: out.Login, PollEndpoint: out.Poll.Endpoint, Token: out.Poll.Token, ServerURL: strings.TrimRight(su.String(), "/"), hc: hc}
	if f.Token == "" {
		return nil, errors.New("nextcloud: login flow: the server sent no token")
	}
	for _, u := range []string{f.LoginURL, f.PollEndpoint} {
		pu, err := url.Parse(u)
		if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || !sameServer(su, pu) {
			// not even the path: it holds the token
			return nil, fmt.Errorf("%w: the server's login flow points to %s, not to the server", odraz.ErrBlockedByProxy, hostOf(u))
		}
	}
	return f, nil
}

// Marshal serializes the flow, to be resumed with ResumeLogin.
func (f *LoginFlow) Marshal() ([]byte, error) { return json.Marshal(f) }

// ResumeLogin restores a flow saved with Marshal.
func ResumeLogin(data []byte, hc *http.Client) (*LoginFlow, error) {
	var f LoginFlow
	if err := json.Unmarshal(data, &f); err != nil || f.Token == "" || f.PollEndpoint == "" || f.LoginURL == "" || f.ServerURL == "" {
		return nil, errors.New("nextcloud: invalid saved login")
	}
	f.hc = hc
	return &f, nil
}

// Poll asks once whether the user has finished. ok is false while they have not.
func (f *LoginFlow) Poll(ctx context.Context) (LoginResult, bool, error) {
	var out struct {
		Server      string `json:"server"`
		LoginName   string `json:"loginName"`
		AppPassword string `json:"appPassword"`
	}
	status, err := postJSON(ctx, loginClient(f.hc), f.PollEndpoint, "", url.Values{"token": {f.Token}}, &out)
	switch {
	case err != nil:
		return LoginResult{}, false, err
	case status == http.StatusNotFound:
		return LoginResult{}, false, nil
	case status >= 500 || status == http.StatusTooManyRequests:
		return LoginResult{}, false, fmt.Errorf("%w: HTTP %d", errTransient, status)
	case status != http.StatusOK:
		return LoginResult{}, false, fmt.Errorf("nextcloud: login flow: the server answered HTTP %d", status)
	case out.LoginName == "" || out.AppPassword == "":
		return LoginResult{}, false, errors.New("nextcloud: login flow: the server finished the login without an app password")
	}
	// Not out.Server: behind a proxy that does not rewrite it, the server may name an internal or plain-http address.
	return LoginResult{Server: f.ServerURL, LoginName: out.LoginName, AppPassword: out.AppPassword}, true, nil
}

// Wait polls every interval (a second if zero) until the user has finished, ctx ends or the server answers with
// something that will not get better. A moment without a connection, a proxy that is down, a rate limit or a
// captive portal's page does not end it; if it never recovers, the error returned when ctx ends says what was wrong
// (it still matches ctx.Err()). An untrusted certificate or an unknown host ends it at once.
func (f *LoginFlow) Wait(ctx context.Context, every time.Duration) (LoginResult, error) {
	if every <= 0 {
		every = time.Second
	}
	t := time.NewTicker(every)
	defer t.Stop()
	var last error
	for {
		r, ok, err := f.Poll(ctx)
		if ok {
			return r, nil
		}
		if err != nil && ctx.Err() == nil { // an error caused by ctx ending is not "the last problem"
			if !errors.Is(err, errTransient) && !errors.Is(err, odraz.ErrBlockedByProxy) {
				return LoginResult{}, err
			}
			last = err
		}
		select {
		case <-ctx.Done():
			if last != nil {
				return LoginResult{}, fmt.Errorf("%w (the last problem: %v)", ctx.Err(), last)
			}
			return LoginResult{}, ctx.Err()
		case <-t.C:
		}
	}
}

// postJSON sends a POST (a form when form is set) and decodes a JSON answer of status 200 into out.
func postJSON(ctx context.Context, hc *http.Client, endpoint, userAgent string, form url.Values, out any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, fmt.Errorf("nextcloud: login flow: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	resp, err := hc.Do(req)
	if err != nil {
		switch {
		case ctx.Err() != nil:
			return 0, ctx.Err()
		case errors.Is(err, odraz.ErrBlockedByProxy):
			return 0, err
		case permanent(err):
			return 0, fmt.Errorf("nextcloud: login flow: %w", errors.Unwrap(err))
		}
		return 0, fmt.Errorf("%w: %v", errTransient, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode == http.StatusNotFound {
		return resp.StatusCode, nil // a web server's own HTML 404 means "no Nextcloud here" too
	}
	if isHTMLBody(resp.Header.Get("Content-Type"), body) {
		return 0, fmt.Errorf("%w: %s returned an HTML page", odraz.ErrBlockedByProxy, hostOf(endpoint))
	}
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(body, out); err != nil {
			return 0, fmt.Errorf("nextcloud: login flow: the server's answer is not what Nextcloud sends: %w", odraz.ErrNotFound)
		}
	}
	return resp.StatusCode, nil
}

// hostOf names a URL by its host alone, for messages: the path and query of the login URLs hold the token.
func hostOf(u string) string {
	pu, err := url.Parse(u)
	if err != nil || pu.Host == "" {
		return "(invalid address)"
	}
	return pu.Scheme + "://" + pu.Host
}

// permanent reports a failure that waiting does not cure: a certificate that is not trusted, or a host that does not
// exist.
func permanent(err error) bool {
	var cv *tls.CertificateVerificationError
	var ua x509.UnknownAuthorityError
	var he x509.HostnameError
	var ci x509.CertificateInvalidError
	var dns *net.DNSError
	return errors.As(err, &cv) || errors.As(err, &ua) || errors.As(err, &he) || errors.As(err, &ci) || (errors.As(err, &dns) && dns.IsNotFound)
}

func isHTMLBody(ct string, body []byte) bool {
	if mt, _, err := mime.ParseMediaType(ct); err == nil && (mt == "text/html" || mt == "application/xhtml+xml") {
		return true
	}
	p := strings.ToLower(strings.TrimSpace(string(body[:min(len(body), 64)])))
	return strings.HasPrefix(p, "<!doctype html") || strings.HasPrefix(p, "<html")
}
