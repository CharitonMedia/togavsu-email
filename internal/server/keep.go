package server

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/CharitonMedia/togavsu/pkg/modulekit"
)

// Keeping what a person typed across a layout change. A layout change (Customize, Done,
// opening a setup, a panel's buttons) loads the screen again from its address, which
// would drop an unsent New email. The staff frame
// is sandboxed without same-origin or modals, so the page has no browser storage and no
// confirm dialog. Instead the page script posts the typed fields with the layout form
// (or, for Customize and Done, which are links, in a separate small form to
// /layout/keep), named keep.<field>. The module keeps them here for that viewer, that
// screen and that email, and the screen fills them back in when it opens again.
//
// A kept draft is held in memory and never written to a log, a URL or the database.
// The key is the viewer's user id with the screen and the email it belongs to, so
// nothing to look it up by ever leaves the module. It is taken once, when the screen
// opens again, and runs out after keepFor.
//
// ponytail: memory, one process. A module restart between the layout post and the
// screen's reload drops the draft; the screen then opens as it would without it.
// Trigger: the email module runs as more than one process.

// keepFor is how long a kept draft waits for its screen to open again. The reload
// follows the post at once; the margin covers a slow core.
const keepFor = ten * minute

// keepMost bounds the drafts held at once and the fields of one draft, so a flood of
// posts can't grow memory without end.
const (
	keepMost       = hundred * ten
	keepFieldsMost = hundred * two
)

// keepPrefix names a kept field in a layout form post.
const keepPrefix = "keep."

// keptOn is a kept checkbox that was ticked; one left clear is kept as "".
const keptOn = "1"

// keptPages are the screens that keep what was typed.
var keptPages = map[string]bool{pageCompose: true}

type keptDraft struct {
	values  map[string]string
	expires time.Time
}

// keeper holds the kept drafts. The zero value is ready to use.
type keeper struct {
	mu     sync.Mutex
	drafts map[string]keptDraft
}

func keepKey(userID, page, where string) string {
	return userID + "\x00" + page + "\x00" + where
}

// put keeps values for the viewer's screen and email, in place of any kept before.
func (k *keeper) put(now time.Time, userID, page, where string, values map[string]string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.drafts == nil {
		k.drafts = map[string]keptDraft{}
	}
	for key, d := range k.drafts {
		if now.After(d.expires) {
			delete(k.drafts, key)
		}
	}
	key := keepKey(userID, page, where)
	if _, ok := k.drafts[key]; !ok && len(k.drafts) >= keepMost {
		return
	}
	k.drafts[key] = keptDraft{values: values, expires: now.Add(keepFor)}
}

// take gives back and forgets what was kept for the viewer's screen and email.
func (k *keeper) take(now time.Time, userID, page, where string) map[string]string {
	k.mu.Lock()
	defer k.mu.Unlock()
	key := keepKey(userID, page, where)
	d, ok := k.drafts[key]
	if !ok {
		return nil
	}
	delete(k.drafts, key)
	if now.After(d.expires) {
		return nil
	}
	return d.values
}

// keepFrom keeps the keep.<field> values a layout form post carries for v.
func (s *Server) keepFrom(r *http.Request, v Viewer) {
	page, where := r.PostFormValue("keep_page"), r.PostFormValue("keep_where")
	if !keptPages[page] {
		return
	}
	values := map[string]string{}
	for name, vs := range r.PostForm {
		field, ok := strings.CutPrefix(name, keepPrefix)
		if !ok || field == "" || len(vs) == zero {
			continue
		}
		if len(values) >= keepFieldsMost {
			break
		}
		values[field] = vs[len(vs)-one]
	}
	if len(values) == zero {
		return
	}
	s.kept.put(s.now(), v.UserID, page, where, values)
}

// keepBytes bounds a layout form post, which may carry a long email body.
const keepBytes = int64(one) << (ten * two)

// layoutForms takes the setup bar's and Customize buttons' forms. The kit changes the
// layout of the person the form's context field names, so that token is the one the
// module verifies; what the form keeps is kept for that person. The core gets at most
// layoutWait to answer the change, as a screen's layout read does; a core that never
// answers ends in the kit's "couldn't save" notice on the screen.
func (s *Server) layoutForms(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, keepBytes)
	if err := r.ParseForm(); err != nil {
		writePage(w, http.StatusBadRequest, "Email", messageBody("The form could not be read."))
		return
	}
	tok := r.PostFormValue(modulekit.ContextParam)
	if tok == "" {
		writePage(w, http.StatusUnauthorized, "Email", messageBody(errNoContext.Error()))
		return
	}
	v, err := s.verify(r.Context(), tok)
	if err != nil {
		status, _, detail := statusOf(err)
		writePage(w, status, "Email", messageBody(detail))
		return
	}
	s.keepFrom(r, v)
	if r.PathValue("action") == "keep" {
		http.Redirect(w, r, keepNext(r.PostFormValue("next"), v.Token), http.StatusSeeOther)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), layoutWait)
	defer cancel()
	modulekit.LayoutFormHandler(s.layoutClient()).ServeHTTP(w, r.WithContext(ctx))
}

// keepNext is where /layout/keep sends the frame: the Customize or Done link the person
// clicked, a module screen only, with the token this post was checked with. Anything
// else goes to the inbox.
func keepNext(next, tok string) string {
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil || !strings.HasPrefix(u.Path, ModulePrefix+"/") ||
		strings.Contains(u.Path, "//") || strings.Contains(u.Path, "..") || strings.Contains(next, `\`) || strings.HasPrefix(u.Path, ModulePrefix+"/api/") {
		u = &url.URL{Path: ModulePrefix + "/inbox"}
	}
	q := u.Query()
	q.Set(modulekit.ContextParam, tok)
	u.RawQuery = q.Encode()
	u.Fragment = ""
	return u.String()
}

// keptBox is what a screen draws for the page script: the screen and email its fields
// belong to, and each kept value as a carrier the script sends on with the next layout
// change. A carrier is never part of a form, so it is never sent anywhere else; a field
// drawn on the page wins over its carrier.
type keptBox struct {
	Page, Where string
	Carry       map[string]string
}

// keepWhere names the email a New email draft belongs to: its kind and the message it
// answers. The matter is not part of the name: E06 lets the person choose a matter
// while the draft is open, and the draft stays the draft across that change.
func keepWhere(d ComposeDraft) string {
	return d.Kind + " " + d.ReplyTo
}
