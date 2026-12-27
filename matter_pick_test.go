package email_test

// E06: selecting matters by name during filing. The file dialog and the compose screen
// search the matters through the core's scoped lookup — by number, name or client —
// and show the number, name and client of every hit before anything is filed. What was
// typed survives the search and the choice, and a matter the viewer cannot read warns
// instead of failing the screen.

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// riveraMatters adds the synthetic matters the pick tests search: a second matter with
// a title close to the fixture's, on another client, and one without a client.
func riveraMatters(e *env) (planning, acme string) {
	dana := e.core.AddContact("Dana", "Rivera", "dana@client.example.test")
	m := e.core.AddMatter("2026-0043", "Rivera estate planning", "open", "")
	e.core.AddParty(m, dana, "client")
	return m.ID, e.core.AddMatter("2026-0044", "Acme lease", "closed", "").ID
}

// The file dialog's search finds the firm's matters by number, name or client and tells
// similar titles apart by their clients. Filing from it files once, to the matter the
// search found, and leaves every other record alone.
func TestFileDialogMatterSearchFilesOnce(t *testing.T) {
	e := newEnv(t)
	e.connect(e.admin, "filing", filingAddr)
	e.box(filingAddr).Deliver("INBOX", msg("stranger@unknown.example.test", filingAddr, "Unknown", "x").Raw())
	e.sync()
	row := e.queued(t, "")
	planning, acme := riveraMatters(e)
	tok := e.core.ContextFor(e.staff, "")

	// By name: both Riveras, each with its client beside it; the unrelated matter is
	// not among them.
	body := e.open("/file/"+row.ID+"?q=rivera", tok)
	if !contains(body, "2026-0042", "Rivera estate", "Pat Rivera", "2026-0043", "Rivera estate planning", "Dana Rivera") {
		t.Errorf("the search for rivera is incomplete: %s", body)
	}
	if strings.Contains(body, "Acme lease") || strings.Contains(body, acme) {
		t.Fatal("the search for rivera found an unrelated matter")
	}
	// By number: the one matter, exact first.
	body = e.open("/file/"+row.ID+"?q=2026-0043", tok)
	if !contains(body, "2026-0043", "Rivera estate planning", "Dana Rivera") || strings.Contains(body, "2026-0042") {
		t.Errorf("the search for the number found the wrong matters: %s", body)
	}
	// With no search yet, the pickers' starting list: every matter the viewer may see.
	body = e.open("/file/"+row.ID, tok)
	if !contains(body, "2026-0042", "2026-0043", "2026-0044", "Pat Rivera", "Dana Rivera") {
		t.Errorf("the starting list is incomplete: %s", body)
	}
	// A search that matches nothing says so and offers nothing to file to.
	body = e.open("/file/"+row.ID+"?q=zzz-nobody", tok)
	if !strings.Contains(body, "No matter matches zzz-nobody") || strings.Contains(body, `name="matter_id"`) {
		t.Errorf("an empty result offers a way to file: %s", body)
	}
	// Cancelling — looking without filing — leaves the row waiting.
	if n := len(e.only("unfiled")); n != 1 {
		t.Fatalf("rows before filing: %+v", e.rows())
	}

	matches := e.count(`SELECT count(*) FROM message_matches`)
	e.json(http.StatusOK, http.MethodPost, "/api/queue/"+row.ID+"/file", e.staff, map[string]any{"matter_id": planning}, nil)
	e.filedTo(t, planning, "queue")
	if n := e.count(`SELECT count(*) FROM message_matches`); n != matches {
		t.Fatalf("filing changed the matches: %d, want %d", n, matches)
	}
	if rs := e.only("unfiled"); len(rs) != 0 {
		t.Fatalf("the row is still waiting: %+v", rs)
	}
	if fs := e.filings(); len(fs) != 1 || fs[0].MatterID != planning || fs[0].How != "queue" {
		t.Fatalf("filings %+v", fs)
	}
}

