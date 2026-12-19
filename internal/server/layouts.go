package server

import (
	"context"
	"errors"
	"html/template"
	"net/http"
	"strings"
	"sync"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"

	pkgfiles "github.com/CharitonMedia/togavsu-email/package"
)

// Screen layouts (core PRD 8.6). Each staff screen below is a layout page in the
// manifest (layout_pages); the core keeps each person's arrangement of it and their
// saved setups, and the screen draws its panels in that order with the setup bar and
// Customize buttons. Anyone who can open a screen can arrange it. A layout never
// changes what a person may see: every panel still reads the core as the viewer.
//
// When the core can't answer (an older core, a lost connection, a test's fake core),
// the screen draws its panels in the manifest's order with no setup bar.

// Layout page ids, as package/togavsu-module.yaml declares them.
const (
	pageInbox    = "inbox"
	pageUnfiled  = "unfiled"
	pageAccounts = "accounts"
	pageMatter   = "matter"
	pageCompose  = "compose"
	pageMessage  = "message"
	pageFile     = "file"
)

// layoutAction is the frame address the layout forms post to; the route is
// POST /layout/{action}.
const layoutAction = ModulePrefix + "/layout"

func (s *Server) layoutClient() modulekit.LayoutClient {
	return modulekit.LayoutClient{Core: s.Core.Base, Token: s.Core.Token, Module: strings.TrimPrefix(ModulePrefix, "/m/"), HTTP: s.Core.HTTP}
}

// errEmptyLayout is a core layout answer with no panels.
var errEmptyLayout = errors.New("the core's layout answer has no panels")

// screen is one screen's panels as the viewer arranged them.
type screen struct {
	v    modulekit.LayoutView
	live bool
}

// layoutWait is how long a screen waits for the core to answer the viewer's layout
// before it draws the panels in the manifest's order with no setup bar. A core that takes
// the request and never answers would otherwise hold the screen blank, because the
// module's HTTP client has no overall timeout. It bounds the layout read, the layout
// form posts (keep.go) and the JSON layout endpoints (layoutapi.go); the screen's other
// reads keep the request's context.
const layoutWait = (two + one) * second

// screen reads the viewer's arrangement of page. tok is the context token the page's
// viewer check verified: the kit reads the token from the address, so it goes there in
// place of whatever the address carried (a request with the token in a header only gets
// it added). skip names panels this request has nothing to draw in (an admin-only panel
// for someone else, an empty list); they leave the view, so the Customize buttons move
// past only panels the person can see.
func (s *Server) screen(r *http.Request, tok, page string, skip ...string) screen {
	// The forms' way back is the screen's address, which keeps what the screen shows
	// (the folder, the filter, the matter, the reply). The one-time "Sent." of a send
	// comes off, so a layout change doesn't show it again.
	q := r.URL.Query()
	q.Del("sent")
	q.Set(modulekit.ContextParam, tok)
	ctx, cancel := context.WithTimeout(r.Context(), layoutWait)
	defer cancel()
	u := *r.URL
	u.RawQuery = q.Encode()
	lr := r.Clone(ctx)
	lr.URL = &u
	v, err := modulekit.LayoutViewFor(lr, s.layoutClient(), page, layoutAction)
	// An answer that names no panels would draw an empty screen: the standard order.
	if err == nil && len(v.Arrangement.Panels) == zero {
		err = errEmptyLayout
	}
	live := err == nil
	if !live {
		s.log().Debug("email layout: drawing the standard order", "page", page, "err", err)
		v = modulekit.LayoutView{Page: page, Arrangement: declaredArrangement(page)}
	}
	if len(skip) > zero {
		drop := map[string]bool{}
		for _, id := range skip {
			drop[id] = true
		}
		var keep []modulekit.LayoutPanel
		for _, p := range v.Arrangement.Panels {
			if !drop[p.ID] {
				keep = append(keep, p)
			}
		}
		v.Arrangement.Panels = keep
	}
	return screen{v: v, live: live}
}

// Bar is the setup bar, or nothing when the core couldn't answer.
func (sc screen) Bar() template.HTML {
	if !sc.live {
		return ""
	}
	return sc.v.Bar()
}

// HasSide reports a shown panel in the side column.
func (sc screen) HasSide() bool { return len(sc.v.Column("", true)) > zero }

