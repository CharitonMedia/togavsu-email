package server

import (
	"context"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/CharitonMedia/togavsu-email/internal/config"
	"github.com/CharitonMedia/togavsu-email/internal/coreapi"
	"github.com/CharitonMedia/togavsu-email/internal/provider"
	"github.com/CharitonMedia/togavsu-email/internal/render"
	"github.com/CharitonMedia/togavsu-email/internal/send"
	"github.com/CharitonMedia/togavsu-email/internal/store"
)

func ownAccountIDs(as []store.Account) []string {
	var out []string
	for _, a := range as {
		out = append(out, a.ID)
	}
	return out
}

// readable: a message the viewer may see in the queue or inbox, or one filed to a
// matter the core lets the viewer read.
func (s *Server) readable(ctx context.Context, v Viewer, id string) (store.Message, string, error) {
	m, err := s.Store.Message(ctx, id)
	if err != nil {
		return store.Message{}, "", errNotFound
	}
	label := ""
	if f, err := s.Store.Filing(ctx, m.ID); err == nil {
		if mt, err := s.Core.GetMatter(ctx, v.Auth(), f.MatterID); err == nil {
			if f.AttorneyOnly && !v.Staff() {
				return store.Message{}, "", errNotFound
			}
			return m, mt.Number + " " + mt.Name, nil
		}
		if m.Role == "personal" && m.OwnerUserID == v.UserID {
			return m, label, nil
		}
		return store.Message{}, "", errNotFound
	}
	if !mayView(v, m) {
		return store.Message{}, "", errNotFound
	}
	return m, label, nil
}

func (s *Server) inboxPage(w http.ResponseWriter, r *http.Request, v Viewer) error {
	if !v.Staff() {
		return errNotFound
	}
	ctx := r.Context()
	folder := r.URL.Query().Get("folder")
	if folder != "sent" {
		folder = "inbox"
	}
	own, err := s.Store.PersonalAccounts(ctx, v.UserID)
	if err != nil {
		return err
	}
	ids := ownAccountIDs(own)
	rows, err := s.Store.Inbox(ctx, ids, folder, inboxRows)
	if err != nil {
		return err
	}
	unread, err := s.Store.UnreadCount(ctx, ids)
	if err != nil {
		return err
	}
	return renderFrame(w, r, inboxTpl, map[string]any{"Title": "Mail", "Ctx": v.Token, "Folder": folder, "Rows": rows, "Unread": unread, "HasAccounts": len(own) > 0,
		"L": s.screen(r, v.Token, pageInbox)})
}

func (s *Server) inboxAPI(w http.ResponseWriter, r *http.Request, v Viewer) error {
	if !v.Staff() {
		return errNotFound
	}
	own, err := s.Store.PersonalAccounts(r.Context(), v.UserID)
	if err != nil {
		return err
	}
	folder := r.URL.Query().Get("folder")
	if folder != "sent" {
		folder = "inbox"
	}
	ids := ownAccountIDs(own)
	rows, err := s.Store.Inbox(r.Context(), ids, folder, inboxRows)
	if err != nil {
		return err
	}
	if rows == nil {
		rows = []store.Message{}
	}
	// unread and has_accounts are what the Inbox tab and widget show beside the rows.
	unread, err := s.Store.UnreadCount(r.Context(), ids)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": rows, "folder": folder, "unread": unread, "has_accounts": len(own) > zero})
	return nil
}

func (s *Server) messagePage(w http.ResponseWriter, r *http.Request, v Viewer) error {
	m, matter, err := s.readable(r.Context(), v, r.PathValue("id"))
	if err != nil {
		return err
	}
	var skip []string
	if !mayView(v, m) {
		skip = append(skip, "actions")
	}
	return renderFrame(w, r, messageViewTpl, map[string]any{"Title": m.Subject, "Ctx": v.Token, "M": m, "Matter": matter, "CanAct": mayView(v, m),
		"L": s.screen(r, v.Token, pageMessage, skip...)})
}

func (s *Server) messageAPI(w http.ResponseWriter, r *http.Request, v Viewer) error {
	m, matter, err := s.readable(r.Context(), v, r.PathValue("id"))
	if err != nil {
		return err
	}
	parts, err := s.Store.Parts(r.Context(), m.ID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"message": m, "parts": parts, "matter": matter})
	return nil
}

