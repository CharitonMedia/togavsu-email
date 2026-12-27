package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/CharitonMedia/togavsu-email/internal/coreapi"
)

// These tests cover the module checkpoint's layout findings: a stalled core, one viewer
// per request, error codes, Idempotency-Key, an empty main column, and a New email draft
// kept across a layout change.

// A core that takes the layout read and never answers: the screen still draws in the
// manifest's order, without the setup bar, soon after layoutWait.
func TestLayoutReadIsBounded(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	s := &Server{Core: &coreapi.Client{Base: srv.URL, Token: testToken(t, "module"), HTTP: srv.Client()}}
	start := time.Now()
	sc := s.screen(httptest.NewRequest("GET", "/inbox", nil), testToken(t, "ctx"), pageInbox)
	if took := time.Since(start); took > layoutWait+two*second {
		t.Fatalf("the screen waited %s for a stalled core", took)
	}
	var got, want []string
	for _, side := range []bool{false, true} {
		for _, p := range sc.Column(side) {
			got = append(got, p.ID)
		}
		for _, p := range declaredArrangement(pageInbox).Panels {
			if p.Side == side && !p.Hidden {
				want = append(want, p.ID)
			}
		}
	}
	if sc.live || sc.Bar() != "" || !slices.Equal(got, want) {
		t.Fatalf("stalled core: live %v, drew %v, want %v", sc.live, got, want)
	}
}

// The screen gives the kit the token the page's viewer check verified: with the header
// only, and in place of another token in the address.
func TestScreenUsesVerifiedToken(t *testing.T) {
	c, s := newLayoutAPICore(t)
	raw, _ := json.Marshal(declaredArrangement(pageInbox))
	c.answer = string(raw)
	hdr := httptest.NewRequest("GET", "/inbox?folder=inbox", nil)
	hdr.Header.Set(coreapi.ContextHeader, c.viewTok)
	for name, r := range map[string]*http.Request{
		"header only":                hdr,
		"other token in the address": httptest.NewRequest("GET", "/inbox?context="+url.QueryEscape(testToken(t, "other")), nil),
	} {
		sc := s.screen(r, c.viewTok, pageInbox)
		back, err := url.Parse(sc.v.Back)
		if !sc.live || c.ctxSent != c.viewTok || err != nil || back.Query().Get("context") != c.viewTok || sc.v.Context != c.viewTok {
			t.Errorf("%s: live %v, the layout read or the forms used another token", name, sc.live)
		}
	}
}

// A duplicate setup name on save and on rename is a 409 conflict, not a server failure.
func TestSetupNameConflict(t *testing.T) {
	c, s := newLayoutAPICore(t)
	h := s.Handler()
	c.status = http.StatusConflict
	c.answer = `{"code":"conflict","message":"You already have a setup with that name."}`
	for _, path := range []string{"/api/layouts/inbox/setups", "/api/layouts/inbox/setups/0190e0a0-0000-7000-8000-0000000000aa/rename"} {
		rec := c.send(h, "POST", path, `{"name":"Court day"}`)
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != http.StatusConflict || body["code"] != "conflict" || body["detail"] != "You already have a setup with that name." {
			t.Errorf("%s: %d %v", path, rec.Code, body)
		}
	}
	// A core failure with no code is the module's "unavailable", not "internal".
	c.status, c.answer = http.StatusInternalServerError, `oops`
	if rec := c.send(h, "POST", "/api/layouts/inbox/reset", ""); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("codeless core failure: %d", rec.Code)
	}
}

// verifyCore answers the context check with status; everything else is 404.
func verifyCore(t *testing.T, status int) *Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, status, map[string]any{"code": "synthetic"})
	}))
	t.Cleanup(srv.Close)
	return &Server{Core: &coreapi.Client{Base: srv.URL, Token: testToken(t, "module"), HTTP: srv.Client()}}
}

// A context check that fails because the core is down or failing is the module's
// "unavailable" (503), not a missing sign-in (401); a refused token is still 401.
func TestVerifyOutageIsNotUnauthenticated(t *testing.T) {
	for status, want := range map[int]int{http.StatusInternalServerError: http.StatusServiceUnavailable, http.StatusBadGateway: http.StatusServiceUnavailable,
		http.StatusUnauthorized: http.StatusUnauthorized, http.StatusForbidden: http.StatusUnauthorized} {
		req := httptest.NewRequest("GET", "/api/layouts/inbox", nil)
		req.Header.Set(coreapi.ContextHeader, testToken(t, "ctx"))
		rec := httptest.NewRecorder()
		verifyCore(t, status).Handler().ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("verify %d: answered %d, want %d", status, rec.Code, want)
		}
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	s := &Server{Core: &coreapi.Client{Base: srv.URL, Token: testToken(t, "module"), HTTP: http.DefaultClient}}
	req := httptest.NewRequest("GET", "/api/layouts/inbox", nil)
	req.Header.Set(coreapi.ContextHeader, testToken(t, "ctx"))
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unreachable core: %d", rec.Code)
	}
}

