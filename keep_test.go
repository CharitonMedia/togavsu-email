package email_test

import (
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu-email/internal/fakecore"
)

// These tests cover keeping what was typed across a layout change, as the sandboxed
// staff frame sends it: the typed fields go with the layout post, the module keeps them
// for that viewer, and the screen draws them back once.

var keepWhereAttr = regexp.MustCompile(`id="layout-keep" hidden data-page="([a-z]+)" data-where="([^"]*)"`)

// formPost posts a browser form to the module, as the frame sends it.
func (e *env) formPost(path string, f url.Values) *httptest.ResponseRecorder {
	e.t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(f.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	return w
}

// open draws a screen as u with tok and answers its body.
func (e *env) open(path, tok string) string {
	e.t.Helper()
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	req := httptest.NewRequest(http.MethodGet, path+sep+"context="+url.QueryEscape(tok), nil)
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		e.t.Fatalf("GET %s: %d", path, w.Code)
	}
	return w.Body.String()
}

// keepBox reads the page and email a screen's kept fields belong to.
func keepBox(t *testing.T, body string) (page, where string) {
	t.Helper()
	m := keepWhereAttr.FindStringSubmatch(body)
	if m == nil {
		t.Fatal("the screen draws no keep box")
	}
	return m[1], html.UnescapeString(m[2])
}

// A New email typed and then left by Customize (a link, sent through /layout/keep) or by
// a panel button (a layout form) opens again with what was typed, once, for that viewer
// only; a hidden panel's field comes back as a carrier for the next change.
func TestComposeDraftKeptAcrossLayoutChange(t *testing.T) {
	e := newEnv(t)
	tok := e.core.ContextFor(e.staff, "")
	page, where := keepBox(t, e.open("/compose", tok))
	if page != "compose" {
		t.Fatalf("keep box page %q", page)
	}
	typed := url.Values{"keep_page": {page}, "keep_where": {where}, "keep.to": {"someone@client.example.test"}, "keep.cc": {""},
		"keep.bcc": {"copy@firm.example.test"}, "keep.subject": {"Draft subject"}, "keep.body": {"Draft body text"}}
	f := url.Values{"context": {tok}, "next": {"/m/email/compose?context=" + url.QueryEscape(tok) + "&edit=1"}}
	for k, v := range typed {
		f[k] = v
	}
	w := e.formPost("/layout/keep", f)
	loc, _ := url.Parse(w.Header().Get("Location"))
	if w.Code != http.StatusSeeOther || loc == nil || loc.Path != "/m/email/compose" || loc.Query().Get("edit") != "1" || loc.Query().Get("context") != tok {
		t.Fatalf("keep: %d to %v (edit kept: %v)", w.Code, loc != nil && loc.Path == "/m/email/compose", loc != nil && loc.Query().Get("edit") == "1")
	}
	// Someone else opening New email doesn't get it.
	if body := e.open("/compose", e.core.ContextFor(e.staff2, "")); strings.Contains(body, "Draft body text") {
		t.Fatal("another person's draft came back")
	}
	body := e.open("/compose", tok)
	for _, want := range []string{`value="someone@client.example.test"`, `value="copy@firm.example.test"`, `value="Draft subject"`, ">Draft body text</textarea>"} {
		if !strings.Contains(body, want) {
			t.Errorf("the draft did not come back: missing %s", want)
		}
	}
	if !strings.Contains(body, `data-keep="body" data-carry="1" value="Draft body text"`) {
		t.Error("the kept values are not carried for the next change")
	}
	if strings.Contains(e.open("/compose", tok), "Draft body text") {
		t.Fatal("the draft came back a second time")
	}

	// A panel's button (a layout form) keeps the draft the same way, even when the core
	// can't make the change (this suite's fake core has no layout API).
	f = url.Values{"context": {tok}, "page": {"compose"}, "panel": {"recipients"}, "op": {"hide"}, "edit": {"1"},
		"back": {"/m/email/compose?context=" + url.QueryEscape(tok) + "&edit=1"}}
	for k, v := range typed {
		f[k] = v
	}
	if w := e.formPost("/layout/panel", f); w.Code != http.StatusSeeOther {
		t.Fatalf("layout form: %d", w.Code)
	}
	if !strings.Contains(e.open("/compose", tok), ">Draft body text</textarea>") {
		t.Fatal("a layout form dropped the draft")
	}
	// Another email does not take this draft.
	f.Set("keep_where", "reply someone-else ")
	e.formPost("/layout/panel", f)
	if strings.Contains(e.open("/compose", tok), "Draft body text") {
		t.Fatal("a draft came back on another email")
	}
}