func (s *Server) markRead(w http.ResponseWriter, r *http.Request, v Viewer) error {
	ctx := r.Context()
	m, err := s.visibleMessage(ctx, v, r.PathValue("id"))
	if err != nil {
		return err
	}
	var b struct {
		Read bool `json:"read"`
	}
	if err := decode(r, &b); err != nil {
		return err
	}
	a, err := s.Store.Account(ctx, m.AccountID)
	if err != nil {
		return err
	}
	if atProvider(m) && a.Status != "paused" {
		p, err := s.Open(ctx, a)
		if err != nil {
			return err
		}
		if err := p.MarkRead(ctx, provider.ParseRef(m.ProviderRef), b.Read); err != nil {
			return err
		}
	}
	if err := s.Store.SetUnread(ctx, m.ID, !b.Read); err != nil {
		return err
	}
	return done(w, r, v, "/messages/"+m.ID, http.StatusOK, map[string]any{"id": m.ID, "unread": !b.Read})
}

// preview is the sanitized message as a self-contained document with a script-free,
// sandboxed policy.
func (s *Server) preview(w http.ResponseWriter, r *http.Request, v Viewer) error {
	m, _, err := s.readable(r.Context(), v, r.PathValue("id"))
	if err != nil {
		return err
	}
	var date = m.ReceivedAt
	if m.SentAt != nil {
		date = *m.SentAt
	}
	doc := render.Document(render.Header{From: m.FromHeader, To: strings.Join(m.ToAddrs, ", "), Cc: strings.Join(m.CcAddrs, ", "), Subject: m.Subject,
		Date: msTime(date)}, render.Sanitize(m.BodyHTML), m.BodyText)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", render.PreviewCSP)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(doc))
	return nil
}

func (s *Server) unfiledPage(w http.ResponseWriter, r *http.Request, v Viewer) error {
	ctx := r.Context()
	filter, account := r.URL.Query().Get("filter"), r.URL.Query().Get("account_id")
	ms, err := s.queue(ctx, v, filter, account, listMax)
	if err != nil {
		return err
	}
	var rows []QueueRow
	for _, m := range ms {
		row, err := s.row(ctx, v, m, one)
		if err != nil {
			return err
		}
		rows = append(rows, row)
	}
	var skip []string
	if len(rows) == zero || filter == "deferred" {
		skip = append(skip, "actions")
	}
	return renderFrame(w, r, unfiledTpl, map[string]any{"Title": "Unfiled email", "Ctx": v.Token, "Rows": rows, "Filter": filter, "AccountID": account,
		"L": s.screen(r, v.Token, pageUnfiled, skip...)})
}

func (s *Server) fileDialog(w http.ResponseWriter, r *http.Request, v Viewer) error {
	ctx := r.Context()
	m, err := s.visibleMessage(ctx, v, r.PathValue("id"))
	if err != nil {
		return err
	}
	row, err := s.row(ctx, v, m, zero)
	if err != nil {
		return err
	}
	// The suggested matters name their clients too, the way the search results do, so
	// the dialog tells similar matters apart before it files.
	for i := range row.Suggestions {
		row.Suggestions[i].Client = s.matterClient(ctx, v, row.Suggestions[i].MatterID)
	}
	// Find a matter: the core's scoped lookup (E06) — the matters the viewer may see
	// whose number, name or client's name holds the search, an exact number or id
	// first, and, with no search yet, the pickers' starting list.
	q := r.URL.Query().Get("q")
	found, more, err := s.Core.LookupMatters(ctx, v.Auth(), q)
	if err != nil {
		return err
	}
	if len(found) > matterPickRows {
		found, more = found[:matterPickRows], true
	}
	return renderFrame(w, r, fileTpl, map[string]any{"Title": "File email", "Ctx": v.Token, "M": m, "Row": row, "Q": q, "Found": found, "FoundMore": more,
		"L": s.screen(r, v.Token, pageFile), "GridClass": "even"})
}