// The caller's Idempotency-Key goes on to the core with each layout write, and
// openapi.json lists it on every layout write.
func TestLayoutIdempotencyKeyPassesThrough(t *testing.T) {
	var sent string
	c, s := newLayoutAPICore(t)
	c.answer = `{"acknowledged":true}`
	base := s.Core.HTTP.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	s.Core.HTTP = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if strings.Contains(r.URL.Path, "/layout-pages/") {
			sent = r.Header.Get(coreapi.IdemHeader)
		}
		return base.RoundTrip(r)
	})}
	key := testToken(t, "key")
	req := httptest.NewRequest("POST", "/api/layouts/inbox/panels/folders/hide", nil)
	req.Header.Set(coreapi.ContextHeader, c.viewTok)
	req.Header.Set(coreapi.IdemHeader, key)
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || sent != key {
		t.Fatalf("%d, key passed: %v", rec.Code, sent == key)
	}
	for path, ops := range loadOpenAPI(t).Paths {
		if !strings.HasPrefix(path, "/api/layouts/") {
			continue
		}
		for method, op := range ops {
			if method == "get" {
				continue
			}
			if !slices.ContainsFunc(op.Parameters, func(p struct {
				Name string `json:"name"`
				In   string `json:"in"`
			}) bool {
				return p.In == "header" && p.Name == coreapi.IdemHeader
			}) {
				t.Errorf("%s %s does not list Idempotency-Key", method, path)
			}
		}
	}
}

// No schema in openapi.json has "required": null, which JSON Schema refuses.
func TestOpenAPIHasNoNullRequired(t *testing.T) {
	var d any
	if err := json.Unmarshal(OpenAPI(), &d); err != nil {
		t.Fatal(err)
	}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, val := range x {
				if k == "required" && val == nil {
					t.Errorf("%s: required is null", path)
				}
				walk(path+"/"+k, val)
			}
		case []any:
			for _, val := range x {
				walk(path, val)
			}
		}
	}
	walk("", d)
}

// With every main panel hidden, the side panels still sit in the side column.
func TestSidePanelsWithEmptyMain(t *testing.T) {
	c, s := newLayoutAPICore(t)
	a := declaredArrangement(pageCompose)
	for i := range a.Panels {
		a.Panels[i].Hidden = a.Panels[i].ID != "recipients"
		a.Panels[i].Side = a.Panels[i].ID == "recipients"
	}
	raw, _ := json.Marshal(a)
	c.answer = string(raw)
	sc := s.screen(httptest.NewRequest("GET", "/compose", nil), c.viewTok, pageCompose)
	var buf bytes.Buffer
	if err := composeTpl.ExecuteTemplate(&buf, "page", map[string]any{"Ctx": c.viewTok, "L": sc, "SendBlocked": sendBlocked(sc)}); err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`<div class="matter-main"></div><div class="matter-side"><section class="card panel" id="panel-recipients"`).MatchString(buf.String()) {
		t.Fatal("the side panel is not in the side column")
	}
}