// A message with attachments filed from the dialog keeps them on the matter, and the
// filed message reopens with its matter named and its preview readable.
func TestFileDialogFiledMessageKeepsAttachments(t *testing.T) {
	e := newEnv(t)
	e.connect(e.admin, "filing", filingAddr)
	e.box(filingAddr).Deliver("INBOX", withParts(msg("stranger@unknown.example.test", filingAddr, "Papers", "See attached.")).Raw())
	e.sync()
	row := e.queued(t, "")
	tok := e.core.ContextFor(e.staff, "")

	// The starting list names the fixture matter's client, so the dialog tells it
	// apart before the file.
	body := e.open("/file/"+row.ID, tok)
	if !contains(body, "2026-0042", "Rivera estate", "Pat Rivera") {
		t.Errorf("the starting list is incomplete: %s", body)
	}
	e.json(http.StatusOK, http.MethodPost, "/api/queue/"+row.ID+"/file", e.staff, map[string]any{"matter_id": e.m42.ID}, nil)
	e.filedTo(t, e.m42.ID, "queue")

	files := e.core.FilesOn(e.m42.ID)
	if len(files) != 4 {
		t.Fatalf("%d files on the matter: %+v", len(files), files)
	}
	names := make([]string, 0, len(files))
	for _, f := range files {
		names = append(names, f.Name)
	}
	if !contains(strings.Join(names, "\n"), "lease.pdf", "photo.jpg", ".html", ".eml") {
		t.Fatalf("the attachments did not survive the filing: %v", names)
	}

	// The filed message reopens: the screen names the matter it was filed to, and the
	// preview of the message — attachments and all — answers.
	body = e.open("/messages/"+row.ID, tok)
	if !strings.Contains(body, "filed to 2026-0042 Rivera estate") {
		t.Errorf("the reopened message does not name its matter: %s", body)
	}
	if code, _, _ := e.call(http.MethodGet, "/preview/"+row.ID, e.staff, "", nil); code != http.StatusOK {
		t.Fatalf("the preview: %d", code)
	}
	if fs := e.filings(); len(fs) != 1 {
		t.Fatalf("filings %+v", fs)
	}
}

