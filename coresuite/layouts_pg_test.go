package coresuite_test

import (
	"encoding/json"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"

	email "github.com/CharitonMedia/togavsu-email"
)

var (
	panelAttr = regexp.MustCompile(`data-panel="([a-z-]+)"`)
	backField = regexp.MustCompile(`name="back" value="(/m/email/[^"]*)"`)
	keepAttr  = regexp.MustCompile(`id="layout-keep" hidden data-page="([a-z]+)" data-where="([^"]*)"`)
)

// drawnPanels is a screen's panel order: the main column, "|", the side column.
func drawnPanels(body string) string {
	main, side, _ := strings.Cut(body, `class="matter-side"`)
	ids := func(s string) string {
		var out []string
		for _, m := range panelAttr.FindAllStringSubmatch(s, -1) {
			out = append(out, m[1])
		}
		return strings.Join(out, " ")
	}
	return ids(main) + "|" + ids(side)
}

// Each email screen is a layout page on the real core: it is listed for agents, draws
// its panels in the manifest's order with the setup bar, and a Customize change made
// through the screen's forms changes the drawn order for that person only. An agent's
// write through the layout API changes the screen the same way.
func TestEmailScreensArrangePerPerson(t *testing.T) {
	k := newCore(t)
	list := k.user(coretest.Staff).Do(http.MethodGet, "/api/v1/layout-pages?limit=200", nil)
	for _, page := range []string{"inbox", "unfiled", "accounts", "matter", "compose", "message", "file"} {
		if !strings.Contains(list.Body, `"id":"`+modulekit.LayoutPageID(email.ID, page)+`"`) {
			t.Fatalf("page %s is not listed (status %d)", page, list.Code)
		}
	}

	open := func(who, path string) string {
		t.Helper()
		r := k.page(who, http.MethodGet, path, nil)
		if r.Code != http.StatusOK {
			t.Fatalf("%s as %s: %d", path, who, r.Code)
		}
		return r.Body
	}
	// Standard order, as the manifest declares it. Panels with nothing to draw for this
	// request (an empty queue's Defer all, the admin-only add-in, attachments with no
	// matter files) are left out.
	for path, want := range map[string]string{
		"/inbox":    "folders messages|",
		"/unfiled":  "filters queue|",
		"/accounts": "accounts connect connect-imap notices|",
		"/compose":  "recipients subject message|",
	} {
		body := open(coretest.Staff, path)
		if got := drawnPanels(body); got != want || !strings.Contains(body, `class="page-setups"`) || !strings.Contains(body, "Showing Standard layout") {
			t.Fatalf("%s: drew %q, want %q (setup bar: %v)", path, got, want, strings.Contains(body, `class="page-setups"`))
		}
	}
	if got := drawnPanels(open(coretest.Admin, "/accounts")); got != "accounts connect connect-imap notices outlook|" {
		t.Fatalf("admin accounts: %q", got)
	}
	r := k.user(coretest.Staff).Do(http.MethodGet, "/m/"+email.ID+"/matter?context="+url.QueryEscape(k.token(coretest.Staff, k.Open)), nil)
	if r.Code != http.StatusOK || drawnPanels(r.Body) != "threads actions|" {
		t.Fatalf("matter mail: %d %q", r.Code, drawnPanels(r.Body))
	}

	// Staff customize the inbox in the frame: hide Folders, then show it below Messages.
	post := func(body, action string, form url.Values) {
		t.Helper()
		m := backField.FindStringSubmatch(body)
		if m == nil {
			t.Fatalf("no back field (panels %q)", drawnPanels(body))
		}
		form.Set("context", k.token(coretest.Staff, ""))
		form.Set("back", html.UnescapeString(m[1]))
		r := k.page(coretest.Staff, http.MethodPost, "/layout/"+action, form)
		if r.Code != http.StatusSeeOther || !strings.HasPrefix(r.Loc, "/m/"+email.ID+"/inbox?") {
			t.Fatalf("%s: %d to %s", action, r.Code, strings.SplitN(r.Loc, "?", 2)[0])
		}
	}
	body := open(coretest.Staff, "/inbox?edit=1")
	if !strings.Contains(body, `aria-label="Hide: Folders"`) || !strings.Contains(body, `id="hidden-panels"`) {
		t.Fatalf("customize buttons missing (panels %q)", drawnPanels(body))
	}
	post(body, "panel", url.Values{"page": {"inbox"}, "panel": {"folders"}, "op": {"hide"}, "edit": {"1"}})
	if got := drawnPanels(open(coretest.Staff, "/inbox")); got != "messages|" {
		t.Fatalf("after hide: %q", got)
	}
	post(body, "panel", url.Values{"page": {"inbox"}, "panel": {"folders"}, "op": {"show"}, "edit": {"1"}})
	post(body, "panel", url.Values{"page": {"inbox"}, "panel": {"messages"}, "op": {"up"}, "past": {"folders"}, "edit": {"1"}})
	if got := drawnPanels(open(coretest.Staff, "/inbox")); got != "messages folders|" {
		t.Fatalf("after move: %q", got)
	}
	post(body, "panel", url.Values{"page": {"inbox"}, "panel": {"folders"}, "op": {"side"}, "edit": {"1"}})
	if got := drawnPanels(open(coretest.Staff, "/inbox")); got != "messages|folders" {
		t.Fatalf("after side: %q", got)
	}
	// Staff's arrangement is theirs alone.
	if got := drawnPanels(open(coretest.Attorney, "/inbox")); got != "folders messages|" {
		t.Fatalf("attorney sees staff's arrangement: %q", got)
	}

	// An agent hides the waiting list on the attorney's unfiled queue through the API.
	page := modulekit.LayoutPageID(email.ID, "unfiled")
	k.Attorney.Must(http.StatusOK, http.MethodPut, "/api/v1/me/layout?page="+page, map[string]any{"widgets": []map[string]any{
		{"widget_id": "filters", "x": 0, "y": 0, "w": 8, "h": 1}, {"widget_id": "actions", "x": 0, "y": 1, "w": 8, "h": 1},
		{"widget_id": "queue", "x": 0, "y": 2, "w": 8, "h": 1, "hidden": true}}})
	if got := drawnPanels(open(coretest.Attorney, "/unfiled")); got != "filters|" {
		t.Fatalf("attorney unfiled after agent write: %q", got)
	}
	if got := drawnPanels(open(coretest.Staff, "/unfiled")); got != "filters queue|" {
		t.Fatalf("staff unfiled changed by the attorney's write: %q", got)
	}

	// New email typed, then a layout change through the real core: the page script adds
	// the typed fields to a panel's form, or sends them to /layout/keep ahead of
	// Customize and Done, and the screen draws them back once.
	compose := open(coretest.Staff, "/compose?edit=1")
	kb, bf := keepAttr.FindStringSubmatch(compose), backField.FindStringSubmatch(compose)
	if kb == nil || bf == nil {
		t.Fatal("New email draws no keep box or no way back")
	}
	for _, tc := range []struct {
		action string
		form   url.Values
	}{
		{"panel", url.Values{"page": {"compose"}, "panel": {"subject"}, "op": {"down"}, "edit": {"1"}, "back": {html.UnescapeString(bf[1])}}},
		{"keep", url.Values{"next": {"/m/" + email.ID + "/compose?edit=1"}}},
	} {
		draft := "Draft through the core, " + tc.action
		tc.form.Set("context", k.token(coretest.Staff, ""))
		tc.form.Set("keep_page", kb[1])
		tc.form.Set("keep_where", html.UnescapeString(kb[2]))
		tc.form.Set("keep.body", draft)
		r := k.page(coretest.Staff, http.MethodPost, "/layout/"+tc.action, tc.form)
		if r.Code != http.StatusSeeOther || !strings.HasPrefix(r.Loc, "/m/"+email.ID+"/compose?") {
			t.Fatalf("%s with a draft: %d to %s", tc.action, r.Code, strings.SplitN(r.Loc, "?", 2)[0])
		}
		if !strings.Contains(open(coretest.Staff, "/compose"), ">"+draft+"</textarea>") {
			t.Fatalf("%s: the draft did not come back", tc.action)
		}
		if strings.Contains(open(coretest.Staff, "/compose"), draft) {
			t.Fatalf("%s: the draft came back twice", tc.action)
		}
	}
}