func (s *Server) accountsPage(w http.ResponseWriter, r *http.Request, v Viewer) error {
	as, err := s.visibleAccounts(r.Context(), v)
	if err != nil {
		return err
	}
	p, err := s.Store.Prefs(r.Context(), v.UserID)
	if err != nil {
		return err
	}
	// After a failed notices save the browser is sent back here with ?notices=failed:
	// what was typed comes back once, over the saved preferences (keep.go), and the
	// notices panel says the save did not happen.
	failed := r.URL.Query().Get("notices") == "failed"
	if failed {
		for field, val := range s.kept.take(s.now(), v.UserID, pageAccounts, "") {
			switch field {
			case "signature_text":
				p.SignatureText = val
			case "notify_unfiled":
				p.NotifyUnfiled = val == "true"
			}
		}
	}
	var skip []string
	if !v.Admin() {
		skip = append(skip, "outlook")
	}
	data := map[string]any{"Title": "Mail accounts", "Ctx": v.Token, "Accounts": as, "Admin": v.Admin(), "Prefs": p, "L": s.screen(r, v.Token, pageAccounts, skip...)}
	if failed {
		data["NoticeWarning"] = "The preferences were not saved. The form keeps what you typed."
	}
	ms := s.mailServers(r.Context())
	if ms.Problem != "" {
		data["MailServerProblem"] = ms.Problem
	} else {
		for kind, sv := range map[string]*MailServerInfo{"IMAP": ms.IMAP, "SMTP": ms.SMTP} {
			data[kind+"Host"], data[kind+"Port"], data[kind+"Security"] = sv.Host, sv.Port, sv.Security
		}
	}
	return renderFrame(w, r, accountsTpl, data)
}

// MailServerInfo is one of the firm's admin-set mail servers with its default port
// and security.
type MailServerInfo struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Security string `json:"security"`
}

// MailServers is what the IMAP/SMTP connect form shows: the firm's servers, or the
// problem that stops an IMAP/SMTP account from connecting.
type MailServers struct {
	IMAP    *MailServerInfo `json:"imap,omitempty"`
	SMTP    *MailServerInfo `json:"smtp,omitempty"`
	Problem string          `json:"problem,omitempty"`
}

// mailServers reads the firm's IMAP and SMTP servers. An IMAP/SMTP account uses the
// firm's admin-set servers; the form shows them and says which setting to fill in when
// one is missing.
func (s *Server) mailServers(ctx context.Context) MailServers {
	st, err := s.Settings(ctx)
	if err != nil {
		return MailServers{Problem: "the firm's mail server settings can't be read right now. Try again."}
	}
	var out MailServers
	for _, m := range []config.MailServer{st.IMAPServer(), st.SMTPServer()} {
		host, _, err := m.Server()
		if err != nil {
			return MailServers{Problem: err.Error()}
		}
		port := m.DefaultPort()
		info := &MailServerInfo{Host: host, Port: port, Security: m.DefaultSecurity(port)}
		if m.Kind == "SMTP" {
			out.SMTP = info
		} else {
			out.IMAP = info
		}
	}
	return out
}

// Thread is a matter's filings in one thread.
type Thread struct {
	Key      string         `json:"thread_key"`
	Subject  string         `json:"subject"`
	Filings  []store.Filing `json:"filings"`
	LastMail int64          `json:"last_mail_at"`
}

func threads(fs []store.Filing) []Thread {
	by := map[string]*Thread{}
	var order []string
	for _, f := range fs {
		k := f.ThreadKey
		if k == "" {
			k = f.RFCMessageID
		}
		t, ok := by[k]
		if !ok {
			t = &Thread{Key: k, Subject: f.Subject}
			by[k] = t
			order = append(order, k)
		}
		t.Filings = append(t.Filings, f)
		if f.FiledAt > t.LastMail {
			t.LastMail = f.FiledAt
		}
	}
	out := []Thread{}
	for _, k := range order {
		t := by[k]
		sort.Slice(t.Filings, func(i, j int) bool { return t.Filings[i].FiledAt < t.Filings[j].FiledAt })
		out = append(out, *t)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].LastMail > out[j].LastMail })
	return out
}

// matterFilings reads a matter's filings once the core confirms the viewer may read
// the matter. A filing made firm only (attorney_only), before that choice was removed,
// is left out for anyone outside the firm; attorneys, staff and admins see them all.
func (s *Server) matterFilings(ctx context.Context, v Viewer, matterID string, limit int) ([]store.Filing, error) {
	if matterID == "" {
		return nil, fail(http.StatusBadRequest, "validation_failed", "open this from a matter")
	}
	if _, err := s.Core.GetMatter(ctx, v.Auth(), matterID); err != nil {
		return nil, err
	}
	fs, err := s.Store.MatterFilings(ctx, matterID, limit)
	if err != nil {
		return nil, err
	}
	out := []store.Filing{}
	for _, f := range fs {
		if f.AttorneyOnly && !v.Staff() {
			continue
		}
		out = append(out, f)
	}
	return out, nil
}

