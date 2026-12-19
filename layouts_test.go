package email_test

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

var panelAttr = regexp.MustCompile(`data-panel="([a-z-]+)"`)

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

// With a core that has no layout API (an older core, or this suite's fake core), every
// arrangeable screen still draws, in the manifest's order, with no setup bar and no
// Customize buttons, even when asked for Customize.
func TestScreensFallBackToTheDeclaredOrder(t *testing.T) {
	e := newEnv(t)
	e.connect(e.admin, "filing", filingAddr)
	e.box(filingAddr).Deliver("INBOX", msg("stranger@else.example.test", filingAddr, "Hello there", "x").Raw())
	e.sync()
	r := e.queued(t, "")
	for _, c := range []struct {
		who            string
		path, matter   string
		want           string
		mustNotContain string
	}{
		{"staff", "/inbox", "", "folders messages|", ""},
		{"staff", "/unfiled", "", "filters actions queue|", ""},
		{"staff", "/unfiled?filter=deferred", "", "filters queue|", ""},
		{"staff", "/accounts", "", "accounts connect connect-imap notices|", "Outlook add-in"},
		{"admin", "/accounts", "", "accounts connect connect-imap notices outlook|", ""},
		{"staff", "/compose", "", "recipients subject message|", ""},
		{"staff", "/matter", e.m42.ID, "threads actions|", ""},
		{"staff", "/messages/" + r.ID, "", "details actions body|", ""},
		{"staff", "/file/" + r.ID, "", "preview|suggested find", ""},
	} {
		who := e.staff
		if c.who == "admin" {
			who = e.admin
		}
		sep := "?"
		if strings.Contains(c.path, "?") {
			sep = "&"
		}
		path := c.path + sep + "edit=1&context=" + url.QueryEscape(e.core.ContextFor(who, c.matter))
		code, b, _ := e.call(http.MethodGet, path, who, c.matter, nil)
		body := string(b)
		if code != http.StatusOK {
			t.Fatalf("%s: %d %s", c.path, code, body)
		}
		if got := drawnPanels(body); got != c.want {
			t.Fatalf("%s as %s: drew %q, want %q", c.path, c.who, got, c.want)
		}
		if strings.Contains(body, "page-setups") || strings.Contains(body, "panel-ops") || strings.Contains(body, "hidden-panels") {
			t.Fatalf("%s: layout controls drawn without the core's layouts: %s", c.path, body)
		}
		if c.mustNotContain != "" && strings.Contains(body, c.mustNotContain) {
			t.Fatalf("%s as %s shows %q", c.path, c.who, c.mustNotContain)
		}
	}
}
