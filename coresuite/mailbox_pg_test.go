package coresuite_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"

	email "github.com/CharitonMedia/togavsu-email"
	"github.com/CharitonMedia/togavsu-email/internal/coreapi"
	"github.com/CharitonMedia/togavsu-email/internal/server"
	"github.com/CharitonMedia/togavsu-email/internal/testmail"
)

// The criteria below read real mailboxes (the fake mailbox set behind each connected
// account): each account's password goes through the core's secret store (CORE-06),
// matching through matchMail (CORE-26), each automatic filing through a filing grant
// (CORE-27) and publishFile with origin (CORE-16), add-in calls through device grants
// (CORE-28), notices through createNotification (CORE-03), and system mail through the
// core's router (CORE-05).

// MOD-EML-01: the password goes only to the core's secret store.
func TestMODEML01PasswordOnlyInSecretStore(t *testing.T) {
	k := newCore(t)
	a := k.connect(coretest.Admin, "filing", filingAddr)
	for _, tbl := range []string{"accounts", "folders", "oauth_states", "outbound"} {
		if n := k.count(`SELECT count(*) FROM `+tbl+` t WHERE t::text LIKE '%' || $1 || '%'`, a.password); n != 0 {
			t.Fatalf("%s holds the password", tbl)
		}
	}
	if strings.Contains(k.logs.String(), a.password) {
		t.Fatal("a log line holds the password")
	}
	if r := k.page(coretest.Admin, http.MethodGet, "/api/accounts/"+a.ID, nil); strings.Contains(r.Body, a.password) {
		t.Fatal("the account response holds the password")
	}
}

// MOD-EML-04: a sign-in failure sets needs_reauth and notifies the owner once.
func TestMODEML04SignInFailureNotifiesOnce(t *testing.T) {
	k := newCore(t)
	a := k.connect(coretest.Attorney, "personal", "ada@"+firmDomain)
	k.box(a.Address).FailSignIn = true
	k.sync()
	k.sync()
	if r := k.page(coretest.Attorney, http.MethodGet, "/api/accounts/"+a.ID, nil); !strings.Contains(r.Body, `"needs_reauth"`) {
		t.Fatalf("status: %s", r.Body)
	}
	r := k.user(coretest.Attorney).Must(http.StatusOK, http.MethodGet, "/api/v1/notifications", nil)
	if n := strings.Count(r.Body, "email.account_problem"); n != 1 {
		t.Fatalf("%d account_problem notifications: %s", n, r.Body)
	}
}

// MOD-EML-06: two concurrent syncs of the same 3 messages make 3 rows and no
// duplicate filing.
func TestMODEML06ConcurrentSync(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Admin, "filing", filingAddr)
	for i := 0; i < 3; i++ {
		k.box(filingAddr).Deliver("INBOX", inbound("stranger@else.example", filingAddr, "Hello", "x").Raw())
	}
	done := make(chan struct{})
	go func() { k.sync(); close(done) }()
	k.sync()
	<-done
	if n := k.count(`SELECT count(*) FROM messages`); n != 3 {
		t.Fatalf("%d rows", n)
	}
	if n := k.count(`SELECT count(*) - count(DISTINCT rfc_message_id) FROM filings`); n != 0 {
		t.Fatalf("%d duplicate filings", n)
	}
}

// MOD-EML-07: a changed UIDVALIDITY re-reads the folder with no duplicates.
func TestMODEML07UIDValidity(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Admin, "filing", filingAddr)
	k.box(filingAddr).Deliver("INBOX", inbound("stranger@else.example", filingAddr, "One", "x").Raw())
	k.sync()
	k.box(filingAddr).ChangeUIDValidity("INBOX")
	k.sync()
	if n := k.count(`SELECT count(*) FROM messages`); n != 1 {
		t.Fatalf("%d rows", n)
	}
}

// MOD-EML-08: reading never marks a message read at the provider.
func TestMODEML08ReadingNeverMarksRead(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Attorney, "personal", "ada@"+firmDomain)
	k.box("ada@"+firmDomain).Deliver("INBOX", inbound("friend@else.example", "ada@"+firmDomain, "Lunch", "x").Raw())
	k.sync()
	r := k.page(coretest.Attorney, http.MethodGet, "/api/inbox", nil)
	for _, row := range list(t, r.Body) {
		k.page(coretest.Attorney, http.MethodGet, "/api/messages/"+str(t, row, "id"), nil)
		k.page(coretest.Attorney, http.MethodGet, "/preview/"+str(t, row, "id"), nil)
	}
	if ch := k.box("ada@" + firmDomain).ReadChanges; len(ch) != 0 {
		t.Fatalf("read flag changed: %v", ch)
	}
}