func (s *Server) matterPage(w http.ResponseWriter, r *http.Request, v Viewer) error {
	id := v.Matter
	if id == "" {
		id = r.URL.Query().Get("matter_id")
	}
	fs, err := s.matterFilings(r.Context(), v, id, listMax)
	if err != nil {
		return err
	}
	return renderFrame(w, r, matterTpl, map[string]any{"Title": "Mail", "Ctx": v.Token, "Threads": threads(fs), "MatterID": id, "L": s.screen(r, v.Token, pageMatter)})
}

func (s *Server) recentPage(w http.ResponseWriter, r *http.Request, v Viewer) error {
	id := v.Matter
	if id == "" {
		id = r.URL.Query().Get("matter_id")
	}
	fs, err := s.matterFilings(r.Context(), v, id, matterRecentRows)
	if err != nil {
		return err
	}
	return renderFrame(w, r, recentTpl, map[string]any{"Title": "Recent mail", "Ctx": v.Token, "Filings": fs})
}

func (s *Server) matterMail(w http.ResponseWriter, r *http.Request, v Viewer) error {
	fs, err := s.matterFilings(r.Context(), v, r.PathValue("id"), listMax)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"threads": threads(fs)})
	return nil
}

// primaryClientAddress finds the matter's primary client's primary address.
func (s *Server) primaryClientAddress(ctx context.Context, v Viewer, matterID string) string {
	ps, err := s.Core.Parties(ctx, v.Auth(), matterID)
	if err != nil {
		return ""
	}
	sort.SliceStable(ps, func(i, j int) bool { return ps[i].Primary && !ps[j].Primary })
	for _, p := range ps {
		if p.Role != "client" {
			continue
		}
		es, err := s.Core.ContactEmails(ctx, v.Auth(), p.ContactID)
		if err != nil {
			continue
		}
		sort.SliceStable(es, func(i, j int) bool { return es[i].Primary && !es[j].Primary })
		for _, e := range es {
			if e.EffectiveTo == nil {
				return e.Email
			}
		}
	}
	return ""
}

// matterClient names a matter's client the way the core's matter lookup does: the
// primary client party's contact, or, when none is primary, the client added first.
// It is best effort — a matter with no client, or a core that can't answer, names
// none — for the screens that show a matter's client beside it before filing.
func (s *Server) matterClient(ctx context.Context, v Viewer, matterID string) string {
	ps, err := s.Core.Parties(ctx, v.Auth(), matterID)
	if err != nil {
		return ""
	}
	sort.SliceStable(ps, func(i, j int) bool { return ps[i].Primary && !ps[j].Primary })
	for _, p := range ps {
		if p.Role != "client" {
			continue
		}
		ct, err := s.Core.GetContact(ctx, v.Auth(), p.ContactID)
		if err != nil {
			continue
		}
		if name := strings.TrimSpace(ct.FullName); name != "" {
			return name
		}
	}
	return ""
}

func quote(m store.Message) string {
	var b strings.Builder
	b.WriteString("\n\nOn " + msTime(m.ReceivedAt).Format("Jan 2, 2006") + ", " + m.FromHeader + " wrote:\n")
	for _, l := range strings.Split(strings.TrimSpace(m.BodyText), "\n") {
		b.WriteString("> " + l + "\n")
	}
	return b.String()
}

// ComposeDraft is what the compose screen fills in before the viewer types: for a
// reply or forward the quoted message, for a matter its client's address and the files
// that may be attached, the accounts the viewer may send from, and a fresh
// idempotency key. A bot reads it from GET /api/compose and sends with POST /api/send.
type ComposeDraft struct {
	Kind           string          `json:"kind"`
	ReplyTo        string          `json:"reply_to,omitempty"`
	To             string          `json:"to"`
	Cc             string          `json:"cc"`
	Subject        string          `json:"subject"`
	Body           string          `json:"body"`
	Matter         *coreapi.Matter `json:"matter,omitempty"`
	Files          []coreapi.File  `json:"files"`
	Accounts       []store.Account `json:"accounts"`
	IdempotencyKey string          `json:"idempotency_key"`
	// MatterGone says the matter the address named (matter_id, or the message being
	// answered's) is not available to the viewer: deleted, or out of scope. The screen
	// then warns and offers the matter search again (E06) instead of failing.
	MatterGone bool `json:"matter_gone,omitempty"`
	heading    string
}