// draftHarness runs app.js in node against a small stand-in for a New email page in the
// staff frame's sandbox: no same-origin, so touching sessionStorage throws, and no
// modals, so confirm is counted and answers false. It types, changes the layout by a
// panel's form and by Customize, and checks what goes with each change.
const draftHarness = `
const vm = require("vm"), fs = require("fs");
const script = fs.readFileSync(process.argv[2], "utf8");
function el(tag, attrs) {
  const e = Object.assign({ tagName: tag, type: "", name: "", value: "", checked: false, id: "", children: [], submitted: 0,
    getAttribute(n) { return n in this.attrs ? this.attrs[n] : null; }, hasAttribute(n) { return n in this.attrs; },
    setAttribute(n, v) { this.attrs[n] = v; },
    appendChild(c) { this.children.push(c); return c; },
    submit() { this.submitted++; },
    closest(sel) {
      if (this.id && sel.split(",").some((s) => s.trim() === "#" + this.id)) { return this; }
      if (sel.indexOf("[data-keep-link]") >= 0 && this.hasAttribute("data-keep-link")) { return this; }
      return null;
    } }, attrs, { attrs: Object.assign({}, attrs) });
  return e;
}
const listeners = {};
let modals = 0;
// FormData stands in for the browser's: the form's named controls, ticks and marked
// radios only, in the order they sit.
function FormData(form) {
  this.forEach = function (cb) {
    (form.children || []).forEach(function (c) {
      if (!c.name) { return; }
      if ((c.type === "radio" || c.type === "checkbox") && !c.checked) { return; }
      cb(c.value, c.name);
    });
  };
}
const win = { location: { search: "" }, confirm: () => { modals++; return false; }, alert() { modals++; }, open() {} };
Object.defineProperty(win, "sessionStorage", { get() { throw new Error("SecurityError: sandboxed"); } });
Object.defineProperty(win, "localStorage", { get() { throw new Error("SecurityError: sandboxed"); } });
const box = el("div", { id: "layout-keep", "data-page": "compose", "data-where": "reply msg-1 m-1", "data-action": "/m/email/layout/keep" });
const fields = [
  el("input", { "data-keep": "to", value: "client@example.test" }),
  el("textarea", { "data-keep": "body", value: "Signature" }),
  el("input", { "data-keep": "file:f-1", type: "checkbox" }),
  el("input", { "data-keep": "file:f-2", type: "checkbox", checked: true }),
  // A field of a hidden panel, kept from the last change, and a carrier the drawn field wins over.
  el("input", { "data-keep": "bcc", "data-carry": "1", value: "copy@example.test" }),
  el("input", { "data-keep": "body", "data-carry": "1", value: "Old text" }),
];
const csrf = el("input", { name: "csrf", value: "frame-csrf" });
const created = [];
const body = el("body", {});
const doc = { body,
  getElementById: (id) => (id === "layout-keep" ? box : null),
  querySelectorAll: (sel) => (sel === "[data-keep]" ? fields : []),
  querySelector: (sel) => (sel.indexOf("csrf") >= 0 ? csrf : null),
  createElement: (tag) => { const e = el(tag, {}); created.push(e); return e; },
  addEventListener: (type, fn) => { (listeners[type] = listeners[type] || []).push(fn); } };
vm.runInNewContext(script, { window: win, document: doc, URLSearchParams, FormData, fetch() {} });
const fire = (type, target) => { const ev = { target, prevented: false, preventDefault() { this.prevented = true; } }; (listeners[type] || []).forEach((f) => f(ev)); return ev; };
const sent = (form) => Object.fromEntries(form.children.map((c) => [c.name, c.value]));
function check(ok, msg) { if (!ok) { console.error(msg); process.exit(1); } }
// Typed, then a panel's button: the typed fields go with the layout form.
fields[1].value = "Draft text"; fields[2].checked = true; fields[3].checked = false;
const layoutForm = el("form", { action: "/m/email/layout/panel" });
check(!fire("submit", layoutForm).prevented, "a layout change was stopped");
let got = sent(layoutForm);
check(got.keep_page === "compose" && got.keep_where === "reply msg-1 m-1", "the form does not name the screen and email");
check(got["keep.to"] === "client@example.test" && got["keep.body"] === "Draft text", "the typed text did not go with the change");
check(got["keep.file:f-1"] === "1" && got["keep.file:f-2"] === "", "the ticks did not go with the change");
check(got["keep.bcc"] === "copy@example.test", "a hidden panel's kept field did not go on");
// Send is not a layout change: nothing is added to it.
const send = el("form", { action: "/m/email/api/send", id: "compose-form" });
fire("submit", send);
check(send.children.length === 0, "Send carried kept fields");
// Customize is a link: the script sends the fields in a small form, then opens the link.
const customize = el("a", { id: "edit-layout", href: "/m/email/compose?context=ctx-fresh&edit=1" });
const ev = fire("click", customize);
const keep = created.find((c) => c.tagName === "form");
check(ev.prevented && keep && keep.submitted === 1, "Customize did not send the draft first");
got = sent(keep);
check(keep.method === "post" && keep.action === "/m/email/layout/keep", "the keep form goes to the wrong place");
check(got.context === "ctx-fresh" && got.csrf === "frame-csrf" && got.next === customize.attrs.href, "the keep form lacks its sign-in or its way on");
check(got["keep.body"] === "Draft text" && got["keep.bcc"] === "copy@example.test", "the keep form lacks the draft");
// The matter search (E06) reloads the screen with the search and the marked matter;
// the typed fields go with it, and the search's address is where it opens.
const search = el("form", { action: "/m/email/compose", "data-keep-form": "1" });
search.appendChild(el("input", { name: "context", value: "ctx-fresh" }));
search.appendChild(el("input", { name: "kind", value: "quick" }));
search.appendChild(el("input", { name: "matter_q", value: "rivera" }));
search.appendChild(el("input", { name: "matter_id", type: "radio", value: "m-2", checked: true }));
const evSearch = fire("submit", search);
const keepSearch = created.filter((c) => c.tagName === "form").pop();
check(evSearch.prevented && keepSearch && keepSearch.submitted === 1, "the matter search did not send the draft first");
got = sent(keepSearch);
check(keepSearch.action === "/m/email/layout/keep" && keepSearch.method === "post", "the matter search's keep form goes to the wrong place");
check(got.next === "/m/email/compose?context=ctx-fresh&kind=quick&matter_q=rivera&matter_id=m-2", "the search's way on is wrong: " + got.next);
check(got["keep.body"] === "Draft text" && got["keep.bcc"] === "copy@example.test", "the matter search dropped the draft");
// The Change link beside a chosen matter goes the same way.
const change = el("a", { "data-keep-link": "1", href: "/m/email/compose?context=ctx-fresh&kind=quick" });
const evChange = fire("click", change);
const keepChange = created.filter((c) => c.tagName === "form").pop();
check(evChange.prevented && keepChange && keepChange.submitted === 1, "the Change link did not send the draft first");
check(sent(keepChange).next === change.attrs.href, "the Change link's way on is wrong");
check(modals === 0, "the script used a dialog the sandbox blocks");
console.log("ok");
`