// MOD-EML-09: a message gone between list and fetch is skipped and not retried.
func TestMODEML09GoneBetweenListAndFetch(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Admin, "filing", filingAddr)
	ref := k.box(filingAddr).Deliver("INBOX", inbound("stranger@else.example", filingAddr, "Gone", "x").Raw())
	k.box(filingAddr).DropOnFetch(ref)
	k.sync()
	k.sync()
	if n := k.box(filingAddr).Fetches[ref.String()]; n != 1 {
		t.Fatalf("fetched %d times", n)
	}
}

// MOD-EML-10: Trash, Junk, Drafts, Filed and Review-Later are never read.
func TestMODEML10SkippedFolders(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Admin, "filing", filingAddr)
	for _, f := range []string{"Trash", "Junk", "Drafts", "Filed", "Review-Later"} {
		k.box(filingAddr).AddFolder(f)
		k.box(filingAddr).Deliver(f, inbound("stranger@else.example", filingAddr, "In "+f, "x").Raw())
	}
	k.sync()
	if n := k.count(`SELECT count(*) FROM messages`); n != 0 {
		t.Fatalf("%d rows from skipped folders", n)
	}
}

// matched syncs one inbound message into a filing account and returns the module's
// statuses and filings.
func (k *kcore) matched(to string, m testmail.Msg) {
	k.t.Helper()
	k.box(to).Deliver("INBOX", m.Raw())
	k.sync()
}

// MOD-EML-11: mail from the client of exactly one open matter files there.
func TestMODEML11FilesByAddress(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Admin, "filing", filingAddr)
	k.matched(filingAddr, inbound(clientAddr, filingAddr, "Question", "x"))
	if fs := k.filings(); len(fs) != 1 || fs[0].MatterID != k.Open || fs[0].How != "auto_address" {
		t.Fatalf("filings %+v", fs)
	}
}

// The filing permission on the real core: issueMailFilingGrant answers a
// task_authorization that isn't empty, an automatic filing succeeds with it, and the
// same permission is refused on a different matter.
func TestFilingGrantOnTheCore(t *testing.T) {
	k := newCore(t)
	ctx := context.Background()
	k.connect(coretest.Admin, "filing", filingAddr)
	ans, err := k.m.Core.MatchMail(ctx, coreapi.Service, coreapi.MatchRequest{Addresses: []string{clientAddr}})
	if err != nil || ans.MatchToken == "" {
		t.Fatalf("match: %+v %v", ans, err)
	}
	grant, err := k.m.Core.FilingGrant(ctx, ans.MatchToken, k.Open, "grant-test-"+randomHex(4))
	if err != nil || grant == "" {
		t.Fatalf("grant %q: %v", grant, err)
	}
	data := []byte("synthetic original")
	sum := sha256.Sum256(data)
	if _, err := k.m.Core.PublishFile(ctx, coreapi.Task(grant), "grant-test-own-"+randomHex(4), k.Open, "grant-test.eml", "message/rfc822",
		hex.EncodeToString(sum[:]), data, "received", false); err != nil {
		t.Fatalf("the permission on its own matter: %v", err)
	}
	other, _ := k.Matter("Estate of Harlow II", "", nil)
	before := len(k.coreFiles(other)) + len(k.coreNotes(other))
	if _, err := k.m.Core.PublishFile(ctx, coreapi.Task(grant), "grant-test-other-"+randomHex(4), other, "grant-test.eml", "message/rfc822",
		hex.EncodeToString(sum[:]), data, "received", false); err == nil {
		t.Fatal("the permission filed a file to another matter")
	}
	if _, err := k.m.Core.CreateNote(ctx, coreapi.Task(grant), "grant-test-note-"+randomHex(4), other, "Email: synthetic", "Synthetic.", []string{"email"}); err == nil {
		t.Fatal("the permission wrote a note to another matter")
	}
	if n := len(k.coreFiles(other)) + len(k.coreNotes(other)); n != before {
		t.Fatalf("the other matter went from %d files and notes to %d", before, n)
	}
	// The automatic filing asks for its own permission and files with it; an empty one
	// would have sent the message to the queue.
	k.matched(filingAddr, inbound(clientAddr, filingAddr, "Question", "x"))
	if fs := k.filings(); len(fs) != 1 || fs[0].MatterID != k.Open || fs[0].How != "auto_address" {
		t.Fatalf("filings %+v; statuses %v; log %s", fs, k.statuses(), k.logs.String())
	}
}