// composeDraft builds the compose screen's draft from its query: matter_id, reply_to,
// kind (reply or forward) and all (reply to all).
func (s *Server) composeDraft(ctx context.Context, v Viewer, q url.Values) (ComposeDraft, error) {
	if !v.Staff() {
		return ComposeDraft{}, errNotFound
	}
	d := ComposeDraft{Kind: "quick", heading: "New email", IdempotencyKey: "c-" + randomKey(), Files: []coreapi.File{}, Accounts: []store.Account{}}
	pickMatter := q.Get("pick_matter") != ""
	matterID := q.Get("matter_id")
	if matterID == "" && !pickMatter {
		matterID = v.Matter
	}
	if id := q.Get("reply_to"); id != "" {
		m, err := s.visibleMessage(ctx, v, id)
		if err != nil {
			return ComposeDraft{}, err
		}
		kind := q.Get("kind")
		if kind != "forward" {
			kind = "reply"
		}
		d.Kind, d.ReplyTo = kind, m.ID
		subj := m.Subject
		if kind == "reply" {
			if !strings.HasPrefix(strings.ToLower(subj), "re:") {
				subj = "Re: " + subj
			}
			if q.Get("all") != "" {
				own := map[string]bool{strings.ToLower(m.AccountAddress): true}
				var cc []string
				for _, a := range append(append([]string{}, m.ToAddrs...), m.CcAddrs...) {
					if !own[a] && a != m.FromAddr {
						cc = append(cc, a)
					}
				}
				d.Cc = strings.Join(cc, ", ")
			}
			d.To = m.FromAddr
			d.heading = "Reply"
		} else {
			if !strings.HasPrefix(strings.ToLower(subj), "fwd:") {
				subj = "Fwd: " + subj
			}
			d.heading = "Forward"
		}
		d.Subject, d.Body = subj, quote(m)
		if f, err := s.Store.Filing(ctx, m.ID); err == nil && matterID == "" && !pickMatter {
			matterID = f.MatterID
		}
	}
	if matterID != "" {
		mt, err := s.Core.GetMatter(ctx, v.Auth(), matterID)
		if err != nil {
			// The matter the address named is gone or out of the viewer's scope (E06):
			// the screen says so and offers the matter search again, rather than the
			// whole compose failing. Any other core problem still fails the screen.
			if coreapi.IsNotFound(err) || coreapi.StatusOf(err) == http.StatusForbidden {
				d.MatterGone = true
			} else {
				return ComposeDraft{}, err
			}
		} else {
			d.Matter = &mt
			if files, err := s.Core.ListFiles(ctx, v.Auth(), matterID); err == nil && files != nil {
				d.Files = files
			}
			if d.ReplyTo == "" {
				d.To = s.primaryClientAddress(ctx, v, matterID)
			}
		}
	}
	if own, err := s.Store.PersonalAccounts(ctx, v.UserID); err == nil {
		for _, a := range own {
			if a.CanSend {
				d.Accounts = append(d.Accounts, a)
			}
		}
	}
	if p, err := s.Store.Prefs(ctx, v.UserID); err == nil && p.SignatureText != "" && d.ReplyTo == "" {
		d.Body = "\n\n-- \n" + p.SignatureText
	}
	return d, nil
}