// Sides lists the columns to draw: main, and side when it has a shown panel.
func (sc screen) Sides() []bool {
	if sc.HasSide() {
		return []bool{false, true}
	}
	return []bool{false}
}

// Column lists a column's shown panels in the viewer's order.
func (sc screen) Column(side bool) []modulekit.LayoutPanel { return sc.v.Column("", side) }

// Visible reports whether a panel is shown.
func (sc screen) Visible(id string) bool { return sc.v.Visible(id) }

// Buttons are a panel's Customize buttons.
func (sc screen) Buttons(id string) template.HTML {
	if !sc.live {
		return ""
	}
	return sc.v.Buttons(id)
}

// HiddenPanels is the Customize list of hidden panels.
func (sc screen) HiddenPanels() template.HTML {
	if !sc.live {
		return ""
	}
	return sc.v.HiddenPanels("")
}

var (
	declaredOnce  sync.Once
	declaredPages map[string]modulekit.LayoutPage
)

// declaredPage reports whether the manifest declares page.
func declaredPage(page string) bool {
	declaredArrangement(page)
	_, ok := declaredPages[page]
	return ok
}

// declaredArrangement is page's panels as the manifest declares them: the standard
// layout, with no saved setups.
func declaredArrangement(page string) modulekit.LayoutArrangement {
	declaredOnce.Do(func() {
		declaredPages = map[string]modulekit.LayoutPage{}
		files, err := pkgfiles.Files()
		if err != nil {
			return
		}
		m, err := modulekit.ParseManifest(files["togavsu-module.yaml"])
		if err != nil {
			return
		}
		for _, p := range m.LayoutPages {
			declaredPages[p.ID] = p
		}
	})
	p := declaredPages[page]
	a := modulekit.LayoutArrangement{Page: modulekit.LayoutPageID(strings.TrimPrefix(ModulePrefix, "/m/"), page), Title: p.Title}
	for _, side := range []bool{false, true} {
		order := zero
		for _, d := range p.Panels {
			if d.Side != side {
				continue
			}
			col := "main"
			if side {
				col = "side"
			}
			a.Panels = append(a.Panels, modulekit.LayoutPanel{ID: d.ID, Title: d.Title, Tab: d.Tab, Column: col, Side: side, Hidden: d.Hidden, Order: order})
			order++
		}
	}
	return a
}

// panelData is a page's data with the panel being drawn, for the page's "panel"
// template.
func panelData(data map[string]any, id string) map[string]any {
	out := make(map[string]any, len(data)+one)
	for k, v := range data {
		out[k] = v
	}
	out["Panel"] = id
	return out
}

// grid draws a screen's panels: the setup bar, the main and side columns in the
// viewer's order, and in Customize the hidden panels. Each page defines "panel", which
// draws one panel's body from .Panel.
const grid = `{{define "grid"}}{{.L.Bar}}<div class="matter-grid{{if not .L.HasSide}} one{{end}}{{with .GridClass}} {{.}}{{end}}">` +
	`{{range $side := .L.Sides}}<div class="{{if $side}}matter-side{{else}}matter-main{{end}}">` +
	`{{range $.L.Column $side}}<section class="card panel" id="panel-{{.ID}}" data-panel="{{.ID}}"><div class="panel-head"><h2>{{.Title}}</h2>{{$.L.Buttons .ID}}</div>` +
	`{{template "panel" (panelData $ .ID)}}</section>{{end}}</div>{{end}}</div>{{.L.HiddenPanels}}{{end}}`

// keepbox draws a keptBox (keep.go) for the page script: hidden, outside every form.
const keepbox = `{{define "keepbox"}}{{with .}}<div id="layout-keep" hidden data-page="{{.Page}}" data-where="{{.Where}}" data-action="{{m "/layout/keep"}}">` +
	`{{range $k, $v := .Carry}}<input type="hidden" data-keep="{{$k}}" data-carry="1" value="{{$v}}">{{end}}</div>{{end}}{{end}}`

// parseScreen parses an arrangeable screen: the nav, the grid and the page's body.
func parseScreen(body string) *template.Template {
	return parseIn(screenLayout, nav+grid+keepbox+body)
}

// parseBareScreen is parseScreen without the nav, for a matter tab.
func parseBareScreen(body string) *template.Template { return parseIn(screenLayout, grid+body) }
