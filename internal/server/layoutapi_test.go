package server

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/CharitonMedia/togavsu-email/internal/coreapi"
)

// testToken is a fake token made fresh for each run, so no token is ever written in the
// source.
func testToken(t *testing.T, label string) string {
	t.Helper()
	b := make([]byte, two*ten)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return label + "-" + hex.EncodeToString(b)
}

// layoutAPICore is a fake core for the layout endpoints: it verifies the viewer's
// context token as staff, records each layout call, and answers what the test sets.
type layoutAPICore struct {
	mu                 sync.Mutex
	moduleTok, viewTok string
	method, path, body string
	ctxSent, authSent  string
	status             int
	answer             string
	calls              int
}

func (c *layoutAPICore) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r.URL.Path == "/api/v1/modules/email/context-tokens/verify" {
		if r.Header.Get(coreapi.ContextHeader) != c.viewTok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{"code": "unauthenticated"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"viewer_user_id": "user-staff", "roles": []string{"staff"}})
		return
	}
	raw, _ := io.ReadAll(r.Body)
	c.calls++
	c.method, c.path, c.body = r.Method, r.URL.Path, string(raw)
	c.ctxSent, c.authSent = r.Header.Get(coreapi.ContextHeader), r.Header.Get("Authorization")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(c.status)
	_, _ = io.WriteString(w, c.answer)
}

func newLayoutAPICore(t *testing.T) (*layoutAPICore, *Server) {
	t.Helper()
	c := &layoutAPICore{moduleTok: testToken(t, "module"), viewTok: testToken(t, "ctx"), status: http.StatusOK}
	srv := httptest.NewServer(c)
	t.Cleanup(srv.Close)
	return c, &Server{Core: &coreapi.Client{Base: srv.URL, Token: c.moduleTok, HTTP: srv.Client()}}
}