func (s *Server) composePage(w http.ResponseWriter, r *http.Request, v Viewer) error {
	d, err := s.composeDraft(r.Context(), v, r.URL.Query())
	if err != nil {
		return err
	}
	var skip []string
	if len(d.Files) == zero {
		skip = append(skip, "attach")
	}
	sc := s.screen(r, v.Token, pageCompose, skip...)
	// What the person typed before a layout change comes back (keep.go). The matter is
	// no part of the key: E06 lets the person choose a matter while the draft is open.
	where := keepWhere(d)
	kept := s.kept.take(s.now(), v.UserID, pageCompose, where)
	var bcc, accountID string
	matterQuery := r.URL.Query().Get("matter_q")
	for field, val := range kept {
		switch field {
		case "to":
			d.To = val
		case "cc":
			d.Cc = val
		case "bcc":
			bcc = val
		case "subject":
			d.Subject = val
		case "body":
			d.Body = val
		case "account_id":
			accountID = val
		// The matter search's own text comes back with the draft (E06), when the
		// address didn't carry it.
		case "matter_q":
			if matterQuery == "" {
				matterQuery = val
			}
		}
	}
	chosen := map[string]bool{}
	var hiddenFiles []coreapi.File
	for _, f := range d.Files {
		if kept["file:"+f.ID] == keptOn {
			chosen[f.ID] = true
			// Files chosen in a hidden Attachments panel are still sent, so the screen
			// names them next to Send.
			if !sc.Visible("attach") {
				hiddenFiles = append(hiddenFiles, f)
			}
		}
	}
	// The matter search (E06): with no matter chosen, the screen lists the matters the
	// search finds — number, name, client and status — or, with no search yet, the
	// first matters in the pickers' order. Choosing one reloads the screen with it set,
	// and the draft and the attachments come back with it (keep.go): choosing never
	// drops what was typed.
	var hits []coreapi.MatterHit
	var more bool
	if d.Matter == nil {
		hits, more, err = s.Core.LookupMatters(r.Context(), v.Auth(), matterQuery)
		if err != nil {
			return err
		}
		if len(hits) > matterPickRows {
			hits, more = hits[:matterPickRows], true
		}
	}
	data := map[string]any{"Title": "New email", "Heading": d.heading, "Ctx": v.Token, "Kind": d.Kind, "Key": d.IdempotencyKey,
		"ReplyTo": d.ReplyTo, "To": d.To, "Cc": d.Cc, "Bcc": bcc, "Subject": d.Subject, "Body": d.Body, "Files": d.Files, "Accounts": d.Accounts,
		"AccountID": accountID, "MatterQuery": matterQuery, "MatterHits": hits, "MatterMore": more,
		"MatterGone": d.MatterGone, "Chosen": chosen, "HiddenFiles": hiddenFiles,
		"Keep": keptBox{Page: pageCompose, Where: where, Carry: kept},
		"L":    sc, "SendBlocked": sendBlocked(sc)}
	if d.Matter != nil {
		data["Matter"] = d.Matter
		data["MatterClient"] = s.matterClient(r.Context(), v, d.Matter.ID)
	}
	if r.URL.Query().Get("sent") != "" {
		data["Error"] = "Sent."
	}
	return renderFrame(w, r, composeTpl, data)
}

// composeNeeds are the compose panels whose fields every email carries: the recipients,
// the subject (a reply's "Re:" subject is filled in there), and the message (a reply's
// quote and the signature). A hidden one would send what the person can't see, or leave
// it out without a word, so Send waits until those panels are shown.
var composeNeeds = []string{"recipients", "subject", "message"}

// sendBlocked is the line that says which hidden panels to show before sending, or "".
func sendBlocked(sc screen) string {
	var titles []string
	for _, p := range sc.v.Arrangement.Panels {
		for _, id := range composeNeeds {
			if p.ID == id && p.Hidden {
				titles = append(titles, p.Title)
			}
		}
	}
	switch len(titles) {
	case zero:
		return ""
	case one:
		return "To send, show the " + titles[zero] + " panel. Click Customize, then Show."
	case two:
		return "To send, show the " + titles[zero] + " and " + titles[one] + " panels. Click Customize, then Show."
	}
	return "To send, show the " + strings.Join(titles[:len(titles)-one], ", ") + ", and " + titles[len(titles)-one] + " panels. Click Customize, then Show."
}

// composeAPI answers the compose screen's draft as JSON.
func (s *Server) composeAPI(w http.ResponseWriter, r *http.Request, v Viewer) error {
	d, err := s.composeDraft(r.Context(), v, r.URL.Query())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, d)
	return nil
}

type sendBody struct {
	Kind           string   `json:"kind"`
	AccountID      string   `json:"account_id"`
	To             any      `json:"to"`
	Cc             any      `json:"cc"`
	Bcc            any      `json:"bcc"`
	Subject        string   `json:"subject"`
	Body           string   `json:"body"`
	MatterID       string   `json:"matter_id"`
	FileIDs        []string `json:"file_ids"`
	ReplyTo        string   `json:"reply_to"`
	IdempotencyKey string   `json:"idempotency_key"`
}