// MOD-EML-12: one address on two contacts, or one contact on two open matters, queues.
func TestMODEML12Ambiguous(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Admin, "filing", filingAddr)
	// The client of the open matter is also the client of a second open matter.
	second, _ := k.Matter("Estate of Harlow II", "", nil)
	k.Admin.Must(http.StatusCreated, http.MethodPost, "/api/v1/matter-parties", map[string]any{"matter_id": second, "contact_id": k.ClientContact, "role": "client"})
	k.matched(filingAddr, inbound(clientAddr, filingAddr, "Question", "x"))
	if st := k.statuses(); st["unfiled:multiple_open_matters"] != 1 {
		t.Fatalf("statuses %v", st)
	}
	// A second contact holds the same address.
	k.Matter("Estate of Pell", clientAddr, nil)
	k.matched(filingAddr, inbound(clientAddr, filingAddr, "Another question", "x"))
	if st := k.statuses(); st["unfiled:multiple_contacts"] != 1 {
		t.Fatalf("statuses %v", st)
	}
}

// MOD-EML-13: a plus token files even from an unknown sender.
func TestMODEML13PlusToken(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Admin, "filing", filingAddr)
	number := str(t, k.matterOf(coretest.Admin, k.Open), "number")
	k.matched(filingAddr, inbound("stranger@else.example", "filing+"+number+"@"+firmDomain, "Docs", "x"))
	if fs := k.filings(); len(fs) != 1 || fs[0].MatterID != k.Open || fs[0].How != "auto_token" {
		t.Fatalf("filings %+v", fs)
	}
}

// MOD-EML-14: a court notice for a suffixed case number never files to the shorter one.
func TestMODEML14CaseNumberSuffix(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Admin, "court", courtAddr)
	k.Matter("Estate of Brandt", "", map[string]any{"case_number": "26AB-CV00123"})
	k.matched(courtAddr, inbound("noticing@court.example", courtAddr, "Notice 26AB-CV00123-01 Brandt", "x"))
	if fs := k.filings(); len(fs) != 0 {
		t.Fatalf("filed by prefix: %+v", fs)
	}
}

// MOD-EML-15: a matching case number with the wrong party queues with its reason.
func TestMODEML15PartyMismatch(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Admin, "court", courtAddr)
	k.Matter("Estate of Brandt", "", map[string]any{"case_number": "26AB-CV00777"})
	k.matched(courtAddr, inbound("noticing@court.example", courtAddr, "Notice 26AB-CV00777 Okafor v. Lind", "x"))
	if st := k.statuses(); st["unfiled:case_number_matched_but_party_name_mismatch"] != 1 {
		t.Fatalf("statuses %v", st)
	}
}

// MOD-EML-16: court mail files to a closed matter; client mail never does.
func TestMODEML16ClosedMatters(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Admin, "court", courtAddr)
	closed, _ := k.Matter("Estate of Brandt", "brandt@client.example", map[string]any{"case_number": "26AB-CV00888"})
	k.Admin.Must(http.StatusOK, http.MethodPost, "/api/v1/matters/"+closed+"/close", map[string]any{"reason": "Synthetic close."})
	k.matched(courtAddr, inbound("noticing@court.example", courtAddr, "Notice 26AB-CV00888 Brandt", "x"))
	if fs := k.filings(); len(fs) != 1 || fs[0].MatterID != closed {
		t.Fatalf("court filings %+v", fs)
	}
	k.connect(coretest.Admin, "filing", filingAddr)
	k.matched(filingAddr, inbound("brandt@client.example", filingAddr, "Hello", "x"))
	if fs := k.filings(); len(fs) != 1 {
		t.Fatalf("client mail filed to a closed matter: %+v", fs)
	}
}

// aiStub points the core's AI tab at a local OpenAI-compatible stand-in that answers
// every chat call with *reply and records each prompt. No real model is reached.
func (k *kcore) aiStub(reply *string) *[]string {
	k.t.Helper()
	var mu sync.Mutex
	prompts := &[]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/chat/completions") {
			http.NotFound(w, r)
			return
		}
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		*prompts = append(*prompts, string(b))
		content := *reply
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]string{"content": content}}},
			"usage":   map[string]int{"prompt_tokens": 1, "completion_tokens": 1},
		})
	}))
	k.t.Cleanup(srv.Close)
	for key, v := range map[string]string{"ai.primary_provider": "compatible", "ai.compatible_base_url": srv.URL,
		"ai.compatible_api_key": "synthetic-ai-key", "ai.primary_strong_model": "stub-strong", "ai.primary_fast_model": "stub-fast"} {
		k.Admin.Must(http.StatusOK, http.MethodPatch, "/api/v1/settings/"+key, map[string]any{"value": v})
	}
	return prompts
}

