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

// draftHarness runs app.js against a small stand-in for the page, in node: it types in
// New email, changes the layout, opens the page again, and checks the draft came back.
const draftHarness = `
const vm = require("vm"), fs = require("fs");
const script = fs.readFileSync(process.argv[2], "utf8");
function el(attrs) {
  return Object.assign({ type: "", name: "", value: "", checked: false, id: "", dataset: {},
    getAttribute(n) { return n in this.attrs ? this.attrs[n] : null; }, hasAttribute(n) { return n in this.attrs; },
    closest(sel) { return this.id && sel.split(",").some((s) => s.trim() === "#" + this.id) ? this : null; } }, attrs, { attrs });
}
function store() {
  const m = {};
  return { getItem: (k) => (k in m ? m[k] : null), setItem: (k, v) => { m[k] = String(v); }, removeItem: (k) => { delete m[k]; }, m };
}
// page builds one New email page, as the server draws it, and runs the script on it.
function page(storage, where, opts) {
  opts = opts || {};
  const listeners = {};
  const form = el({ id: "compose-form", "data-draft": where });
  const fields = [el({ name: "to", value: "client@example.test", form: "compose-form" }), el({ name: "body", value: "Signature", form: "compose-form" }),
    el({ name: "file_ids[]", value: "f-1", type: "checkbox", form: "compose-form" })];
  if (opts.bcc) fields.push(el({ name: "bcc", value: "", form: "compose-form" }));
  const layoutForm = el({ action: "/m/email/layout/panel" });
  const done = el({ id: "edit-done" });
  let asked = 0;
  const win = { location: { search: "" }, confirm: () => { asked++; return !!opts.confirm; }, alert() {}, open() {} };
  Object.defineProperty(win, "sessionStorage", { get() { if (!storage) throw new Error("denied"); return storage; } });
  const doc = { getElementById: (id) => (id === "compose-form" ? form : null),
    querySelectorAll: (sel) => (sel.indexOf("compose-form") >= 0 ? fields : []), querySelector: () => null,
    addEventListener: (type, fn) => { (listeners[type] = listeners[type] || []).push(fn); } };
  vm.runInNewContext(script, { window: win, document: doc, URLSearchParams, fetch() {} });
  const fire = (type, target) => { const ev = { target, prevented: false, preventDefault() { this.prevented = true; } }; (listeners[type] || []).forEach((f) => f(ev)); return ev; };
  const get = (name) => fields.find((f) => f.name === name);
  return { fire, get, form, layoutForm, done, asked: () => asked };
}
function check(ok, msg) { if (!ok) { console.error(msg); process.exit(1); } }
const s = store(), where = "reply msg-1 m-1";
// Typed, then a panel button: the draft is kept and comes back on the next page.
let p = page(s, where, { bcc: true });
p.get("body").value = "Draft text"; p.get("file_ids[]").checked = true; p.get("bcc").value = "copy@example.test";
check(!p.fire("submit", p.layoutForm).prevented, "a layout change was stopped");
check(s.m["togavsu-email-draft"], "nothing was kept");
// The Bcc field's panel is hidden on the next page: its value stays kept.
p = page(s, where);
check(p.get("body").value === "Draft text" && p.get("file_ids[]").checked === true, "the draft did not come back");
check(!s.m["togavsu-email-draft"], "the kept draft was not taken off on load");
p.fire("click", p.done);
p = page(s, where, { bcc: true });
check(p.get("bcc").value === "copy@example.test" && p.get("body").value === "Draft text", "a hidden panel's field was lost");
// Another email does not take this draft.
p.fire("click", p.done);
p = page(s, "quick  ");
check(p.get("body").value === "Signature", "a draft came back on another email");
// Send clears the draft.
p = page(s, where);
s.setItem("togavsu-email-draft", JSON.stringify({ where: where, values: { body: "Old" } }));
p.fire("submit", p.form);
check(!s.m["togavsu-email-draft"], "Send left the draft kept");
// An unchanged page keeps nothing.
p = page(s, "quick  ");
p.fire("click", p.done);
check(!s.m["togavsu-email-draft"], "an unchanged page kept a draft");
// No storage: a changed draft asks first, and No stays on the page.
p = page(null, where);
p.fire("click", p.done);
check(p.asked() === 0, "asked with nothing typed");
p.get("body").value = "Draft text";
check(p.fire("click", p.done).prevented && p.asked() === 1, "did not ask before dropping the draft");
p = page(null, where, { confirm: true });
p.get("to").value = "other@example.test";
check(!p.fire("submit", p.layoutForm).prevented, "Yes did not change the layout");
console.log("ok");
`

// New email keeps what was typed across a layout change (Customize, Done, a setup, a
// panel's buttons), and asks first where the browser allows no storage. Runs the page
// script in node; skipped where node isn't installed.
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
	// The page names the email the draft belongs to.
	c, s := newLayoutAPICore(t)
	raw, _ := json.Marshal(declaredArrangement(pageCompose))
	c.answer = string(raw)
	sc := s.screen(httptest.NewRequest("GET", "/compose", nil), c.viewTok, pageCompose)
	var buf bytes.Buffer
	if err := composeTpl.ExecuteTemplate(&buf, "page", map[string]any{"Ctx": c.viewTok, "L": sc, "Kind": "reply", "ReplyTo": "msg-1"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `id="compose-form" data-draft="reply msg-1 "`) {
		t.Fatal("the compose form does not name its draft")
	}
}

// With the waiting list hidden, Defer all says it moves every message in that list, and
// its confirmation names the count.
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
	if !strings.Contains(body, "The Waiting mail list is hidden. Defer all moves all 3 messages in it.") || !strings.Contains(body, `data-confirm="Defer all 3 waiting messages? They move to the Review-Later folder."`) {
		t.Fatalf("hidden list: %s", body)
	}
}
