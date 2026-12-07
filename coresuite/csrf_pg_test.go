package coresuite_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"

	email "github.com/CharitonMedia/togavsu-email"
)

// A signed-in frame write needs the frame's own CSRF token: the core refuses one with
// its core-wide token or none, and lets one through with the token the module's page
// carries in its hidden csrf field, as a header or as that form field.
func TestFrameWritesCarryTheFrameCSRFToken(t *testing.T) {
	k := newCore(t)
	page := "/m/" + email.ID + "/api/prefs?context=" + url.QueryEscape(k.token(coretest.Staff, ""))
	body := map[string]any{"notify_unfiled": true, "signature_text": "Sam"}
	for name, hdr := range map[string][]string{"core-wide token": nil, "no token": {"X-CSRF-Token", ""}} {
		if r := k.user(coretest.Staff).Do(http.MethodPost, page, body, hdr...); r.Code != http.StatusForbidden || !strings.Contains(r.Body, "csrf_required") {
			t.Fatalf("%s: %d %s", name, r.Code, r.Body)
		}
	}
	tok := k.frameCSRF(coretest.Staff)
	if r := k.user(coretest.Staff).Do(http.MethodPost, page, body, "X-CSRF-Token", tok); r.Code != http.StatusOK {
		t.Fatalf("frame token header: %d %s", r.Code, r.Body)
	}
	form := url.Values{"notify_unfiled": {"true"}, "signature_text": {"Sam"}, "csrf": {tok}}
	if r := k.user(coretest.Staff).Do(http.MethodPost, page, form, "X-CSRF-Token", ""); r.Code != http.StatusOK && r.Code != http.StatusSeeOther && r.Code != http.StatusFound {
		t.Fatalf("frame token form field: %d %s", r.Code, r.Body)
	}
	// Another user's frame token is refused.
	if r := k.user(coretest.Attorney).Do(http.MethodPost, "/m/"+email.ID+"/api/prefs?context="+url.QueryEscape(k.token(coretest.Attorney, "")),
		body, "X-CSRF-Token", tok); r.Code != http.StatusForbidden {
		t.Fatalf("another session's token: %d %s", r.Code, r.Body)
	}
}