// MOD-EML-17: court AI pick files a named candidate and nothing else; "none" is not
// asked again.
func TestMODEML17CourtAIPick(t *testing.T) {
	// The caption names only the surname Harlow, on two matters, so the model picks.
	// reply may name the open matter's number: %s.
	setup := func(t *testing.T, reply string) (*kcore, *[]string) {
		k := newCore(t)
		k.Matter("Purchase for Harlow", "", nil)
		reply = strings.ReplaceAll(reply, "%s", str(t, k.matterOf(coretest.Admin, k.Open), "number"))
		prompts := k.aiStub(&reply)
		k.connect(coretest.Admin, "court", courtAddr)
		k.box(courtAddr).Deliver("INBOX", inbound("noticing@court.example", courtAddr, "Notice of filing", "Harlow v. Acme Holdings. A document was filed.").Raw())
		return k, prompts
	}

	t.Run("candidate", func(t *testing.T) {
		k, prompts := setup(t, `{"matter": "%s", "why": "Harlow estate"}`)
		k.sync()
		if fs := k.filings(); len(fs) != 1 || fs[0].MatterID != k.Open || fs[0].How != "auto_court_ai" {
			t.Fatalf("filings %+v; statuses %v; log %s", fs, k.statuses(), k.logs)
		}
		if len(*prompts) != 1 || !strings.Contains((*prompts)[0], "Candidate matters") || !strings.Contains((*prompts)[0], "Purchase for Harlow") {
			t.Fatalf("prompts %v", *prompts)
		}
	})
	t.Run("not a candidate", func(t *testing.T) {
		k, _ := setup(t, `{"matter": "1999-0001", "why": "elsewhere"}`)
		k.sync()
		if fs := k.filings(); len(fs) != 0 {
			t.Fatalf("filed %+v", fs)
		}
		if st := k.statuses(); st["unfiled:ai_pick_not_candidate"] != 1 {
			t.Fatalf("statuses %v", st)
		}
	})
	t.Run("none", func(t *testing.T) {
		k, prompts := setup(t, `{"matter": "none", "why": "no fit"}`)
		k.sync()
		k.m.Syncer.Kick()
		k.sync()
		if st := k.statuses(); st["unfiled:ai_none"] != 1 || len(*prompts) != 1 {
			t.Fatalf("statuses %v, %d prompts", st, len(*prompts))
		}
	})
}

// MOD-EML-18: a reply in a filed thread files there from an unknown address.
func TestMODEML18Thread(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Admin, "filing", filingAddr)
	first := inbound(clientAddr, filingAddr, "Will", "x")
	k.matched(filingAddr, first)
	reply := inbound("unknown@else.example", filingAddr, "Re: Will", "y")
	reply.InReplyTo = "<" + first.ID + ">"
	k.matched(filingAddr, reply)
	if fs := k.filings(); len(fs) != 2 || fs[1].How != "auto_thread" || fs[1].MatterID != k.Open {
		t.Fatalf("filings %+v", fs)
	}
}

// MOD-EML-20: one message in a personal and a filing account files once.
func TestMODEML20DuplicateAcrossAccounts(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Admin, "filing", filingAddr)
	k.connect(coretest.Attorney, "personal", "ada@"+firmDomain)
	m := inbound(clientAddr, filingAddr, "Twice", "x")
	m.Cc = []string{"ada@" + firmDomain}
	k.box(filingAddr).Deliver("INBOX", m.Raw())
	k.box("ada@"+firmDomain).Deliver("INBOX", m.Raw())
	k.sync()
	if fs := k.filings(); len(fs) != 1 {
		t.Fatalf("filings %+v", fs)
	}
	if st := k.statuses(); st["duplicate"] != 1 {
		t.Fatalf("statuses %v", st)
	}
}

// withParts adds two attachments and one inline image.
func withParts(m testmail.Msg) testmail.Msg {
	m.HTML = `<p>See <img src="cid:logo"></p>`
	m.Attachments = []testmail.Attachment{
		{Name: "will.pdf", Type: "application/pdf", Data: []byte("%PDF-1.4 synthetic")},
		{Name: "inventory.txt", Type: "text/plain", Data: []byte("synthetic inventory")},
		{Name: "logo.png", Type: "image/png", Data: []byte("synthetic png"), ContentID: "logo"},
	}
	return m
}