// The keep post goes back only to a module screen, with the checked token, and a post
// whose context the core refuses keeps nothing.
func TestKeepPostChecksWhereItGoes(t *testing.T) {
	e := newEnv(t)
	tok := e.core.ContextFor(e.staff, "")
	for _, next := range []string{"https://elsewhere.example.test/m/email/compose", "//elsewhere.example.test/x", "/m/email/../admin", "/m/email/api/send", "/other/compose"} {
		w := e.formPost("/layout/keep", url.Values{"context": {tok}, "next": {next}})
		loc, _ := url.Parse(w.Header().Get("Location"))
		if w.Code != http.StatusSeeOther || loc == nil || loc.Host != "" || loc.Path != "/m/email/inbox" {
			t.Errorf("next %q: %d, went to a page other than the inbox", next, w.Code)
		}
	}
	page, where := keepBox(t, e.open("/compose", tok))
	refused := fakecoreRandom(t)
	w := e.formPost("/layout/keep", url.Values{"context": {refused}, "next": {"/m/email/compose"}, "keep_page": {page}, "keep_where": {where}, "keep.body": {"Draft body text"}})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("refused token: %d", w.Code)
	}
	if strings.Contains(e.open("/compose", tok), "Draft body text") {
		t.Fatal("a refused post kept a draft")
	}
}

// fakecoreRandom is a context token the fake core never issued.
func fakecoreRandom(t *testing.T) string {
	t.Helper()
	return "ctx-" + randomHex(16)
}

// File email: an attorney who ticks Attorney only for a matter and then changes the
// layout finds it still ticked for that message and matter, and only that matter.
func TestFileAttorneyOnlyKeptAcrossLayoutChange(t *testing.T) {
	e := newEnv(t)
	e.connect(e.admin, "filing", filingAddr)
	e.box(filingAddr).Deliver("INBOX", msg("stranger@else.example.test", filingAddr, "Hello there", "x").Raw())
	e.sync()
	r := e.queued(t, "")
	other := e.core.AddMatter("2026-0043", "Rivera trust", "open", "")
	tok := e.core.ContextFor(e.attorney, "")
	path := "/file/" + r.ID + "?q=Rivera"
	body := e.open(path, tok)
	page, where := keepBox(t, body)
	if page != "file" || where != r.ID {
		t.Fatalf("keep box %q %v", page, where == r.ID)
	}
	box := func(m *fakecore.Matter) string { return `data-keep="attorney_only:` + m.ID + `"` }
	if !strings.Contains(body, box(e.m42)) || !strings.Contains(body, box(other)) || strings.Contains(body, box(e.m42)+" checked") {
		t.Fatal("the file dialog does not draw both matters unticked")
	}
	f := url.Values{"context": {tok}, "page": {"file"}, "panel": {"find"}, "op": {"main"}, "edit": {"1"},
		"back": {"/m/email" + path + "&context=" + url.QueryEscape(tok)}, "keep_page": {page}, "keep_where": {where},
		"keep.attorney_only:" + e.m42.ID: {"1"}, "keep.attorney_only:" + other.ID: {""}}
	if w := e.formPost("/layout/panel", f); w.Code != http.StatusSeeOther {
		t.Fatalf("layout form: %d", w.Code)
	}
	body = e.open(path, tok)
	if !strings.Contains(body, box(e.m42)+" checked") || strings.Contains(body, box(other)+" checked") {
		t.Fatalf("after the layout change: ticked for the matter %v, for the other %v", strings.Contains(body, box(e.m42)+" checked"), strings.Contains(body, box(other)+" checked"))
	}
}
