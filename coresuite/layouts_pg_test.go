package coresuite_test

import (
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"

	email "github.com/CharitonMedia/togavsu-email"
)

var (
	panelAttr = regexp.MustCompile(`data-panel="([a-z-]+)"`)
	backField = regexp.MustCompile(`name="back" value="(/m/email/[^"]*)"`)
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
			t.Fatalf("page %s is not listed: %s", page, list.Body)
		}
	}

	open := func(who, path string) string {
		t.Helper()
		r := k.page(who, http.MethodGet, path, nil)
		if r.Code != http.StatusOK {
			t.Fatalf("%s as %s: %d %s", path, who, r.Code, r.Body)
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
			t.Fatalf("%s: drew %q, want %q: %s", path, got, want, body)
		}
	}
	if got := drawnPanels(open(coretest.Admin, "/accounts")); got != "accounts connect connect-imap notices outlook|" {
		t.Fatalf("admin accounts: %q", got)
	}
	r := k.user(coretest.Staff).Do(http.MethodGet, "/m/"+email.ID+"/matter?context="+url.QueryEscape(k.token(coretest.Staff, k.Open)), nil)
	if r.Code != http.StatusOK || drawnPanels(r.Body) != "threads actions|" {
		t.Fatalf("matter mail: %d %q %s", r.Code, drawnPanels(r.Body), r.Body)
	}

	// Staff customize the inbox in the frame: hide Folders, then show it below Messages.
	post := func(body, action string, form url.Values) {
		t.Helper()
		m := backField.FindStringSubmatch(body)
		if m == nil {
			t.Fatalf("no back field: %s", body)
		}
		form.Set("context", k.token(coretest.Staff, ""))
		form.Set("back", html.UnescapeString(m[1]))
		r := k.page(coretest.Staff, http.MethodPost, "/layout/"+action, form)
		if r.Code != http.StatusSeeOther || !strings.HasPrefix(r.Loc, "/m/"+email.ID+"/inbox?") {
			t.Fatalf("%s: %d %s %s", action, r.Code, r.Loc, r.Body)
		}
	}
	body := open(coretest.Staff, "/inbox?edit=1")
	if !strings.Contains(body, `aria-label="Hide: Folders"`) || !strings.Contains(body, `id="hidden-panels"`) {
		t.Fatalf("customize buttons missing: %s", body)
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
}