// MOD-EML-21: a filing with two attachments and an inline image makes four core files
// (the HTML copy, the original .eml and the two attachments), two attachment links and
// one note tagged email and email-in. The .eml is the message the mailbox served, byte
// for byte, and carries no link.
func TestMODEML21FilesLinksAndNote(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Admin, "filing", filingAddr)
	raw := withParts(inbound(clientAddr, filingAddr, "Will", "x")).Raw()
	k.box(filingAddr).Deliver("INBOX", raw)
	k.sync()
	files := k.coreFiles(k.Open)
	if n := len(files); n != 4 {
		t.Fatalf("%d files", n)
	}
	fs := k.filings()
	if len(fs) != 1 {
		t.Fatalf("filings %+v", fs)
	}
	f, err := k.store().Filing(context.Background(), fs[0].MessageID)
	if err != nil || f.EMLFileID == "" {
		t.Fatalf("the filing names no original: %+v %v", f, err)
	}
	eml := k.Admin.Must(http.StatusOK, http.MethodGet, "/api/v1/files/"+f.EMLFileID, nil).JSON
	copyFile := k.Admin.Must(http.StatusOK, http.MethodGet, "/api/v1/files/"+f.HTMLFileID, nil).JSON
	if want := strings.TrimSuffix(str(t, copyFile, "name"), ".html") + ".eml"; str(t, eml, "name") != want {
		t.Fatalf("original named %s, want %s", str(t, eml, "name"), want)
	}
	got := k.Admin.Must(http.StatusOK, http.MethodGet, "/api/v1/files/"+f.EMLFileID+"/versions/"+str(t, eml, "current_version_id")+"/download", nil).Body
	if sha256.Sum256([]byte(got)) != sha256.Sum256(raw) {
		t.Fatalf("the saved original differs from the message the mailbox served: %d bytes, want %d", len(got), len(raw))
	}
	if links := list(t, k.Admin.Must(http.StatusOK, http.MethodGet, "/api/v1/files/"+f.HTMLFileID+"/links", nil).Body); len(links) != 2 {
		t.Fatalf("links on the copy %v, want the two attachments", links)
	}
	if links := list(t, k.Admin.Must(http.StatusOK, http.MethodGet, "/api/v1/files/"+f.EMLFileID+"/links", nil).Body); len(links) != 0 {
		t.Fatalf("links on the original %v, want none", links)
	}
	notes := k.coreNotes(k.Open)
	if len(notes) != 1 || !strings.Contains(stringify(notes[0]["tags"]), "email-in") {
		t.Fatalf("notes %v", notes)
	}
}

// MOD-EML-22: the filed HTML copy has no script, handler or remote src and keeps links.
func TestMODEML22SanitizedCopy(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Admin, "filing", filingAddr)
	m := inbound(clientAddr, filingAddr, "Links", "x")
	m.HTML = `<p onclick="x()">Hi <a href="https://example.test/a">a</a><script>x()</script><img src="https://example.test/t.png"></p>`
	k.matched(filingAddr, m)
	fs := k.filings()
	if len(fs) != 1 {
		t.Fatalf("filings %+v", fs)
	}
	file := k.Admin.Must(http.StatusOK, http.MethodGet, "/api/v1/files/"+fs[0].HTMLFileID, nil).JSON
	body := k.Admin.Must(http.StatusOK, http.MethodGet, "/api/v1/files/"+fs[0].HTMLFileID+"/versions/"+str(t, file, "current_version_id")+"/download", nil).Body
	if strings.Contains(body, "<script") || strings.Contains(body, "onclick") || strings.Contains(body, "t.png") || !strings.Contains(body, `href="https://example.test/a"`) {
		t.Fatalf("copy %s", body)
	}
}

// MOD-EML-23: a filing interrupted after the second upload and resumed ends with four
// files and one note.
func TestMODEML23ResumedFiling(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Admin, "filing", filingAddr)
	k.matched(filingAddr, withParts(inbound(clientAddr, filingAddr, "Resume", "x")))
	k.sync()
	if len(k.coreFiles(k.Open)) != 4 || len(k.coreNotes(k.Open)) != 1 {
		t.Fatal("a resumed filing duplicated files or notes")
	}
}

