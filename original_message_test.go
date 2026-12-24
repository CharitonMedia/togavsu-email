package email_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/CharitonMedia/togavsu-email/internal/coreapi"
	"github.com/CharitonMedia/togavsu-email/internal/fakecore"
	"github.com/CharitonMedia/togavsu-email/internal/mailparse"
)

// emlFile returns the one saved original among files.
func emlFile(t *testing.T, files []*fakecore.File) *fakecore.File {
	t.Helper()
	var out []*fakecore.File
	for _, f := range files {
		if strings.HasSuffix(f.Name, ".eml") {
			out = append(out, f)
		}
	}
	if len(out) != 1 {
		t.Fatalf("%d .eml files among %d files, want 1", len(out), len(files))
	}
	return out[0]
}

// emlFileID is the original the filing of the only filed message names ("" for none).
func (e *env) emlFileID() string {
	e.t.Helper()
	var id string
	if err := e.db.Module.QueryRow(`SELECT COALESCE(eml_file_id, '') FROM filings`).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

// The original message is saved on the matter exactly as the mailbox served it, named
// after the HTML copy, recorded on the filing, named in the note and not linked as an
// attachment. Only then is the filing account's mailbox copy deleted.
func TestOriginalMessageSavedUnchanged(t *testing.T) {
	e := newEnv(t)
	e.connect(e.admin, "filing", filingAddr)
	raw := withParts(msg(patAddr, filingAddr, "Lease papers", "See attached.")).Raw()
	e.box(filingAddr).Deliver("INBOX", raw)
	e.sync()
	e.filedTo(t, e.m42.ID, "auto_address")
	files := e.core.FilesOn(e.m42.ID)
	h, eml := htmlFile(t, files), emlFile(t, files)
	if want := strings.TrimSuffix(h.Name, ".html") + ".eml"; eml.Name != want {
		t.Fatalf("original named %s, want %s", eml.Name, want)
	}
	v := eml.Versions[0]
	if !bytes.Equal(v.Data, raw) || v.SHA256 != mailparse.Sum(raw) {
		t.Fatalf("the saved original differs from the message the mailbox served: sha %s, want %s", v.SHA256, mailparse.Sum(raw))
	}
	if v.MediaType != "message/rfc822" {
		t.Fatalf("media type %s", v.MediaType)
	}
	if eml.Origin != h.Origin || eml.AttorneyOnly != h.AttorneyOnly {
		t.Fatalf("original %+v does not match the copy %+v", eml, h)
	}
	if got := e.emlFileID(); got != eml.ID {
		t.Fatalf("the filing names original %q, want %s", got, eml.ID)
	}
	if l := e.core.LinksFrom(eml.ID); len(l) != 0 {
		t.Fatalf("links from the original: %+v", l)
	}
	for _, l := range e.core.LinksFrom(h.ID) {
		if l.To == eml.ID {
			t.Fatalf("the original is linked as an attachment: %+v", l)
		}
	}
	notes := e.core.NotesOn(e.m42.ID)
	if len(notes) != 1 || !contains(notes[0].Body, "Full message: "+h.Name+"\n", "Original message: "+eml.Name) {
		t.Fatalf("notes %+v", notes)
	}
	if d := e.box(filingAddr).Deleted; len(d) != 1 {
		t.Fatalf("deleted %v", d)
	}
}

// When saving the original fails, nothing is deleted from the mailbox and no filing is
// recorded. After a retry there is one of each file and one note.
func TestOriginalMessageFailureKeepsMailboxCopy(t *testing.T) {
	e := newEnv(t)
	e.connect(e.admin, "filing", filingAddr)
	// A first pass runs the re-match sweep, so the next one doesn't retry at once.
	e.sync()
	r := e.box(filingAddr).Deliver("INBOX", withParts(msg(patAddr, filingAddr, "Lease papers", "See attached.")).Raw())
	// The HTML copy is the first publish, the original the second.
	e.core.FailPublishAt = 2
	e.sync()
	if n := len(e.filings()); n != 0 {
		t.Fatalf("%d filings despite the failure", n)
	}
	if !e.box(filingAddr).Has(r) || len(e.box(filingAddr).Deleted) != 0 {
		t.Fatal("the mailbox copy was deleted though the original was not saved")
	}
	if n := len(e.core.NotesOn(e.m42.ID)); n != 0 {
		t.Fatalf("%d notes despite the failure", n)
	}
	e.advance(2 * time.Hour)
	e.sync()
	e.filedTo(t, e.m42.ID, "")
	files := e.core.FilesOn(e.m42.ID)
	if len(files) != 4 {
		t.Fatalf("%d files after the retry", len(files))
	}
	htmlFile(t, files)
	if eml := emlFile(t, files); e.emlFileID() != eml.ID {
		t.Fatalf("the filing names original %q, want %s", e.emlFileID(), eml.ID)
	}
	if n := len(e.core.NotesOn(e.m42.ID)); n != 1 {
		t.Fatalf("%d notes", n)
	}
	if e.box(filingAddr).Has(r) || len(e.box(filingAddr).Deleted) != 1 {
		t.Fatalf("after the retry: deleted %v", e.box(filingAddr).Deleted)
	}
}

// A firm-only filing saves a firm-only original, and the filing JSON names it.
func TestOriginalMessageFirmOnly(t *testing.T) {
	e := newEnv(t)
	e.connect(e.admin, "filing", filingAddr)
	e.box(filingAddr).Deliver("INBOX", withParts(msg("stranger@unknown.example.test", filingAddr, "Firm only subject", "x")).Raw())
	e.sync()
	row := e.queued(t, "")
	var f struct {
		HTMLFileID string `json:"html_file_id"`
		EMLFileID  string `json:"eml_file_id"`
	}
	e.json(http.StatusOK, http.MethodPost, "/api/queue/"+row.ID+"/file", e.staff, map[string]any{"matter_id": e.m42.ID, "attorney_only": true}, &f)
	eml := emlFile(t, e.core.FilesOn(e.m42.ID))
	if !eml.AttorneyOnly || eml.CreatedBy != e.staff.ID {
		t.Fatalf("original %+v", eml)
	}
	if f.EMLFileID != eml.ID || f.HTMLFileID == "" {
		t.Fatalf("filing JSON %+v, want eml_file_id %s", f, eml.ID)
	}
	if n := e.core.NotesOn(e.m42.ID); len(n) != 1 || n[0].Title != "Email (firm only)" || n[0].Body != "Filed as firm only; clients can't see it. Open the file." {
		t.Fatalf("notes %+v", n)
	}
}

// A sent email with no attachments saves the message that was sent.
func TestOriginalMessageOfSentMail(t *testing.T) {
	e := newEnv(t)
	e.connect(e.attorney, "personal", jordanAddr)
	code, out := e.sendAs(e.attorney, map[string]any{"to": patAddr, "subject": "Your estate", "body": "Hello Pat.", "matter_id": e.m42.ID})
	if code != http.StatusOK || out["status"] != "sent" {
		t.Fatalf("%d %v", code, out)
	}
	sent := e.box(jordanAddr).SentMessages()
	if len(sent) != 1 {
		t.Fatalf("sent %d", len(sent))
	}
	files := e.core.FilesOn(e.m42.ID)
	if len(files) != 2 {
		t.Fatalf("%d files, want the HTML copy and the original", len(files))
	}
	eml := emlFile(t, files)
	if !bytes.Equal(eml.Versions[0].Data, sent[0].Raw) || eml.Origin != "firm" {
		t.Fatalf("the saved original is not the sent message (origin %s)", eml.Origin)
	}
	if got := e.emlFileID(); got != eml.ID {
		t.Fatalf("the filing names original %q, want %s", got, eml.ID)
	}
}

// Filing from the Outlook add-in saves the item the add-in sent.
func TestOriginalMessageFromAddin(t *testing.T) {
	e := newEnv(t)
	e.connect(e.attorney, "personal", jordanAddr)
	dev := e.core.NewDevice(e.attorney)
	raw := msg(patAddr, jordanAddr, "From Outlook", "x").Raw()
	code, b := e.addin(http.MethodPost, "/addin/api/file", dev, map[string]any{"matter_id": e.m42.ID, "raw_base64": base64.StdEncoding.EncodeToString(raw)})
	if code != http.StatusOK && code != http.StatusCreated {
		t.Fatalf("%d %s", code, b)
	}
	eml := emlFile(t, e.core.FilesOn(e.m42.ID))
	if !bytes.Equal(eml.Versions[0].Data, raw) {
		t.Fatal("the saved original is not the item the add-in sent")
	}
	if got := e.emlFileID(); got != eml.ID {
		t.Fatalf("the filing names original %q, want %s", got, eml.ID)
	}
}

// The filing permission is the core's task_authorization, limited to one matter: it is
// not empty, and the core refuses it on another matter.
func TestFilingGrantIsUsedAndLimitedToItsMatter(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	other := e.core.AddMatter("2026-0099", "Someone else", "open", "")
	ans, err := e.m.Core.MatchMail(ctx, coreapi.Service, coreapi.MatchRequest{Addresses: []string{patAddr}})
	if err != nil || ans.MatchToken == "" {
		t.Fatal(ans, err)
	}
	grant, err := e.m.Core.FilingGrant(ctx, ans.MatchToken, e.m42.ID, "k1")
	if err != nil || grant == "" {
		t.Fatalf("grant %q: %v", grant, err)
	}
	if _, err := e.m.Core.CreateNote(ctx, coreapi.Task(grant), "k1-note", e.m42.ID, "Email: synthetic", "Synthetic.", []string{"email"}); err != nil {
		t.Fatalf("the grant on its own matter: %v", err)
	}
	if _, err := e.m.Core.CreateNote(ctx, coreapi.Task(grant), "k1-note-other", other.ID, "Email: synthetic", "Synthetic.", []string{"email"}); err == nil {
		t.Fatal("the grant wrote a note to another matter")
	}
	if n := len(e.core.NotesOn(other.ID)); n != 0 {
		t.Fatalf("%d notes on the other matter", n)
	}
}

// An empty permission from the core sends the message to the unfiled queue; nothing is
// filed as the module's own service call.
func TestEmptyFilingGrantQueues(t *testing.T) {
	e := newEnv(t)
	e.connect(e.admin, "filing", filingAddr)
	r := e.box(filingAddr).Deliver("INBOX", msg(patAddr, filingAddr, "Question", "x").Raw())
	e.core.EmptyFilingGrants = true
	e.sync()
	e.queued(t, "filing_not_authorized")
	if n := len(e.core.FilesOn(e.m42.ID)) + len(e.core.NotesOn(e.m42.ID)); n != 0 {
		t.Fatalf("%d files and notes written without a permission", n)
	}
	if !e.box(filingAddr).Has(r) {
		t.Fatal("the mailbox copy is gone")
	}
}
