package oauth_test

// This package has no other tests, so the process reads the proxy variables first here
// (net/http reads them once per process).

import (
	"context"
	"net/http"
	"testing"

	email "github.com/CharitonMedia/togavsu-email"
	"github.com/CharitonMedia/togavsu-email/internal/oauth"
	"github.com/CharitonMedia/togavsu-email/internal/provider"
	"github.com/CharitonMedia/togavsu-email/internal/testmail"
)

// The module's default HTTP client sends every Gmail and Microsoft call (sign-in, token
// renewal, profile, mail API) through the core's proxy named by HTTPS_PROXY, and keeps
// calls to the core itself direct (NO_PROXY), as the supervisor sets them.
func TestModuleHTTPCallsUseTheCoreProxy(t *testing.T) {
	p := testmail.NewProxy()
	t.Cleanup(p.Close)
	for _, k := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy"} {
		t.Setenv(k, p.URL)
	}
	for _, k := range []string{"NO_PROXY", "no_proxy"} {
		t.Setenv(k, "core,postgres,localhost,127.0.0.1")
	}
	m := email.New(email.Config{Core: "http://core:8080"})
	hc := m.Server.HTTP
	tr, ok := hc.Transport.(*http.Transport)
	if !ok || tr.Proxy == nil {
		t.Fatalf("the module's client has no proxy: %#v", hc.Transport)
	}
	core, _ := http.NewRequest(http.MethodGet, "http://core:8080/api/v1/modules/email/settings", nil)
	if u, err := tr.Proxy(core); err != nil || u != nil {
		t.Fatalf("a core call goes through %v (%v); it should stay direct", u, err)
	}

	ctx := context.Background()
	_, _ = oauth.Profile(ctx, hc, "gmail", "", "token")
	_, _ = oauth.Profile(ctx, hc, "microsoft", "", "token")
	tok := provider.Token{AccessToken: "a", RefreshToken: "r"}
	_, _ = oauth.Refresh(ctx, hc, oauth.For("gmail", "").TokenURL, "id", "secret", tok)
	_, _ = oauth.Refresh(ctx, hc, oauth.For("microsoft", "organizations").TokenURL, "id", "secret", tok)
	for _, prov := range []string{"gmail", "microsoft"} {
		a, err := m.Opener.Factory(ctx, provider.Config{Provider: prov, Address: "clerk@firm.test", Token: &provider.Token{AccessToken: "a"}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.Folders(ctx); err == nil {
			t.Fatalf("%s: the proxy refused, but the call succeeded", prov)
		}
	}
	seen := map[string]bool{}
	for _, target := range p.Targets() {
		seen[target] = true
	}
	for _, want := range []string{"gmail.googleapis.com:443", "graph.microsoft.com:443", "oauth2.googleapis.com:443", "login.microsoftonline.com:443"} {
		if !seen[want] {
			t.Errorf("no CONNECT for %s; the proxy saw %v", want, p.Targets())
		}
	}
}