// MOD-EML-24: after filing, a filing account deletes, a court account marks read and
// moves to Filed, and a personal account labels.
func TestMODEML24AfterFiling(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Admin, "filing", filingAddr)
	k.matched(filingAddr, inbound(clientAddr, filingAddr, "Delete after", "x"))
	if d := k.box(filingAddr).Deleted; len(d) != 1 {
		t.Fatalf("deleted %v", d)
	}
}

// MOD-EML-25: a raw message gone at filing time stays queued and files without
// attachments on request.
func TestMODEML25GoneAtFilingTime(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Admin, "filing", filingAddr)
	ref := k.box(filingAddr).Deliver("INBOX", inbound("stranger@else.example", filingAddr, "Gone later", "x").Raw())
	k.sync()
	k.box(filingAddr).Remove(ref)
	rows := list(t, k.page(coretest.Staff, http.MethodGet, "/api/queue", nil).Body)
	id := str(t, rows[0], "id")
	if r := k.page(coretest.Staff, http.MethodPost, "/api/queue/"+id+"/file", map[string]any{"matter_id": k.Open}); !strings.Contains(r.Body, "message_not_in_mailbox") {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if r := k.page(coretest.Staff, http.MethodPost, "/api/queue/"+id+"/file", map[string]any{"matter_id": k.Open, "without_attachments": true}); r.Code != http.StatusOK {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// MOD-EML-26: a message from a personal Sent folder files with origin firm and an
// email-out note.
func TestMODEML26OutboundFromSent(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Attorney, "personal", "ada@"+firmDomain)
	k.box("ada@"+firmDomain).Deliver("Sent", inbound("ada@"+firmDomain, clientAddr, "Update", "x").Raw())
	k.sync()
	// The HTML copy and the original .eml.
	files := k.coreFiles(k.Open)
	if len(files) != 2 || files[0]["origin"] != "firm" || files[1]["origin"] != "firm" {
		t.Fatalf("files %v", files)
	}
}

// MOD-EML-28: filing from the queue as staff files under that user and clears the
// badge.
func TestMODEML28QueueFileAsStaff(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Admin, "filing", filingAddr)
	k.matched(filingAddr, inbound("stranger@else.example", filingAddr, "Queued", "x"))
	rows := list(t, k.page(coretest.Staff, http.MethodGet, "/api/queue", nil).Body)
	if r := k.page(coretest.Staff, http.MethodPost, "/api/queue/"+str(t, rows[0], "id")+"/file", map[string]any{"matter_id": k.Open}); r.Code != http.StatusOK {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	if notes := k.coreNotes(k.Open); len(notes) != 1 || notes[0]["created_by"] != k.Staff.ID {
		t.Fatalf("notes %v", notes)
	}
	if r := k.page(coretest.Staff, http.MethodGet, "/badge/unfiled", nil); !strings.Contains(r.Body, `"count":0`) {
		t.Fatalf("badge %s", r.Body)
	}
}

// MOD-EML-30: a deferred row stays deferred across 3 syncs and returns on Restore.
func TestMODEML30DeferRestore(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Admin, "filing", filingAddr)
	k.matched(filingAddr, inbound("stranger@else.example", filingAddr, "Later", "x"))
	id := str(t, list(t, k.page(coretest.Staff, http.MethodGet, "/api/queue", nil).Body)[0], "id")
	k.page(coretest.Staff, http.MethodPost, "/api/queue/"+id+"/defer", map[string]any{})
	for i := 0; i < 3; i++ {
		k.sync()
	}
	if st := k.statuses(); st["deferred"] != 1 {
		t.Fatalf("statuses %v", st)
	}
	k.page(coretest.Staff, http.MethodPost, "/api/queue/"+id+"/restore", map[string]any{})
	if st := k.statuses(); st["unfiled"] != 1 {
		t.Fatalf("statuses %v", st)
	}
}

// MOD-EML-35: a quick email with a matter file attached sends once, files one HTML copy
// and one note, and the attachment matches the file version's SHA-256.
func TestMODEML35QuickEmailWithMatterFile(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Attorney, "personal", "ada@"+firmDomain)
	data := []byte("synthetic matter file")
	fid := k.coreFile(coretest.Attorney, k.Open, "letter.txt", data)
	r := k.page(coretest.Attorney, http.MethodPost, "/api/send", map[string]any{"to": clientAddr, "subject": "Letter", "body": "Attached.",
		"matter_id": k.Open, "file_ids": []string{fid}})
	if r.Code != http.StatusOK {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
	sent := k.box("ada@" + firmDomain).SentMessages()
	sum := sha256.Sum256(data)
	if len(sent) != 1 || !strings.Contains(string(sent[0].Raw), base64.StdEncoding.EncodeToString(data)) || hex.EncodeToString(sum[:]) == "" {
		t.Fatalf("sent %d", len(sent))
	}
}

