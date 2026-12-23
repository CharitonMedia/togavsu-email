package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"

	"github.com/CharitonMedia/togavsu-email/internal/coreapi"
)

// Agent endpoints for screen layouts. Each Customize action on a screen (move, hide,
// show, save a setup, open one, reset, and an admin's starting layout) is also a JSON
// call under /api/layouts/, so an agent can arrange a screen for the person whose
// context token it sends. The module passes the call to the core's module layout API as
// that person and answers the core's JSON as the core sent it. The core decides who may
// do what; the module only checks the page is one the manifest declares.

// layoutCall is one layout endpoint's call to the core.
type layoutCall func(lc modulekit.LayoutClient, r *http.Request, tok, page string, b layoutBody) error

// layoutBody is every layout endpoint's JSON body; each reads the fields it needs.
type layoutBody struct {
	Past    string `json:"past"`
	Name    string `json:"name"`
	Default bool   `json:"default"`
	SetupID string `json:"setup_id"`
	Role    string `json:"role"`
}

func setupOf(r *http.Request) modulekit.ID { return modulekit.ID(r.PathValue("setup_id")) }

// layoutRoutes are the layout endpoints, for the route table and openapi.json.
func (s *Server) layoutRoutes() []route {
	set := "/api/layouts/{page}/setups/{setup_id}"
	ep := func(pattern string, call layoutCall) route {
		return route{pattern, s.coreReady(s.api(s.layoutEndpoint(call)))}
	}
	return []route{
		ep("GET /api/layouts/{page}", func(lc modulekit.LayoutClient, r *http.Request, tok, page string, _ layoutBody) error {
			_, err := lc.Arrangement(r.Context(), tok, page)
			return err
		}),
		ep("POST /api/layouts/{page}/panels/{panel}/{op}", func(lc modulekit.LayoutClient, r *http.Request, tok, page string, b layoutBody) error {
			_, err := lc.PanelOp(r.Context(), tok, page, r.PathValue("panel"), r.PathValue("op"), b.Past)
			return err
		}),
		ep("POST /api/layouts/{page}/setups", func(lc modulekit.LayoutClient, r *http.Request, tok, page string, b layoutBody) error {
			_, err := lc.SaveSetup(r.Context(), tok, page, strings.TrimSpace(b.Name), b.Default)
			return err
		}),
		ep("POST "+set+"/apply", func(lc modulekit.LayoutClient, r *http.Request, tok, page string, _ layoutBody) error {
			_, err := lc.ApplySetup(r.Context(), tok, page, setupOf(r))
			return err
		}),
		ep("POST "+set+"/default", func(lc modulekit.LayoutClient, r *http.Request, tok, page string, _ layoutBody) error {
			_, err := lc.DefaultSetup(r.Context(), tok, page, setupOf(r))
			return err
		}),
		ep("POST "+set+"/rename", func(lc modulekit.LayoutClient, r *http.Request, tok, page string, b layoutBody) error {
			_, err := lc.RenameSetup(r.Context(), tok, page, strings.TrimSpace(b.Name), setupOf(r))
			return err
		}),
		ep("POST "+set+"/overwrite", func(lc modulekit.LayoutClient, r *http.Request, tok, page string, _ layoutBody) error {
			_, err := lc.OverwriteSetup(r.Context(), tok, page, setupOf(r))
			return err
		}),
		ep("DELETE "+set, func(lc modulekit.LayoutClient, r *http.Request, tok, page string, _ layoutBody) error {
			_, err := lc.DeleteSetup(r.Context(), tok, page, setupOf(r))
			return err
		}),
		ep("POST /api/layouts/{page}/reset", func(lc modulekit.LayoutClient, r *http.Request, tok, page string, b layoutBody) error {
			_, err := lc.Reset(r.Context(), tok, page, modulekit.ID(b.SetupID))
			return err
		}),
		ep("POST /api/layouts/{page}/role-layout", func(lc modulekit.LayoutClient, r *http.Request, tok, page string, b layoutBody) error {
			_, err := lc.SetRoleLayout(r.Context(), tok, page, b.Role)
			return err
		}),
	}
}

// errNoCore is a module started without the core's address or its token.
var errNoCore = fail(http.StatusServiceUnavailable, "unavailable", "Email can't reach Togavsu right now")