// New email keeps what was typed across a layout change (Customize, Done, a setup, a
// panel's buttons) in the staff frame's sandbox, which allows no browser storage and no
// dialogs. Runs the page script in node; skipped where node isn't installed. The module
// side (keeping and drawing back) is TestComposeDraftKeptAcrossLayoutChange.
func TestComposeDraftSurvivesLayoutChange(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	dir := t.TempDir()
	harness, script := filepath.Join(dir, "harness.js"), filepath.Join(dir, "app.js")
	if err := os.WriteFile(harness, []byte(draftHarness), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte(appScript), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(node, harness, script).CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "ok" {
		t.Fatalf("draft harness: %v: %s", err, out)
	}
	if strings.Contains(appScript, "sessionStorage") || strings.Contains(appScript, "confirm(") {
		t.Fatal("app.js uses browser storage or a confirm dialog, which the staff frame blocks")
	}
}

// Files chosen before the Attachments panel was hidden are still sent, so the screen
// names them next to Send.
func TestHiddenAttachmentsNamedNextToSend(t *testing.T) {
	c, s := newLayoutAPICore(t)
	a := declaredArrangement(pageCompose)
	for i := range a.Panels {
		a.Panels[i].Hidden = a.Panels[i].ID == "attach"
	}
	raw, _ := json.Marshal(a)
	c.answer = string(raw)
	sc := s.screen(httptest.NewRequest("GET", "/compose", nil), c.viewTok, pageCompose)
	files := []coreapi.File{{ID: "f-1", Name: "Engagement letter.pdf"}, {ID: "f-2", Name: "Intake.pdf"}}
	var buf bytes.Buffer
	if err := composeTpl.ExecuteTemplate(&buf, "page", map[string]any{"Ctx": c.viewTok, "L": sc, "Files": files, "HiddenFiles": files[:one]}); err != nil {
		t.Fatal(err)
	}
	body := buf.String()
	if !strings.Contains(body, "Attached: Engagement letter.pdf. The Attachments panel is hidden.") ||
		!strings.Contains(body, `<input type="hidden" name="file_ids[]" value="f-1" form="compose-form">`) || strings.Contains(body, `value="f-2" form="compose-form">`) {
		t.Fatal("the chosen files of the hidden panel are not named next to Send, or not sent")
	}
}

// With the waiting list hidden, Defer all says it moves every message in that list, and
// the person ticks a box naming the count before it goes: the sandboxed frame can't show
// a confirm dialog.
func TestDeferAllSaysWhatItMovesWhenListHidden(t *testing.T) {
	c, s := newLayoutAPICore(t)
	draw := func(hidden bool) string {
		a := declaredArrangement(pageUnfiled)
		for i := range a.Panels {
			a.Panels[i].Hidden = hidden && a.Panels[i].ID == "queue"
		}
		raw, _ := json.Marshal(a)
		c.answer = string(raw)
		sc := s.screen(httptest.NewRequest("GET", "/unfiled", nil), c.viewTok, pageUnfiled)
		var buf bytes.Buffer
		if err := unfiledTpl.ExecuteTemplate(&buf, "page", map[string]any{"Ctx": c.viewTok, "L": sc, "Rows": []QueueRow{{ID: "m-1"}, {ID: "m-2"}, {ID: "m-3"}}}); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	if strings.Contains(draw(false), "defer-all-hidden") {
		t.Fatal("the hidden-list note shows with the list shown")
	}
	body := draw(true)
	if !strings.Contains(body, "The Waiting mail list is hidden. Defer all moves all 3 messages in it.") ||
		!strings.Contains(body, `<input type="checkbox" name="confirmed" value="true" required> Yes, defer all 3 waiting messages. They move to the Review-Later folder.`) ||
		strings.Contains(body, "data-confirm") {
		t.Fatal("hidden list: Defer all does not name what it moves, or asks with a dialog")
	}
}

// A core that verifies the viewer, then takes a layout write and never answers: the JSON
// endpoints answer "unavailable" and the layout forms go back to the screen, each soon
// after layoutWait.
func TestLayoutWritesAreBounded(t *testing.T) {
	release := make(chan struct{})
	viewTok := testToken(t, "ctx")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/modules/email/context-tokens/verify" {
			writeJSON(w, http.StatusOK, map[string]any{"viewer_user_id": "user-staff", "roles": []string{"staff"}})
			return
		}
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	s := &Server{Core: &coreapi.Client{Base: srv.URL, Token: testToken(t, "module"), HTTP: srv.Client()}}
	h := s.Handler()
	type result struct {
		name string
		code int
		took time.Duration
		ok   bool
	}
	calls := []func() result{}
	for _, tc := range []struct{ method, path, body string }{
		{"GET", "/api/layouts/compose", ""},
		{"POST", "/api/layouts/compose/panels/attach/hide", ""},
		{"POST", "/api/layouts/compose/setups", `{"name":"Court day"}`},
		{"POST", "/api/layouts/compose/reset", ""},
	} {
		calls = append(calls, func() result {
			req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set(coreapi.ContextHeader, viewTok)
			rec := httptest.NewRecorder()
			start := time.Now()
			h.ServeHTTP(rec, req)
			var body map[string]any
			_ = json.Unmarshal(rec.Body.Bytes(), &body)
			return result{tc.method + " " + tc.path, rec.Code, time.Since(start), rec.Code == http.StatusServiceUnavailable && body["code"] == "unavailable"}
		})
	}
	calls = append(calls, func() result {
		f := url.Values{"context": {viewTok}, "page": {"compose"}, "back": {"/m/email/compose?context=" + viewTok}, "panel": {"attach"}, "op": {"hide"}}
		req := httptest.NewRequest("POST", "/layout/panel", strings.NewReader(f.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		start := time.Now()
		h.ServeHTTP(rec, req)
		loc, _ := url.Parse(rec.Header().Get("Location"))
		return result{"layout form", rec.Code, time.Since(start), rec.Code == http.StatusSeeOther && loc != nil && loc.Path == "/m/email/compose"}
	})
	out := make(chan result, len(calls))
	for _, call := range calls {
		go func() { out <- call() }()
	}
	for range calls {
		r := <-out
		if !r.ok || r.took > layoutWait+two*second {
			t.Errorf("%s on a stalled core: %d after %s", r.name, r.code, r.took)
		}
	}
}

// The core's request limit is neither a missing sign-in nor an outage: 429
// rate_limited, on the context check and on a layout call.
func TestRateLimitedIsItsOwnAnswer(t *testing.T) {
	for _, atVerify := range []bool{true, false} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/modules/email/context-tokens/verify" && !atVerify {
				writeJSON(w, http.StatusOK, map[string]any{"viewer_user_id": "user-staff", "roles": []string{"staff"}})
				return
			}
			w.Header().Set("Retry-After", "7")
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"code": "rate_limited", "message": "rate limit exceeded"})
		}))
		s := &Server{Core: &coreapi.Client{Base: srv.URL, Token: testToken(t, "module"), HTTP: srv.Client()}}
		req := httptest.NewRequest("GET", "/api/layouts/compose", nil)
		req.Header.Set(coreapi.ContextHeader, testToken(t, "ctx"))
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != http.StatusTooManyRequests || body["code"] != "rate_limited" {
			t.Errorf("limited at the context check %v: %d %v", atVerify, rec.Code, body["code"])
		}
		srv.Close()
	}
}