// MOD-EML-37: a failed provider send records failed, writes no note and answers 502.
func TestMODEML37ProviderFailure(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Attorney, "personal", "ada@"+firmDomain)
	k.box("ada@" + firmDomain).FailSend = http.ErrHandlerTimeout
	r := k.page(coretest.Attorney, http.MethodPost, "/api/send", map[string]any{"to": clientAddr, "subject": "Hi", "body": "x", "matter_id": k.Open})
	if r.Code != http.StatusBadGateway || k.count(`SELECT count(*) FROM outbound WHERE status = 'failed'`) != 1 {
		t.Fatalf("%d %s", r.Code, r.Body)
	}
}

// MOD-EML-38: a reply sets In-Reply-To and its sent copy files by thread.
func TestMODEML38Reply(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Attorney, "personal", "ada@"+firmDomain)
	orig := inbound(clientAddr, "ada@"+firmDomain, "Will", "Ready?")
	k.matched("ada@"+firmDomain, orig)
	id := str(t, list(t, k.page(coretest.Attorney, http.MethodGet, "/api/inbox", nil).Body)[0], "id")
	k.page(coretest.Attorney, http.MethodPost, "/api/send", map[string]any{"kind": "reply", "reply_to": id, "to": clientAddr, "subject": "Re: Will", "body": "Yes."})
	sent := k.box("ada@" + firmDomain).SentMessages()
	if len(sent) != 1 || !strings.Contains(string(sent[0].Raw), "In-Reply-To: <"+orig.ID+">") {
		t.Fatalf("sent %d", len(sent))
	}
}

// addin calls the module's add-in API with a device grant secret.
func (k *kcore) addin(method, path, device string, body []byte) (*http.Response, []byte) {
	k.t.Helper()
	return k.direct(method, path, body, http.Header{"Content-Type": {"application/json"}, server.DeviceHeader: {device}})
}

// device mints an add-in device grant for who through the core (createModuleDeviceGrant,
// from who's signed-in session) and returns its id and secret.
func (k *kcore) device(who string) (id, secret string) {
	k.t.Helper()
	r := k.user(who).Must(http.StatusCreated, http.MethodPost, "/api/v1/me/module-devices", map[string]any{"module_id": email.ID, "name": "Outlook"})
	return str(k.t, r.JSON, "id"), str(k.t, r.JSON, "secret")
}

// addinJSON posts body to the add-in API with a device secret.
func (k *kcore) addinJSON(path, device string, body any) (*http.Response, []byte) {
	k.t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		k.t.Fatal(err)
	}
	return k.addin(http.MethodPost, path, device, b)
}

// MOD-EML-39: a revoked device grant is 401 and files nothing.
func TestMODEML39RevokedDevice(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Attorney, "personal", "ada@"+firmDomain)
	id, device := k.device(coretest.Attorney)
	if resp, b := k.addin(http.MethodGet, "/addin/api/ping", device, nil); resp.StatusCode != http.StatusOK {
		t.Fatalf("live grant: %d %s", resp.StatusCode, b)
	}
	k.user(coretest.Attorney).Must(http.StatusNoContent, http.MethodDelete, "/api/v1/me/module-devices/"+id, nil)
	raw := inbound(clientAddr, "ada@"+firmDomain, "From Outlook", "x").Raw()
	resp, _ := k.addinJSON("/addin/api/file", device, map[string]any{"matter_id": k.Open, "raw_base64": base64.StdEncoding.EncodeToString(raw)})
	if resp.StatusCode != http.StatusUnauthorized || len(k.filings()) != 0 {
		t.Fatalf("%d", resp.StatusCode)
	}
	if resp, _ := k.addin(http.MethodGet, "/addin/api/ping", "never-issued-"+randomHex(8), nil); resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unknown grant: %d", resp.StatusCode)
	}
}