// coreReady answers the module's usual "unavailable" error, before anything else, when
// the module has no core address or token.
func (s *Server) coreReady(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Core == nil || strings.TrimSpace(s.Core.Base) == "" || strings.TrimSpace(s.Core.Token) == "" {
			s.writeErr(w, r, errNoCore)
			return
		}
		h(w, r)
	}
}

// layoutEndpoint checks the page, reads the body, makes the call as the viewer, and
// answers the core's JSON unchanged (a write the core answers with only
// {"acknowledged": true} comes back that way).
func (s *Server) layoutEndpoint(call layoutCall) handler {
	return func(w http.ResponseWriter, r *http.Request, v Viewer) error {
		page := r.PathValue("page")
		if !declaredPage(page) {
			return errNotFound
		}
		var b layoutBody
		if r.Method == http.MethodPost {
			if err := decode(r, &b); err != nil {
				return err
			}
		}
		rec := &coreAnswer{key: r.Header.Get(coreapi.IdemHeader)}
		lc := s.layoutClient()
		lc.HTTP = rec.client(s.Core.HTTP)
		// A core that takes the call and never answers gets layoutWait, then the agent
		// gets the module's "unavailable" answer to retry.
		ctx, cancel := context.WithTimeout(r.Context(), layoutWait)
		defer cancel()
		if err := call(lc, r.WithContext(ctx), v.Token, page, b); err != nil {
			return layoutRefusal(err, rec.body)
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(rec.body)
		return nil
	}
}

// layoutErrors are the status and code an agent gets for each of the core's layout
// refusals (modulekit.Code).
var layoutErrors = map[string]struct {
	status int
	code   string
}{
	"validation":      {http.StatusBadRequest, "validation_failed"},
	"forbidden":       {http.StatusForbidden, "forbidden"},
	"not_found":       {http.StatusNotFound, "not_found"},
	"layout_limit":    {http.StatusConflict, "layout_limit"},
	"unauthenticated": {http.StatusUnauthorized, "unauthenticated"},
	// A setup saved or renamed to a name the viewer already uses.
	"conflict": {http.StatusConflict, "conflict"},
	// An Idempotency-Key used before with a different body.
	"idempotency_conflict": {http.StatusConflict, "idempotency_conflict"},
	// The module lacks a layouts permission the firm hasn't approved.
	"scope_denied": {http.StatusForbidden, "scope_denied"},
	// The core's per-token request limit: try again shortly.
	"rate_limited": {http.StatusTooManyRequests, "rate_limited"},
}

// layoutRefusal is a refused layout call in the module's error shape, with the core's
// message (raw is the core's answer), which is written for the person. A failure with no
// code at all, such as a core that can't be reached or one that failed without saying
// why, is the module's usual "unavailable" answer.
func layoutRefusal(err error, raw []byte) error {
	code := modulekit.Code(err)
	if code == "" {
		return errNoCore
	}
	e, ok := layoutErrors[code]
	if !ok {
		return err
	}
	var problem struct {
		Message string `json:"message"`
		Detail  string `json:"detail"`
	}
	_ = json.Unmarshal(raw, &problem)
	msg := strings.TrimSpace(problem.Message)
	if msg == "" {
		msg = strings.TrimSpace(problem.Detail)
	}
	if msg == "" {
		msg = "Togavsu refused the layout change"
	}
	return fail(e.status, e.code, msg)
}

// coreAnswer keeps the body of the core's last answer, so the endpoint can send it on
// as the core wrote it. key is the caller's Idempotency-Key, passed on to the core so a
// retried write is replayed there and not made twice.
type coreAnswer struct {
	body []byte
	key  string
}

func (a *coreAnswer) client(base *http.Client) *http.Client {
	c := http.Client{}
	if base != nil {
		c = *base
	}
	next := c.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	c.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		if a.key != "" && req.Method != http.MethodGet {
			req = req.Clone(req.Context())
			req.Header.Set(coreapi.IdemHeader, a.key)
		}
		res, err := next.RoundTrip(req)
		if err != nil {
			return nil, err
		}
		raw, err := io.ReadAll(io.LimitReader(res.Body, layoutAnswerBytes))
		_ = res.Body.Close()
		if err != nil {
			return nil, err
		}
		a.body = raw
		res.Body = io.NopCloser(bytes.NewReader(raw))
		return res, nil
	})
	return &c
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