// The compose screen's matter search shows the pickers' starting list, searches by
// number, name or client, and choosing a matter keeps the draft and the attachments:
// the matter is no part of the kept draft's name (keep.go), so one kept draft covers
// the search and the choice alike.
func TestComposeMatterSearchKeepsDraftAcrossSearchAndChoice(t *testing.T) {
	e := newEnv(t)
	tok := e.core.ContextFor(e.staff, "")
	budget := e.core.AddFile(e.m42, "Budget.xlsx", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", []byte("x"), e.admin)
	planning, _ := riveraMatters(e)

	body := e.open("/compose", tok)
	// The starting list: every matter with its number, name and client, and no raw
	// matter id field anywhere (E06 replaced it).
	if !contains(body, "2026-0042", "Rivera estate", "Pat Rivera", "2026-0043", "Rivera estate planning", "Dana Rivera", "data-keep-form") {
		t.Errorf("the compose matter search is incomplete: %s", body)
	}
	if strings.Contains(body, "Matter id (optional)") {
		t.Fatal("the compose screen still asks for a raw matter id")
	}
	page, where := keepBox(t, body)
	if page != "compose" || where != "quick " {
		t.Fatalf("keep box %q %q", page, where)
	}

	// A search keeps the draft and comes back with the matches and the search text.
	f := url.Values{"context": {tok}, "next": {"/m/email/compose?context=" + url.QueryEscape(tok) + "&kind=quick&matter_q=rivera"},
		"keep_page": {page}, "keep_where": {where},
		"keep.to": {"someone@client.example.test"}, "keep.subject": {"Draft subject"}, "keep.body": {"Draft body text"}}
	if w := e.formPost("/layout/keep", f); w.Code != http.StatusSeeOther {
		t.Fatalf("keep: %d", w.Code)
	}
	body = e.open("/compose?kind=quick&matter_q=rivera", tok)
	if !contains(body, `value="someone@client.example.test"`, "Draft subject", ">Draft body text</textarea>", `name="matter_q" value="rivera"`, `data-keep="matter_q"`, "2026-0042", "2026-0043") {
		t.Errorf("the search dropped the draft or the matches: %s", body)
	}

	// Choosing a matter keeps the draft, the attachments — ticked — and the choice,
	// and offers the Change link that carries the search text back.
	f.Set("next", "/m/email/compose?context="+url.QueryEscape(tok)+"&kind=quick&matter_q=rivera&matter_id="+e.m42.ID)
	f.Set("keep.file:"+budget.ID, "1")
	if w := e.formPost("/layout/keep", f); w.Code != http.StatusSeeOther {
		t.Fatalf("keep: %d", w.Code)
	}
	body = e.open("/compose?kind=quick&matter_q=rivera&matter_id="+e.m42.ID, tok)
	if !contains(body, `value="someone@client.example.test"`, "Draft subject", ">Draft body text</textarea>",
		"2026-0042 Rivera estate", "Pat Rivera", "data-keep-link", `data-keep="file:`+budget.ID+`" checked`) {
		t.Errorf("the choice dropped the draft, the attachments or the matter: %s", body)
	}
	if !strings.Contains(body, "matter_q=rivera") {
		t.Errorf("the Change link does not carry the search back: %s", body)
	}
	// The chosen matter is on the send form, so sending files the sent copy to it.
	if !strings.Contains(body, `name="matter_id" value="`+e.m42.ID+`"`) {
		t.Errorf("the send form does not carry the chosen matter: %s", body)
	}
	_ = planning
}

// A matter the address named that the viewer cannot read — deleted, or out of scope —
// does not fail the screen: it warns and offers the matter search again, and the retry
// picks a matter the viewer can read.
func TestComposeMatterGoneWarnsAndOffersSearchAgain(t *testing.T) {
	e := newEnv(t)
	tok := e.core.ContextFor(e.staff, "")
	body := e.open("/compose?matter_id=00000000-0000-0000-0000-000000000000", tok)
	if !contains(body, "The matter named in the address is no longer available", "data-keep-form", "2026-0042", "Pat Rivera") {
		t.Errorf("the gone matter neither warns nor offers the search: %s", body)
	}
	body = e.open("/compose?matter_id="+e.m42.ID, tok)
	if !contains(body, "2026-0042 Rivera estate", "Pat Rivera") || strings.Contains(body, "no longer available") {
		t.Errorf("the retry did not take the matter: %s", body)
	}
}

// The search API carries the client beside every hit — for the bots and the add-in —
// and only for firm staff.
func TestMatterSearchAPICarriesClient(t *testing.T) {
	e := newEnv(t)
	riveraMatters(e)
	var got struct {
		Data []struct {
			ID     string `json:"id"`
			Number string `json:"number"`
			Name   string `json:"name"`
			Status string `json:"status"`
			Client string `json:"client"`
		} `json:"data"`
	}
	e.json(http.StatusOK, http.MethodGet, "/api/matters?q=rivera", e.staff, nil, &got)
	if len(got.Data) != 2 {
		t.Fatalf("the search for rivera found %+v", got.Data)
	}
	for _, m := range got.Data {
		if m.Status == "" || m.Number == "" || m.Name == "" {
			t.Errorf("a hit is missing its number, name or status: %+v", m)
		}
	}
	// The client names the matter's client: Pat for the fixture's, Dana for the new
	// one, and a search by the client's name finds it.
	byClient := 0
	for _, m := range got.Data {
		if m.Number == "2026-0043" && m.Client != "Dana Rivera" {
			t.Errorf("the new matter's client: %+v", m)
		}
		if m.Number == "2026-0042" && m.Client != "Pat Rivera" {
			t.Errorf("the fixture matter's client: %+v", m)
		}
		if m.Client != "" {
			byClient++
		}
	}
	if byClient != 2 {
		t.Fatalf("clients %+v", got.Data)
	}
	e.json(http.StatusOK, http.MethodGet, "/api/matters?q=dana", e.staff, nil, &got)
	if len(got.Data) != 1 || got.Data[0].Number != "2026-0043" {
		t.Fatalf("the search for the client found %+v", got.Data)
	}

	// The add-in's search, over a device grant, carries the client too.
	code, b := e.addin(http.MethodGet, "/addin/api/matters?q=rivera", e.core.NewDevice(e.attorney), nil)
	if code != http.StatusOK {
		t.Fatalf("the add-in search: %d %s", code, b)
	}
	var addin struct {
		Data []struct {
			Number string `json:"number"`
			Client string `json:"client"`
		} `json:"data"`
	}
	if err := json.Unmarshal(b, &addin); err != nil {
		t.Fatal(err)
	}
	if len(addin.Data) != 2 || addin.Data[0].Client == "" || addin.Data[1].Client == "" {
		t.Fatalf("the add-in search lost the clients: %+v", addin.Data)
	}

	// A client is not firm staff: the search is not found for them.
	if code, _, _ := e.call(http.MethodGet, "/api/matters?q=rivera", e.core.AddUser("Casey Client", "client"), "", nil); code != http.StatusNotFound {
		t.Fatalf("the client's search: %d", code)
	}
}

// Clicking Change when composing from a matter-scoped context token or replying to a
// filed message opens the matter picker instead of immediately restoring the implicit
// matter, and searching stays in picker mode until another matter is chosen.
func TestComposeChangeBypassesImplicitMatter(t *testing.T) {
	e := newEnv(t)
	planning, _ := riveraMatters(e)

	// Matter-scoped context token starts with e.m42 selected and offers Change with
	// pick_matter=1.
	scopedTok := e.core.ContextFor(e.staff, e.m42.ID)
	body := e.open("/compose", scopedTok)
	if !contains(body, "2026-0042 Rivera estate", "pick_matter=1", "data-keep-link") {
		t.Fatalf("scoped compose missing matter or Change link: %s", body)
	}
	// Clicking Change opens the picker and drops the implicit matter from the send form.
	body = e.open("/compose?kind=quick&pick_matter=1", scopedTok)
	if !contains(body, "data-keep-form", `name="pick_matter" value="1"`, "2026-0043", "Rivera estate planning") {
		t.Fatalf("Change did not open picker for scoped token: %s", body)
	}
	if strings.Contains(body, `type="hidden" name="matter_id"`) {
		t.Fatalf("Change left implicit matter_id on send form: %s", body)
	}
	// Searching stays in picker mode; choosing selects the new matter.
	body = e.open("/compose?kind=quick&pick_matter=1&matter_q=planning", scopedTok)
	if !contains(body, "2026-0043", "Rivera estate planning") || strings.Contains(body, "2026-0042") {
		t.Fatalf("picker search under scoped token failed: %s", body)
	}
	body = e.open("/compose?kind=quick&pick_matter=1&matter_q=planning&matter_id="+planning, scopedTok)
	if !contains(body, "2026-0043 Rivera estate planning", "Dana Rivera", `name="matter_id" value="`+planning+`"`) {
		t.Fatalf("choosing another matter under scoped token failed: %s", body)
	}

	// Replying to a filed message starts with the filing's matter; Change opens the
	// picker instead of restoring the original filing's matter.
	e.connect(e.admin, "filing", filingAddr)
	e.box(filingAddr).Deliver("INBOX", msg("pat@client.example.test", filingAddr, "Status", "Hello").Raw())
	e.sync()
	filed := e.only("filed")
	if len(filed) != 1 {
		t.Fatalf("expected 1 filed message, got %+v", filed)
	}
	msgID := filed[0].ID
	tok := e.core.ContextFor(e.staff, "")
	body = e.open("/compose?reply_to="+msgID+"&kind=reply", tok)
	if !contains(body, "2026-0042 Rivera estate", "pick_matter=1") {
		t.Fatalf("reply compose missing filing matter or Change link: %s", body)
	}
	body = e.open("/compose?reply_to="+msgID+"&kind=reply&pick_matter=1", tok)
	if !contains(body, "data-keep-form", "2026-0043", "Rivera estate planning") {
		t.Fatalf("Change did not open picker on filed reply: %s", body)
	}
	if strings.Contains(body, `type="hidden" name="matter_id"`) {
		t.Fatalf("Change left reply filing's matter_id on send form: %s", body)
	}
	body = e.open("/compose?reply_to="+msgID+"&kind=reply&pick_matter=1&matter_id="+planning, tok)
	if !contains(body, "2026-0043 Rivera estate planning", `name="matter_id" value="`+planning+`"`) {
		t.Fatalf("choosing another matter on filed reply failed: %s", body)
	}
}
