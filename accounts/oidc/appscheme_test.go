package oidc_test

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	odraz "github.com/odrazdotxyz/odraz-go-sdk"
	"github.com/odrazdotxyz/odraz-go-sdk/accounts/oidc"
)

// A phone app has no loopback address: its redirect is an address of its own scheme that the system hands back to
// the app (RFC 8252 section 7.1). These pin that the SDK treats it like any other redirect.
const appRedirect = "xyz.odraz.ogram:/oauth2redirect"

func appIdP(t *testing.T) *fakeIdP {
	f := newFakeIdP(t)
	f.Redirect = appRedirect
	return f
}

func TestAppSchemeRedirect(t *testing.T) {
	f := appIdP(t)
	sess, err := oidc.Begin(ctx, nil, f.URL, cfg(f))
	if err != nil {
		t.Fatal(err)
	}
	if u, _ := url.Parse(sess.AuthorizationURL); u.Query().Get("redirect_uri") != appRedirect {
		t.Errorf("authorization URL = %s", sess.AuthorizationURL)
	}
	cb := browse(t, sess.AuthorizationURL)
	if !strings.HasPrefix(cb, appRedirect+"?code=") {
		t.Fatalf("the provider sent the browser to %q", cb)
	}
	toks, err := sess.Complete(ctx, cb)
	if err != nil || toks.AccessToken == "" || toks.RefreshToken == "" {
		t.Fatalf("tokens = %+v, err %v", toks, err)
	}
}

func TestAppSchemeSurvivesSuspension(t *testing.T) {
	f := appIdP(t)
	sess, _ := oidc.Begin(ctx, nil, f.URL, cfg(f))
	saved, err := sess.Marshal() // the app is suspended while the user is in the browser
	if err != nil {
		t.Fatal(err)
	}
	cb := browse(t, sess.AuthorizationURL)
	restored, err := oidc.Resume(saved, nil)
	if err != nil {
		t.Fatal(err)
	}
	if toks, err := restored.Complete(ctx, cb); err != nil || toks.AccessToken == "" {
		t.Errorf("resumed: %+v %v", toks, err)
	}
}

func TestAppSchemeRefusals(t *testing.T) {
	f := appIdP(t)
	sess, _ := oidc.Begin(ctx, nil, f.URL, cfg(f))
	before := f.tokenCalls()
	for name, cb := range map[string]string{
		"denied":      appRedirect + "?error=access_denied&error_description=no&state=" + sess.State,
		"wrong state": appRedirect + "?code=code-1&state=someone-elses",
		"no code":     appRedirect + "?state=" + sess.State,
		"no state":    appRedirect + "?code=code-1",
	} {
		if _, err := sess.Complete(ctx, cb); !errors.Is(err, odraz.ErrAuth) {
			t.Errorf("%s: %v, want ErrAuth", name, err)
		}
	}
	if n := f.tokenCalls() - before; n != 0 {
		t.Errorf("the token endpoint was called %d times for refused callbacks", n)
	}
}
