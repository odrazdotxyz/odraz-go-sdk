package nextcloud

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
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
// suspended) and restored with ResumeLogin. It holds no secret: the token only identifies the attempt.
type LoginFlow struct {
	LoginURL     string `json:"login_url"`     // open this in a browser
	PollEndpoint string `json:"poll_endpoint"` // where the result appears
	Token        string `json:"token"`

	hc *http.Client
}

// LoginResult is what a finished flow hands over.
type LoginResult struct {
	Server      string // the server's address, without a trailing slash
	LoginName   string
	AppPassword string
}

var errTransport = errors.New("nextcloud: login flow: the server could not be reached")

func loginClient(hc *http.Client) *http.Client {
	if hc != nil {
		return hc
	}
	return &http.Client{Timeout: 30 * time.Second}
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
	f := &LoginFlow{LoginURL: out.Login, PollEndpoint: out.Poll.Endpoint, Token: out.Poll.Token, hc: hc}
	if f.Token == "" {
		return nil, errors.New("nextcloud: login flow: the server sent no token")
	}
	for _, u := range []string{f.LoginURL, f.PollEndpoint} {
		pu, err := url.Parse(u)
		if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || !strings.EqualFold(pu.Host, su.Host) {
			return nil, fmt.Errorf("%w: the login flow points to %q, not to the server", odraz.ErrBlockedByProxy, redactURL(u))
		}
	}
	return f, nil
}

// Marshal serializes the flow, to be resumed with ResumeLogin.
func (f *LoginFlow) Marshal() ([]byte, error) { return json.Marshal(f) }

// ResumeLogin restores a flow saved with Marshal.
func ResumeLogin(data []byte, hc *http.Client) (*LoginFlow, error) {
	var f LoginFlow
	if err := json.Unmarshal(data, &f); err != nil || f.Token == "" || f.PollEndpoint == "" || f.LoginURL == "" {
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
	case status != http.StatusOK:
		return LoginResult{}, false, fmt.Errorf("nextcloud: login flow: the server answered HTTP %d", status)
	case out.LoginName == "" || out.AppPassword == "":
		return LoginResult{}, false, errors.New("nextcloud: login flow: the server finished the login without an app password")
	}
	return LoginResult{Server: strings.TrimRight(out.Server, "/"), LoginName: out.LoginName, AppPassword: out.AppPassword}, true, nil
}

// Wait polls every interval (a second if zero) until the user has finished, ctx ends (its error is returned) or the
// server answers with a failure. A moment without a connection, as on a phone, does not end it.
func (f *LoginFlow) Wait(ctx context.Context, every time.Duration) (LoginResult, error) {
	if every <= 0 {
		every = time.Second
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		r, ok, err := f.Poll(ctx)
		switch {
		case ok:
			return r, nil
		case err != nil && !errors.Is(err, errTransport):
			return LoginResult{}, err
		}
		select {
		case <-ctx.Done():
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
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		return 0, fmt.Errorf("%w: %v", errTransport, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if isHTMLBody(resp.Header.Get("Content-Type"), body) {
		return 0, fmt.Errorf("%w: %s returned an HTML page", odraz.ErrBlockedByProxy, redactURL(endpoint))
	}
	if resp.StatusCode == http.StatusOK {
		if err := json.Unmarshal(body, out); err != nil {
			return 0, fmt.Errorf("nextcloud: login flow: the server's answer is not what Nextcloud sends: %w", odraz.ErrNotFound)
		}
	}
	return resp.StatusCode, nil
}

// redactURL keeps scheme, host and path of a URL in a message, never its query or user info.
func redactURL(u string) string {
	pu, err := url.Parse(u)
	if err != nil {
		return "(invalid address)"
	}
	return pu.Scheme + "://" + pu.Host + pu.Path
}

func isHTMLBody(ct string, body []byte) bool {
	if mt, _, err := mime.ParseMediaType(ct); err == nil && (mt == "text/html" || mt == "application/xhtml+xml") {
		return true
	}
	p := strings.ToLower(strings.TrimSpace(string(body[:min(len(body), 64)])))
	return strings.HasPrefix(p, "<!doctype html") || strings.HasPrefix(p, "<html")
}