func strList(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case []any:
		var out []string
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func (s *Server) sendAPI(w http.ResponseWriter, r *http.Request, v Viewer) error {
	if !v.Staff() {
		return errNotFound
	}
	var b sendBody
	if err := decode(r, &b); err != nil {
		return err
	}
	if k := r.Header.Get("Idempotency-Key"); k != "" {
		b.IdempotencyKey = k
	}
	res, err := s.Sender.Send(r.Context(), v.send(), send.Compose{Kind: b.Kind, AccountID: b.AccountID, To: strList(b.To), Cc: strList(b.Cc), Bcc: strList(b.Bcc),
		Subject: b.Subject, Body: b.Body, MatterID: strings.TrimSpace(b.MatterID), FileIDs: b.FileIDs, ReplyTo: b.ReplyTo, IdempotencyKey: b.IdempotencyKey})
	if err != nil {
		return err
	}
	return done(w, r, v, "/compose?sent=1", http.StatusOK, res)
}

func (s *Server) inboxWidget(w http.ResponseWriter, r *http.Request, v Viewer) error {
	if !v.Staff() {
		return errNotFound
	}
	ctx := r.Context()
	own, err := s.Store.PersonalAccounts(ctx, v.UserID)
	if err != nil {
		return err
	}
	folder := r.URL.Query().Get("folder")
	if folder != "sent" {
		folder = "inbox"
	}
	ids := ownAccountIDs(own)
	rows, err := s.Store.Inbox(ctx, ids, folder, inboxWidgetRows)
	if err != nil {
		return err
	}
	unread, err := s.Store.UnreadCount(ctx, ids)
	if err != nil {
		return err
	}
	q, err := s.queue(ctx, v, "", "", zero)
	if err != nil {
		return err
	}
	return renderFrame(w, r, widgetInboxTpl, map[string]any{"Title": "Inbox", "Rows": rows, "Unread": unread, "Unfiled": len(q), "HasAccounts": len(own) > 0})
}

func (s *Server) unfiledWidget(w http.ResponseWriter, r *http.Request, v Viewer) error {
	ctx := r.Context()
	ms, err := s.queue(ctx, v, "", r.URL.Query().Get("account_id"), unfiledWidgetRows)
	if err != nil {
		return err
	}
	var rows []QueueRow
	for _, m := range ms {
		row, err := s.row(ctx, v, m, one)
		if err != nil {
			return err
		}
		rows = append(rows, row)
	}
	return renderFrame(w, r, widgetUnfiledTpl, map[string]any{"Title": "Unfiled email", "Rows": rows})
}

// Search matches subject, from, to and body. Filed messages come back only when the
// core lets the viewer read their matter; personal mail only to its owner; firm queue
// rows only to staff.
func (s *Server) Search(ctx context.Context, v Viewer, q string) ([]store.Message, error) {
	out := []store.Message{}
	if strings.TrimSpace(q) == "" || !v.Staff() {
		return out, nil
	}
	ms, err := s.Store.Search(ctx, q, listMax)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, m := range ms {
		ids = append(ids, m.ID)
	}
	filed, err := s.Store.FilingsOf(ctx, ids)
	if err != nil {
		return nil, err
	}
	canRead := map[string]bool{}
	for _, m := range ms {
		if len(out) >= SearchLimit {
			break
		}
		if f, ok := filed[m.ID]; ok {
			seen, known := canRead[f.MatterID]
			if !known {
				_, err := s.Core.GetMatter(ctx, v.Auth(), f.MatterID)
				seen = err == nil
				canRead[f.MatterID] = seen
			}
			if seen && (!f.AttorneyOnly || v.Staff()) {
				out = append(out, m)
			}
			continue
		}
		if m.Role == "personal" {
			if m.OwnerUserID == v.UserID {
				out = append(out, m)
			}
			continue
		}
		if m.Status == "unfiled" || m.Status == "deferred" || m.Status == "error" {
			out = append(out, m)
		}
	}
	return out, nil
}

func (s *Server) searchPage(w http.ResponseWriter, r *http.Request, v Viewer) error {
	q := r.URL.Query().Get("q")
	rows, err := s.Search(r.Context(), v, q)
	if err != nil {
		return err
	}
	return renderFrame(w, r, searchTpl, map[string]any{"Title": "Search email", "Ctx": v.Token, "Q": q, "Rows": rows})
}

func (s *Server) searchAPI(w http.ResponseWriter, r *http.Request, v Viewer) error {
	rows, err := s.Search(r.Context(), v, r.URL.Query().Get("q"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": rows})
	return nil
}
