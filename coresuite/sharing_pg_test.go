package coresuite_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/CharitonMedia/togavsu/pkg/modulekit/coretest"

	"github.com/CharitonMedia/togavsu-email/internal/store"
)

// Who can open filed mail on the real core. Nothing the module files is shared with the
// client: not the HTML copy, the original message, an attachment or the note. A person
// at the firm turns Share with Client on for one file, and the client then opens that
// file and nothing else. The module no longer files mail firm only: attorney_only from
// an older caller is ignored, on the queue and in the add-in.
func TestFiledMailIsNotSharedWithTheClient(t *testing.T) {
	k := newCore(t)
	k.connect(coretest.Admin, "filing", filingAddr)
	k.connect(coretest.Attorney, "personal", "ada@"+firmDomain)

	// An automatic filing: the copy, the original and two attachments.
	k.matched(filingAddr, withParts(inbound(clientAddr, filingAddr, "Will", "body-text-auto")))
	fs := k.filings()
	if len(fs) != 1 || fs[0].MatterID != k.Open {
		t.Fatalf("filings %+v", fs)
	}
	auto := k.checkUnshared(fs[0].MessageID, "Email: Will", "body-text-auto", 2)

	// Share with Client on one file shares that file and nothing else, and turning it
	// off takes it back.
	all := k.filingFiles(auto)
	for name, id := range all {
		k.share(id, true)
		if c := k.clientGet(id); c != http.StatusOK {
			t.Errorf("%s shared: the client got %d, want 200", name, c)
		}
		if k.staffDownload(id) == http.StatusOK {
			if c := k.download(k.Client, id); c != http.StatusOK {
				t.Errorf("%s shared: the client's download got %d, want 200", name, c)
			}
		}
		for other, oid := range all {
			if oid == id {
				continue
			}
			if c := k.clientGet(oid); c != http.StatusNotFound {
				t.Errorf("%s shared: the client got %d for %s, want 404", name, c, other)
			}
		}
		if n := k.clientFileCount(); n != 1 {
			t.Errorf("%s shared: the client lists %d files, want 1", name, n)
		}
		k.clientCannotReadNote(auto.NoteID, "body-text-auto")
		k.share(id, false)
		if c := k.clientGet(id); c != http.StatusNotFound {
			t.Errorf("%s unshared: the client got %d, want 404", name, c)
		}
	}

	// A filing from the queue by a caller that still sends attorney_only.
	k.matched(filingAddr, withParts(inbound("stranger@else.example", filingAddr, "Private", "body-text-queue")))
	rows := list(t, k.page(coretest.Staff, http.MethodGet, "/api/queue", nil).Body)
	if len(rows) != 1 {
		t.Fatalf("queue %v", rows)
	}
	mid := str(t, rows[0], "id")
	if r := k.page(coretest.Staff, http.MethodPost, "/api/queue/"+mid+"/file", map[string]any{"matter_id": k.Open, "attorney_only": true}); r.Code != http.StatusOK {
		t.Fatalf("file from the queue: %d %s", r.Code, r.Body)
	}
	k.checkUnshared(mid, "Email: Private", "body-text-queue", 2)

	// The same from the Outlook add-in.
	_, device := k.device(coretest.Attorney)
	raw := inbound(clientAddr, "ada@"+firmDomain, "From Outlook", "body-text-addin").Raw()
	resp, b := k.addinJSON("/addin/api/file", device, map[string]any{"matter_id": k.Open,
		"raw_base64": base64.StdEncoding.EncodeToString(raw), "attorney_only": true})
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		t.Fatalf("file from the add-in: %d %s", resp.StatusCode, b)
	}
	var addin string
	for _, f := range k.filings() {
		if f.How == "addin" {
			addin = f.MessageID
		}
	}
	if addin == "" {
		t.Fatalf("no add-in filing in %+v", k.filings())
	}
	k.checkUnshared(addin, "Email: From Outlook", "body-text-addin", 0)

	if n := k.count(`SELECT count(*) FROM filings WHERE attorney_only`); n != 0 {
		t.Errorf("%d filings are marked attorney_only", n)
	}
	if n := k.clientFileCount(); n != 0 {
		t.Errorf("the client lists %d files at the end", n)
	}
}

