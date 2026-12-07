package email_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu-email/internal/store"
	"github.com/CharitonMedia/togavsu-email/internal/testmail"
)

func imapBody(address string, fields map[string]any) map[string]any {
	b := map[string]any{"role": "personal", "address": address, "provider": "imap", "login": address, "password": "pw-" + randomHex(8)}
	for k, v := range fields {
		b[k] = v
	}
	return b
}

// An IMAP/SMTP account uses the firm's admin-set mail server (imap_host, smtp_host): an
// empty setting or another host is refused with a message naming the setting, the
// hosts and ports default to the setting's, and a LAN address with a port is accepted.
func TestIMAPAccountsUseTheFirmMailServer(t *testing.T) {
	e := newEnv(t)
	connect := func(address string, fields map[string]any) (int, store.Account, string) {
		t.Helper()
		code, b, _ := e.call(http.MethodPost, "/api/accounts", e.staff, "", imapBody(address, fields))
		var a store.Account
		json.Unmarshal(b, &a)
		var problem struct {
			Detail string `json:"detail"`
		}
		if json.Unmarshal(b, &problem) == nil && problem.Detail != "" {
			return code, a, problem.Detail
		}
		return code, a, string(b)
	}

	e.core.Settings["imap_host"] = ""
	if code, _, b := connect("sam@"+firmDomain, nil); code != http.StatusConflict || !strings.Contains(b, "IMAP server setting (imap_host)") {
		t.Fatalf("empty imap_host: %d %s", code, b)
	}
	if _, b, _ := e.call(http.MethodGet, "/accounts", e.staff, "", nil); !strings.Contains(string(b), "imap_host") || strings.Contains(string(b), `action="/m/email/api/accounts"`) {
		t.Fatalf("accounts page with no server: %s", b)
	}
	e.core.Settings["imap_host"] = testmail.Loopback

	for _, c := range []struct {
		fields map[string]any
		want   string
	}{
		{map[string]any{"imap_host": "imap.elsewhere.example"}, `is not the firm's IMAP server "127.0.0.1"`},
		{map[string]any{"smtp_host": "192.168.1.11"}, `is not the firm's SMTP server "127.0.0.1"`},
		{map[string]any{"imap_port": 2993}, "993, 143"},
	} {
		if code, _, b := connect("sam@"+firmDomain, c.fields); code != http.StatusBadRequest || !strings.Contains(b, c.want) {
			t.Fatalf("%v: %d %s", c.fields, code, b)
		}
	}
	if n := e.count(`SELECT count(*) FROM accounts`); n != 0 {
		t.Fatalf("%d accounts stored after refusals", n)
	}

	// No host given: the setting's, with the usual ports and security.
	code, a, b := connect("sam@"+firmDomain, nil)
	if code != http.StatusCreated || a.IMAPHost != testmail.Loopback || a.IMAPPort != 993 || a.IMAPSecurity != "tls" ||
		a.SMTPHost != testmail.Loopback || a.SMTPPort != 587 || a.SMTPSecurity != "starttls" || a.Status != "connected" {
		t.Fatalf("defaults: %d %s", code, b)
	}
	if _, b, _ := e.call(http.MethodGet, "/accounts", e.staff, "", nil); !strings.Contains(string(b), `name="imap_host" value="127.0.0.1" readonly`) {
		t.Fatalf("accounts page: %s", b)
	}

	// A firm LAN server with its port in the setting; any case and spacing matches.
	e.core.Settings["imap_host"], e.core.Settings["smtp_host"] = "192.168.1.10:143", "Mail.Firm.Example:465"
	code, a, b = connect("robin@"+firmDomain, map[string]any{"smtp_host": " mail.firm.example "})
	if code != http.StatusCreated || a.IMAPHost != "192.168.1.10" || a.IMAPPort != 143 || a.IMAPSecurity != "starttls" ||
		a.SMTPHost != "mail.firm.example" || a.SMTPPort != 465 || a.SMTPSecurity != "tls" {
		t.Fatalf("LAN server: %d %s", code, b)
	}
}

// A stored account keeps working while its host matches the setting; once the admin
// names another server, its sync fails with a message naming the setting, and it
// recovers when they match again.
func TestStoredAccountNeedsTheFirmMailServer(t *testing.T) {
	e := newEnv(t)
	a := e.connect(e.admin, "filing", filingAddr)
	e.box(filingAddr).Deliver("INBOX", msg(patAddr, filingAddr, "One", "x").Raw())
	e.sync()
	e.filedTo(t, e.m42.ID, "")

	e.core.Settings["imap_host"] = "192.168.1.10"
	e.sync()
	got, err := e.m.Store.Account(context.Background(), a.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "error" || !strings.Contains(got.LastError, `"127.0.0.1" is not the firm's IMAP server "192.168.1.10"`) ||
		!strings.Contains(got.LastError, "imap_host") {
		t.Fatalf("mismatched host: %s %q", got.Status, got.LastError)
	}

	e.core.Settings["imap_host"] = " " + strings.ToUpper(testmail.Loopback) + " "
	e.sync()
	if got, _ = e.m.Store.Account(context.Background(), a.ID); got.Status != "connected" {
		t.Fatalf("matching again: %s %q", got.Status, got.LastError)
	}
}

// Frame pages put the core's frame CSRF token (X-Togavsu-Session-CSRF) in a hidden csrf
// field of every POST form, and never in a URL or a GET form.
func TestPagesCarryTheFrameCSRFToken(t *testing.T) {
	e := newEnv(t)
	e.connect(e.admin, "filing", filingAddr)
	e.box(filingAddr).Deliver("INBOX", msg("stranger@else.example.test", filingAddr, "Unknown sender", "x").Raw())
	e.sync()
	const tok = "frame-token-<&>"
	for _, p := range []string{"/accounts", "/compose", "/unfiled"} {
		req := httptest.NewRequest(http.MethodGet, p, nil)
		req.Header.Set("X-Togavsu-Context-Token", e.core.ContextFor(e.admin, ""))
		req.Header.Set("X-Togavsu-Session-CSRF", tok)
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, req)
		b := w.Body.String()
		posts := strings.Count(b, `method="post"`)
		if w.Code != http.StatusOK || posts == 0 || strings.Count(b, `name="csrf" value="frame-token-&lt;&amp;&gt;"`) != posts {
			t.Fatalf("%s: %d, %d POST forms: %s", p, w.Code, posts, b)
		}
		if strings.Contains(b, "csrf=") || strings.Contains(b, "frame-token-%") {
			t.Fatalf("%s puts the token in a URL: %s", p, b)
		}
	}
}
