package email_test

// The JSON calls a bot makes for what the screens show: the compose screen's draft,
// the Outlook add-in manifest, the Inbox counts, and the firm's mail servers. Each is
// checked for a good answer, a missing or unknown context token, and a refused role or
// wall.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu-email/internal/fakecore"
	"github.com/CharitonMedia/togavsu-email/internal/testmail"
)

// refusesWithoutContext checks a call with no context token and one with a token the
// core doesn't know both answer 401.
func (e *env) refusesWithoutContext(method, path string) {
	e.t.Helper()
	if code, b, _ := e.call(method, path, nil, "", nil); code != http.StatusUnauthorized {
		e.t.Fatalf("%s %s with no context token: %d %s", method, path, code, b)
	}
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("X-Togavsu-Context-Token", "ctx-not-a-token")
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	if w.Code != http.StatusUnauthorized {
		e.t.Fatalf("%s %s with an unknown context token: %d %s", method, path, w.Code, w.Body.Bytes())
	}
}

type composeDraft struct {
	Kind    string `json:"kind"`
	ReplyTo string `json:"reply_to"`
	To      string `json:"to"`
	Cc      string `json:"cc"`
	Subject string `json:"subject"`
	Body    string `json:"body"`
	Matter  *struct {
		ID     string `json:"id"`
		Number string `json:"number"`
	} `json:"matter"`
	Files []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"files"`
	Accounts       []account `json:"accounts"`
	IdempotencyKey string    `json:"idempotency_key"`
}

func TestComposeDraftAPI(t *testing.T) {
	e := newEnv(t)
	acct := e.connect(e.attorney, "personal", jordanAddr)
	e.box(jordanAddr).Deliver("INBOX", msg("stranger@unknown.example.test", jordanAddr, "Question", "Can we talk?").Raw())
	e.sync()
	rows := e.rows()
	if len(rows) != 1 {
		t.Fatalf("rows %+v", rows)
	}
	id := rows[0].ID
	file := e.core.AddFile(e.m42, "engagement.pdf", "application/pdf", []byte("%PDF-1.4 x"), e.attorney)

	// A new email on a matter: the client's address and the matter's files.
	var d composeDraft
	e.json(http.StatusOK, http.MethodGet, "/api/compose?matter_id="+e.m42.ID, e.staff, nil, &d)
	if d.Kind != "quick" || d.To != patAddr || d.Matter == nil || d.Matter.ID != e.m42.ID || d.IdempotencyKey == "" || d.ReplyTo != "" {
		t.Fatalf("matter draft: %+v", d)
	}
	if len(d.Files) != 1 || d.Files[0].ID != file.ID {
		t.Fatalf("matter draft files: %+v", d.Files)
	}

	// A reply to the attorney's own message quotes it and offers their account.
	e.json(http.StatusOK, http.MethodGet, "/api/compose?reply_to="+id+"&kind=reply", e.attorney, nil, &d)
	if d.Kind != "reply" || d.ReplyTo != id || d.To != "stranger@unknown.example.test" || d.Subject != "Re: Question" || !strings.Contains(d.Body, "> Can we talk?") {
		t.Fatalf("reply draft: %+v", d)
	}
	if len(d.Accounts) != 1 || d.Accounts[0].ID != acct.ID {
		t.Fatalf("reply draft accounts: %+v", d.Accounts)
	}
	e.json(http.StatusOK, http.MethodGet, "/api/compose?reply_to="+id+"&kind=forward", e.attorney, nil, &d)
	if d.Kind != "forward" || d.To != "" || d.Subject != "Fwd: Question" {
		t.Fatalf("forward draft: %+v", d)
	}

	// The draft sends as it stands.
	var res struct {
		Status string `json:"status"`
	}
	e.json(http.StatusOK, http.MethodPost, "/api/send", e.attorney, map[string]any{"kind": d.Kind, "reply_to": d.ReplyTo, "to": []string{patAddr},
		"subject": d.Subject, "body": d.Body, "idempotency_key": d.IdempotencyKey}, &res)
	if res.Status == "" {
		t.Fatal("send answered no status")
	}

	e.refusesWithoutContext(http.MethodGet, "/api/compose")
	// Another person's personal mail is not found.
	if code, b, _ := e.call(http.MethodGet, "/api/compose?reply_to="+id, e.staff2, "", nil); code != http.StatusNotFound {
		t.Fatalf("reply to another's mail: %d %s", code, b)
	}
	// A client is not staff.
	client := e.core.AddUser("Casey Client", "client")
	if code, b, _ := e.call(http.MethodGet, "/api/compose", client, "", nil); code != http.StatusNotFound {
		t.Fatalf("compose as a client: %d %s", code, b)
	}
	// A walled matter is not found for someone off the wall.
	e.core.Wall(e.m42, e.attorney)
	if code, b, _ := e.call(http.MethodGet, "/api/compose?matter_id="+e.m42.ID, e.staff, "", nil); code != http.StatusNotFound {
		t.Fatalf("compose on a walled matter: %d %s", code, b)
	}
	e.json(http.StatusOK, http.MethodGet, "/api/compose?matter_id="+e.m42.ID, e.attorney, nil, &d)
}

func TestOutlookAddinManifestAPI(t *testing.T) {
	e := newEnv(t)
	code, b, h := e.call(http.MethodGet, "/api/outlook-addin/manifest.xml", e.admin, "", nil)
	if code != http.StatusOK || !strings.HasPrefix(h.Get("Content-Type"), "application/xml") || !strings.Contains(string(b), "<OfficeApp") {
		t.Fatalf("manifest as admin: %d %q %.200s", code, h.Get("Content-Type"), b)
	}
	e.refusesWithoutContext(http.MethodGet, "/api/outlook-addin/manifest.xml")
	for _, u := range []*fakecore.User{e.attorney, e.staff} {
		if code, b, _ := e.call(http.MethodGet, "/api/outlook-addin/manifest.xml", u, "", nil); code != http.StatusNotFound || !strings.Contains(string(b), `"not_found"`) {
			t.Fatalf("manifest as %s: %d %s", u.ID, code, b)
		}
	}
}

func TestInboxAPICounts(t *testing.T) {
	e := newEnv(t)
	var got struct {
		Data        []json.RawMessage `json:"data"`
		Unread      int               `json:"unread"`
		HasAccounts bool              `json:"has_accounts"`
	}
	e.json(http.StatusOK, http.MethodGet, "/api/inbox", e.attorney, nil, &got)
	if got.HasAccounts || got.Unread != 0 || len(got.Data) != 0 {
		t.Fatalf("no account: %+v", got)
	}
	e.connect(e.attorney, "personal", jordanAddr)
	e.box(jordanAddr).Deliver("INBOX", msg("stranger@unknown.example.test", jordanAddr, "One", "x").Raw())
	e.box(jordanAddr).Deliver("INBOX", msg("stranger@unknown.example.test", jordanAddr, "Two", "y").Raw())
	e.sync()
	e.json(http.StatusOK, http.MethodGet, "/api/inbox", e.attorney, nil, &got)
	if !got.HasAccounts || got.Unread != 2 || len(got.Data) != 2 {
		t.Fatalf("two unread: unread %d, has %v, rows %d", got.Unread, got.HasAccounts, len(got.Data))
	}
	// Someone else sees none of it.
	e.json(http.StatusOK, http.MethodGet, "/api/inbox", e.staff, nil, &got)
	if got.HasAccounts || got.Unread != 0 || len(got.Data) != 0 {
		t.Fatalf("staff sees another's inbox: %+v", got)
	}
	e.refusesWithoutContext(http.MethodGet, "/api/inbox")
	client := e.core.AddUser("Casey Client", "client")
	if code, b, _ := e.call(http.MethodGet, "/api/inbox", client, "", nil); code != http.StatusNotFound {
		t.Fatalf("inbox as a client: %d %s", code, b)
	}
}

func TestAccountsAPIMailServers(t *testing.T) {
	e := newEnv(t)
	type servers struct {
		IMAP *struct {
			Host     string `json:"host"`
			Port     int    `json:"port"`
			Security string `json:"security"`
		} `json:"imap"`
		SMTP *struct {
			Host string `json:"host"`
			Port int    `json:"port"`
		} `json:"smtp"`
		Problem string `json:"problem"`
	}
	var got struct {
		Data        []account `json:"data"`
		MailServers servers   `json:"mail_servers"`
	}
	e.json(http.StatusOK, http.MethodGet, "/api/accounts", e.staff, nil, &got)
	ms := got.MailServers
	if ms.Problem != "" || ms.IMAP == nil || ms.IMAP.Host != testmail.Loopback || ms.IMAP.Port != 993 || ms.IMAP.Security != "tls" ||
		ms.SMTP == nil || ms.SMTP.Port != 587 {
		t.Fatalf("mail servers: %+v", ms)
	}
	e.core.Settings["smtp_host"] = ""
	got.MailServers = servers{}
	e.json(http.StatusOK, http.MethodGet, "/api/accounts", e.staff, nil, &got)
	if !strings.Contains(got.MailServers.Problem, "smtp_host") || got.MailServers.SMTP != nil {
		t.Fatalf("missing SMTP server: %+v", got.MailServers)
	}
	e.refusesWithoutContext(http.MethodGet, "/api/accounts")
	client := e.core.AddUser("Casey Client", "client")
	if code, b, _ := e.call(http.MethodGet, "/api/accounts", client, "", nil); code != http.StatusNotFound {
		t.Fatalf("accounts as a client: %d %s", code, b)
	}
}