// checkUnshared checks one filing as the module left it: the copy, the original and
// each attachment are ordinary matter files (not attorney_only) that aren't shared with
// the client, the firm opens them and the client can't, and the note holds the mail
// (title and text) where the client can't read it.
func (k *kcore) checkUnshared(messageID, title, text string, attachments int) store.Filing {
	t := k.t
	t.Helper()
	f, err := k.store().Filing(t.Context(), messageID)
	if err != nil {
		t.Fatal(err)
	}
	if f.AttorneyOnly || f.HTMLFileID == "" || f.EMLFileID == "" || f.NoteID == "" {
		t.Fatalf("filing %+v", f)
	}
	files := k.filingFiles(f)
	if len(files) != attachments+2 {
		t.Fatalf("%s: %d files, want the copy, the original and %d attachments: %v", title, len(files), attachments, files)
	}
	for name, id := range files {
		got := k.Admin.Must(http.StatusOK, http.MethodGet, "/api/v1/files/"+id, nil).JSON
		if got["shared_with_client"] != false || got["attorney_only"] != false {
			t.Errorf("%s (%s): shared_with_client=%v attorney_only=%v, want both false", name, title, got["shared_with_client"], got["attorney_only"])
		}
		for _, u := range []*coretest.User{k.Attorney, k.Staff} {
			if c := u.Do(http.MethodGet, "/api/v1/files/"+id, nil).Code; c != http.StatusOK {
				t.Errorf("%s (%s): the firm got %d, want 200", name, title, c)
			}
		}
		if c := k.clientGet(id); c != http.StatusNotFound {
			t.Errorf("%s (%s): the client got %d, want 404", name, title, c)
		}
		if c := k.download(k.Client, id); c == http.StatusOK {
			t.Errorf("%s (%s): the client downloaded it", name, title)
		}
	}
	var note map[string]any
	for _, n := range k.coreNotes(f.MatterID) {
		if n["id"] == f.NoteID {
			note = n
		}
	}
	raw, err := json.Marshal(note)
	if err != nil {
		t.Fatal(err)
	}
	if s := string(raw); note == nil || !strings.Contains(s, title) || !strings.Contains(s, text) || strings.Contains(s, "firm only") {
		t.Errorf("%s: the note doesn't hold the mail: %s", title, s)
	}
	k.clientCannotReadNote(f.NoteID, text)
	return f
}

// filingFiles names the core files of one filing: the copy, the original, and each
// attachment the copy links to.
func (k *kcore) filingFiles(f store.Filing) map[string]string {
	k.t.Helper()
	out := map[string]string{"the HTML copy": f.HTMLFileID, "the original message": f.EMLFileID}
	links := list(k.t, k.Admin.Must(http.StatusOK, http.MethodGet, "/api/v1/files/"+f.HTMLFileID+"/links", nil).Body)
	for _, l := range links {
		if l["relationship"] != "attachment" {
			continue
		}
		id := str(k.t, l, "to_file_id")
		name := str(k.t, k.Admin.Must(http.StatusOK, http.MethodGet, "/api/v1/files/"+id, nil).JSON, "name")
		out["the attachment "+name] = id
	}
	return out
}

func (k *kcore) share(id string, on bool) {
	k.t.Helper()
	k.Attorney.Must(http.StatusOK, http.MethodPatch, "/api/v1/files/"+id, map[string]any{"shared_with_client": on})
}

func (k *kcore) clientGet(id string) int {
	k.t.Helper()
	return k.Client.Do(http.MethodGet, "/api/v1/files/"+id, nil).Code
}

// download asks for a file's current version as u.
func (k *kcore) download(u *coretest.User, id string) int {
	k.t.Helper()
	version := str(k.t, k.Admin.Must(http.StatusOK, http.MethodGet, "/api/v1/files/"+id, nil).JSON, "current_version_id")
	return u.Do(http.MethodGet, "/api/v1/files/"+id+"/versions/"+version+"/download", nil).Code
}

func (k *kcore) staffDownload(id string) int {
	k.t.Helper()
	return k.download(k.Staff, id)
}

// clientFileCount is how many of the open matter's files the client's own list shows.
func (k *kcore) clientFileCount() int {
	k.t.Helper()
	r := k.Client.Do(http.MethodGet, "/api/v1/files?limit=100&matter_id="+url.QueryEscape(k.Open), nil)
	if r.Code != http.StatusOK {
		return 0
	}
	return len(list(k.t, r.Body))
}

// clientCannotReadNote checks the client reads the filing note neither by id nor in the
// matter's note list.
func (k *kcore) clientCannotReadNote(noteID, text string) {
	k.t.Helper()
	if r := k.Client.Do(http.MethodGet, "/api/v1/notes/"+noteID, nil); r.Code == http.StatusOK || strings.Contains(r.Body, text) {
		k.t.Errorf("the client read the filing note: %d", r.Code)
	}
	if r := k.Client.Do(http.MethodGet, "/api/v1/notes?limit=100&matter_id="+url.QueryEscape(k.Open), nil); strings.Contains(r.Body, text) {
		k.t.Errorf("the client's note list carries the mail text")
	}
}