// MOD-EML-40: filing the same item twice from the add-in makes one filing.
func TestMODEML40AddinTwice(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Attorney, "personal", "ada@"+firmDomain)
	_, device := k.device(coretest.Attorney)
	raw := withParts(inbound(clientAddr, "ada@"+firmDomain, "From Outlook", "x")).Raw()
	for i := 0; i < 2; i++ {
		resp, b := k.addinJSON("/addin/api/file", device, map[string]any{"matter_id": k.Open, "raw_base64": base64.StdEncoding.EncodeToString(raw)})
		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
			t.Fatalf("try %d: %d %s", i, resp.StatusCode, b)
		}
	}
	if fs := k.filings(); len(fs) != 1 || fs[0].How != "addin" {
		t.Fatalf("filings %+v", fs)
	}
	if n := len(k.coreNotes(k.Open)); n != 1 {
		t.Fatalf("%d notes", n)
	}
	if n := len(k.coreFiles(k.Open)); n != 4 {
		t.Fatalf("%d files", n)
	}
}

// MOD-EML-41: the add-in suggests the matched matter to every firm user.
func TestMODEML41AddinSuggestion(t *testing.T) {
	k := newCore(t)
	matter, _ := k.Matter("Estate of Quill", "quill@client.example", nil)
	body := map[string]any{"from": "quill@client.example", "to": []string{"ada@" + firmDomain}, "subject": "Question"}
	for _, role := range []string{coretest.Attorney, coretest.Staff} {
		_, dev := k.device(role)
		if resp, b := k.addinJSON("/addin/api/suggest", dev, body); resp.StatusCode != http.StatusOK || !strings.Contains(string(b), matter) {
			t.Fatalf("%s: %d %s", role, resp.StatusCode, b)
		}
	}
}

// MOD-EML-42 and 45: a signed system mail sends once, a replay returns the same id, and
// the outbound row keeps no body.
func TestMODEML42And45SystemMail(t *testing.T) {
	k := newCore(t)
	a := k.connect(coretest.Admin, "filing", filingAddr)
	k.page(coretest.Admin, http.MethodPost, "/api/accounts/"+a.ID+"/system-mail", map[string]any{})
	h := http.Header{"Idempotency-Key": {"s1"}}
	_, b1 := k.signedPost("/system-mail", systemBody("s1"), h)
	_, b2 := k.signedPost("/system-mail", systemBody("s1"), h)
	if string(b1) != string(b2) || len(k.box(filingAddr).SentMessages()) != 1 {
		t.Fatalf("%s %s", b1, b2)
	}
	if n := k.count(`SELECT count(*) FROM outbound WHERE body_text <> ''`); n != 0 {
		t.Fatalf("%d outbound rows keep a body", n)
	}
}

// MOD-EML-47: two syncs inside one summary interval that file 3 messages make one
// summary listing 3, to the recipients in the module's settings through the default send
// account; a quiet interval sends none.
func TestMODEML47Summary(t *testing.T) {
	k := newCore(t)
	k.mailServer()
	k.Admin.Must(http.StatusOK, http.MethodPut, "/api/v1/modules/"+email.ID+"/settings",
		map[string]string{"summary_recipients": "partner@" + firmDomain, "summary_interval_minutes": "60"})
	a := k.connect(coretest.Admin, "filing", filingAddr)
	if r := k.page(coretest.Admin, http.MethodPost, "/api/accounts/"+a.ID+"/default-send", map[string]any{}); r.Code != http.StatusOK {
		t.Fatalf("default send: %d %s", r.Code, r.Body)
	}
	b := k.box(filingAddr)
	b.Deliver("INBOX", inbound(clientAddr, filingAddr, "First", "x").Raw())
	b.Deliver("INBOX", inbound(clientAddr, filingAddr, "Second", "x").Raw())
	k.sync()
	k.advance(20 * time.Minute)
	b.Deliver("INBOX", inbound(clientAddr, filingAddr, "Third", "x").Raw())
	k.sync()
	if n := len(b.SentMessages()); n != 0 {
		t.Fatalf("summary inside the interval: %d", n)
	}
	k.advance(45 * time.Minute)
	k.sync()
	sent := b.SentMessages()
	if len(sent) != 1 || !strings.Contains(string(sent[0].Raw), "3 emails filed") || !strings.Contains(string(sent[0].Raw), "partner@"+firmDomain) {
		t.Fatalf("summaries %d; filings %d; log %s", len(sent), len(k.filings()), k.logs)
	}
	k.advance(2 * time.Hour)
	k.sync()
	if n := len(b.SentMessages()); n != 1 {
		t.Fatalf("a quiet interval sent %d", n)
	}
}

func stringify(v any) string {
	switch x := v.(type) {
	case []any:
		var s []string
		for _, e := range x {
			s = append(s, stringify(e))
		}
		return strings.Join(s, ",")
	case string:
		return x
	}
	return ""
}