// layoutAnswer is the part of a layout endpoint's answer these tests read.
type layoutAnswer struct {
	Panels []struct {
		ID     string `json:"id"`
		Hidden bool   `json:"hidden"`
	} `json:"panels"`
	Setups []struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Default bool   `json:"default"`
	} `json:"setups"`
	Current    string `json:"current"`
	SetupLimit int    `json:"setup_limit"`
	CanSave    bool   `json:"can_save"`
	Code       string `json:"code"`
}

// Named setups, the person's default, reset, the setup limit, and an admin's starting
// layout for a role, all through the module's agent endpoints on the real core, and
// each one seen on the email screen it arranges.
func TestEmailLayoutSetupsThroughAgentEndpoints(t *testing.T) {
	k := newCore(t)
	call := func(who, method, path string, body any, want int) layoutAnswer {
		t.Helper()
		r := k.page(who, method, "/api/layouts/"+path, body)
		var a layoutAnswer
		_ = json.Unmarshal([]byte(r.Body), &a)
		if r.Code != want {
			t.Fatalf("%s %s as %s: %d, want %d", method, path, who, r.Code, want)
		}
		return a
	}
	drawn := func(who, path string) string {
		t.Helper()
		r := k.page(who, http.MethodGet, path, nil)
		if r.Code != http.StatusOK {
			t.Fatalf("%s as %s: %d", path, who, r.Code)
		}
		return drawnPanels(r.Body)
	}

	// Staff hide Folders and save that as their default setup.
	call(coretest.Staff, http.MethodPost, "inbox/panels/folders/hide", map[string]any{}, http.StatusOK)
	saved := call(coretest.Staff, http.MethodPost, "inbox/setups", map[string]any{"name": "Court day", "default": true}, http.StatusOK)
	if len(saved.Setups) != 1 || saved.Setups[0].Name != "Court day" || !saved.Setups[0].Default {
		t.Fatalf("saved setups: %+v", saved.Setups)
	}
	// The same name again is a conflict.
	if a := call(coretest.Staff, http.MethodPost, "inbox/setups", map[string]any{"name": "Court day"}, http.StatusConflict); a.Code != "conflict" {
		t.Fatalf("duplicate name: %+v", a)
	}
	// They show Folders again, then reset: the default setup comes back on the screen.
	call(coretest.Staff, http.MethodPost, "inbox/panels/folders/show", map[string]any{}, http.StatusOK)
	if got := drawn(coretest.Staff, "/inbox"); got != "folders messages|" {
		t.Fatalf("after show: %q", got)
	}
	if a := call(coretest.Staff, http.MethodPost, "inbox/reset", map[string]any{}, http.StatusOK); a.Current != "Court day" {
		t.Fatalf("reset opened %q", a.Current)
	}
	if got := drawn(coretest.Staff, "/inbox"); got != "messages|" {
		t.Fatalf("after reset to the default: %q", got)
	}

	// Saved setups stop at the limit, with layout_limit.
	a := call(coretest.Staff, http.MethodGet, "inbox", nil, http.StatusOK)
	if a.SetupLimit < 1 {
		t.Fatalf("setup limit %d", a.SetupLimit)
	}
	for i := len(a.Setups); i < a.SetupLimit; i++ {
		call(coretest.Staff, http.MethodPost, "inbox/setups", map[string]any{"name": "Setup " + strconv.Itoa(i)}, http.StatusOK)
	}
	if a := call(coretest.Staff, http.MethodPost, "inbox/setups", map[string]any{"name": "One too many"}, http.StatusConflict); a.Code != "layout_limit" {
		t.Fatalf("past the limit: %+v", a)
	}
	if a := call(coretest.Staff, http.MethodGet, "inbox", nil, http.StatusOK); a.CanSave || len(a.Setups) != a.SetupLimit {
		t.Fatalf("at the limit: can_save %v, %d setups", a.CanSave, len(a.Setups))
	}

	// An admin's arrangement of New email becomes the staff starting layout; staff can't
	// set one, and the attorney's screen is unchanged.
	call(coretest.Admin, http.MethodPost, "compose/panels/message/up", map[string]any{"past": "subject"}, http.StatusOK)
	if a := call(coretest.Staff, http.MethodPost, "compose/role-layout", map[string]any{"role": "staff"}, http.StatusForbidden); a.Code != "forbidden" {
		t.Fatalf("staff set a starting layout: %+v", a)
	}
	call(coretest.Admin, http.MethodPost, "compose/role-layout", map[string]any{"role": "staff"}, http.StatusOK)
	if got := drawn(coretest.Staff, "/compose"); got != "recipients message subject|" {
		t.Fatalf("staff compose after the starting layout: %q", got)
	}
	if got := drawn(coretest.Attorney, "/compose"); got != "recipients subject message|" {
		t.Fatalf("attorney compose changed: %q", got)
	}
}