func (c *layoutAPICore) send(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set(coreapi.ContextHeader, c.viewTok)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func sameJSON(a, b map[string]any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// Each layout endpoint calls the core's module layout API as the viewer, with the body
// the core expects, and answers the core's JSON unchanged.
func TestLayoutEndpointsCallTheCore(t *testing.T) {
	c, s := newLayoutAPICore(t)
	h := s.Handler()
	core := "/api/v1/modules/email/layout-pages/compose"
	setup := "0190e0a0-0000-7000-8000-0000000000aa"
	for _, tc := range []struct {
		method, path, body string
		want               string
		wantBody           map[string]any
	}{
		{"GET", "/api/layouts/compose", "", core, nil},
		{"POST", "/api/layouts/compose/panels/message/up", `{"past":"subject"}`, core + "/panels/message/up", map[string]any{"past": "subject"}},
		{"POST", "/api/layouts/compose/panels/attach/hide", "", core + "/panels/attach/hide", map[string]any{"past": ""}},
		{"POST", "/api/layouts/compose/setups", `{"name":" Court day ","default":true}`, core + "/setups", map[string]any{"default": true, "name": "Court day"}},
		{"POST", "/api/layouts/compose/setups/" + setup + "/apply", "", core + "/setups/" + setup + "/apply", nil},
		{"POST", "/api/layouts/compose/setups/" + setup + "/default", "", core + "/setups/" + setup + "/default", nil},
		{"POST", "/api/layouts/compose/setups/" + setup + "/rename", `{"name":"Office day"}`, core + "/setups/" + setup + "/rename", map[string]any{"name": "Office day"}},
		{"POST", "/api/layouts/compose/setups/" + setup + "/overwrite", "", core + "/setups/" + setup + "/overwrite", map[string]any{}},
		{"DELETE", "/api/layouts/compose/setups/" + setup, "", core + "/setups/" + setup, nil},
		{"POST", "/api/layouts/compose/reset", `{"setup_id":"` + setup + `"}`, core + "/reset", map[string]any{"setup_id": setup}},
		{"POST", "/api/layouts/inbox/reset", "", "/api/v1/modules/email/layout-pages/inbox/reset", map[string]any{"setup_id": ""}},
		{"POST", "/api/layouts/compose/role-layout", `{"role":"staff"}`, core + "/role-layout", map[string]any{"role": "staff"}},
	} {
		c.answer = `{"acknowledged":true}`
		rec := c.send(h, tc.method, tc.path, tc.body)
		if rec.Code != http.StatusOK || rec.Body.String() != c.answer || rec.Header().Get("Content-Type") != "application/json" {
			t.Errorf("%s %s = %d %q", tc.method, tc.path, rec.Code, rec.Body.String())
			continue
		}
		if c.method != tc.method || c.path != tc.want || c.ctxSent != c.viewTok || c.authSent != "Bearer "+c.moduleTok {
			t.Errorf("%s %s called %s %s (context passed: %v, module token: %v)", tc.method, tc.path, c.method, c.path, c.ctxSent == c.viewTok, c.authSent == "Bearer "+c.moduleTok)
		}
		var got map[string]any
		if c.body != "" {
			if err := json.Unmarshal([]byte(c.body), &got); err != nil {
				t.Errorf("%s %s sent %q", tc.method, tc.path, c.body)
			}
		}
		if (tc.wantBody == nil && c.body != "") || (tc.wantBody != nil && !sameJSON(got, tc.wantBody)) {
			t.Errorf("%s %s sent body %s, want %v", tc.method, tc.path, c.body, tc.wantBody)
		}
	}
	// A full arrangement comes back as the core wrote it.
	c.answer = `{"page":"m.email.compose","panels":[{"id":"message","hidden":false}],"can_save":true}`
	if rec := c.send(h, "GET", "/api/layouts/compose", ""); rec.Body.String() != c.answer {
		t.Fatalf("arrangement: %s", rec.Body.String())
	}
}

// The core's refusals come back in the module's error shape with a fitting status and
// the core's message; a page the manifest doesn't declare is 404 without a core call.
func TestLayoutEndpointsMapRefusals(t *testing.T) {
	c, s := newLayoutAPICore(t)
	h := s.Handler()
	for _, tc := range []struct {
		coreStatus int
		code       string
		want       int
		wantCode   string
	}{
		{http.StatusBadRequest, "validation", http.StatusBadRequest, "validation_failed"},
		{http.StatusForbidden, "forbidden", http.StatusForbidden, "forbidden"},
		{http.StatusNotFound, "not_found", http.StatusNotFound, "not_found"},
		{http.StatusConflict, "layout_limit", http.StatusConflict, "layout_limit"},
		{http.StatusUnauthorized, "unauthenticated", http.StatusUnauthorized, "unauthenticated"},
		{http.StatusConflict, "conflict", http.StatusConflict, "conflict"},
		{http.StatusConflict, "idempotency_conflict", http.StatusConflict, "idempotency_conflict"},
		{http.StatusForbidden, "scope_denied", http.StatusForbidden, "scope_denied"},
	} {
		c.status = tc.coreStatus
		c.answer = `{"code":"` + tc.code + `","message":"Synthetic refusal."}`
		rec := c.send(h, "POST", "/api/layouts/inbox/setups", `{"name":"Court day"}`)
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != tc.want || body["code"] != tc.wantCode || body["detail"] != "Synthetic refusal." {
			t.Errorf("core %d %s: got %d %v", tc.coreStatus, tc.code, rec.Code, body)
		}
	}
	c.status = http.StatusOK
	n := c.calls
	for _, path := range []string{"/api/layouts/billing", "/api/layouts/m.email.inbox"} {
		if rec := c.send(h, "GET", path, ""); rec.Code != http.StatusNotFound || c.calls != n {
			t.Errorf("GET %s = %d with %d core calls, want 404 and none", path, rec.Code, c.calls-n)
		}
	}
	if rec := c.send(h, "POST", "/api/layouts/nope/panels/folders/hide", ""); rec.Code != http.StatusNotFound || c.calls != n {
		t.Errorf("unknown page panel op = %d", rec.Code)
	}
	// A refused context token never reaches the layout API.
	req := httptest.NewRequest("GET", "/api/layouts/inbox", nil)
	req.Header.Set(coreapi.ContextHeader, testToken(t, "forged"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized || c.calls != n {
		t.Errorf("forged context: %d", rec.Code)
	}
}

// With no core address or token, the endpoints answer the module's usual "unavailable"
// error and never panic.
func TestLayoutEndpointsWithNoCore(t *testing.T) {
	for _, s := range []*Server{{}, {Core: &coreapi.Client{Base: "http://127.0.0.1:1"}}, {Core: &coreapi.Client{Token: testToken(t, "module")}}} {
		req := httptest.NewRequest("POST", "/api/layouts/inbox/reset", nil)
		req.Header.Set(coreapi.ContextHeader, testToken(t, "ctx"))
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, req)
		var body map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != http.StatusServiceUnavailable || body["code"] != "unavailable" {
			t.Errorf("%+v: %d %v", s.Core, rec.Code, body)
		}
	}
}

// New email holds Send while a panel whose fields every email carries is hidden, and
// says which panels to show.
func TestComposeHoldsSendWhileANeededPanelIsHidden(t *testing.T) {
	c, s := newLayoutAPICore(t)
	draw := func(hidden ...string) string {
		a := declaredArrangement(pageCompose)
		for i := range a.Panels {
			for _, id := range hidden {
				if a.Panels[i].ID == id {
					a.Panels[i].Hidden = true
				}
			}
		}
		raw, _ := json.Marshal(a)
		c.answer = string(raw)
		r := httptest.NewRequest("GET", "/compose?context="+url.QueryEscape(c.viewTok), nil)
		sc := s.screen(r, c.viewTok, pageCompose)
		var buf bytes.Buffer
		if err := composeTpl.ExecuteTemplate(&buf, "page", map[string]any{"Ctx": c.viewTok, "L": sc, "SendBlocked": sendBlocked(sc)}); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	if body := draw(); strings.Contains(body, "send-blocked") || strings.Contains(body, " disabled>Send") {
		t.Fatal("Send is held with every panel shown")
	}
	if body := draw("attach"); strings.Contains(body, "send-blocked") {
		t.Fatal("Send is held for the attachments panel")
	}
	body := draw("subject")
	if !strings.Contains(body, `form="compose-form" disabled>Send`) || !strings.Contains(body, "To send, show the Subject and matter panel. Click Customize, then Show.") {
		t.Fatalf("subject hidden: Send disabled %v, line shown %v", strings.Contains(body, `form="compose-form" disabled>Send`), strings.Contains(body, "send-blocked"))
	}
	if body := draw("recipients", "subject", "message"); !strings.Contains(body, "To send, show the Recipients, Subject and matter, and Message panels.") {
		t.Fatal("three hidden: the line does not name the three panels")
	}
}

// Customize returns to the same screen: the forms' way back keeps what the screen shows
// (here the matter and the reply) and drops the one-time "Sent." flag.
func TestLayoutReturnKeepsScreenState(t *testing.T) {
	c, s := newLayoutAPICore(t)
	raw, _ := json.Marshal(declaredArrangement(pageCompose))
	c.answer = string(raw)
	r := httptest.NewRequest("GET", "/compose?context="+url.QueryEscape(c.viewTok)+"&matter_id=m-synthetic&reply_to=msg-synthetic&kind=reply&sent=1", nil)
	sc := s.screen(r, c.viewTok, pageCompose)
	back, err := url.Parse(sc.v.Back)
	if !sc.live || err != nil || back.Path != "/m/email/compose" || back.Query().Get("matter_id") != "m-synthetic" ||
		back.Query().Get("reply_to") != "msg-synthetic" || back.Query().Get("kind") != "reply" || back.Query().Has("sent") {
		t.Fatalf("back = %s (live %v)", sc.v.Back, sc.live)
	}
}
