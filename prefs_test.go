package email_test

// E05 covers the notices form on the Mail accounts tab. The browser posts its tick
// box the way forms do: a hidden false field beside the box, so the choice arrives
// twice when it is on and once when it is off. The save reads the pair, the reload
// draws the saved state back, a new email's draft carries the signature, and failed
// input keeps what was typed. Every name, address and signature below is synthetic,
// and nothing is delivered.

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// noticesSig is a multiline signature, as the form's textarea holds it.
const noticesSig = "Sam Staff\nTogavsu Email for the firm\nfirm.example.test"

// savedPrefs is what GET /api/prefs answers.
type savedPrefs struct {
	NotifyUnfiled bool   `json:"notify_unfiled"`
	SignatureText string `json:"signature_text"`
}

// noticesForm is the notices form's post as the browser sends it: the hidden false
// field, the ticked true box when ticked, and the typed signature.
func noticesForm(tok string, ticked bool, sig string) url.Values {
	f := url.Values{"context": {tok}, "signature_text": {sig}}
	if ticked {
		f["notify_unfiled"] = []string{"false", "true"}
	} else {
		f["notify_unfiled"] = []string{"false"}
	}
	return f
}

// TestNoticesFormSavesChoiceAndSignature exercises every allowed notice choice with a
// multiline signature: the form saves, the reload draws the saved choice and signature
// back, and the composed preview of a new email carries the signature.
func TestNoticesFormSavesChoiceAndSignature(t *testing.T) {
	e := newEnv(t)
	tok := e.core.ContextFor(e.staff, "")
	for _, ticked := range []bool{true, false} {
		if w := e.formPost("/api/prefs", noticesForm(tok, ticked, noticesSig)); w.Code != http.StatusSeeOther {
			t.Fatalf("ticked %v: the save answered %d: %s", ticked, w.Code, w.Body)
		}
		var p savedPrefs
		e.json(http.StatusOK, http.MethodGet, "/api/prefs", e.staff, nil, &p)
		if p.NotifyUnfiled != ticked || p.SignatureText != noticesSig {
			t.Fatalf("ticked %v: saved %+v", ticked, p)
		}
		// The reload draws the saved choice and the saved signature back.
		body := e.open("/accounts", tok)
		if got := strings.Contains(body, `value="true" checked`); got != ticked {
			t.Errorf("ticked %v: the reloaded panel's tick is %v", ticked, got)
		}
		if !strings.Contains(body, noticesSig) {
			t.Errorf("ticked %v: the reloaded panel does not draw the signature", ticked)
		}
		// The composed preview: a new email's draft carries the signature.
		var d composeDraft
		e.json(http.StatusOK, http.MethodGet, "/api/compose", e.staff, nil, &d)
		if !strings.Contains(d.Body, "-- \n"+noticesSig) {
			t.Errorf("ticked %v: the draft does not carry the signature: %q", ticked, d.Body)
		}
	}
}

// TestNoticesFormFailedInputKeepsText: a post whose notice choice cannot be read fails
// the save. The browser is sent back to the accounts screen, which says the save did
// not happen and keeps the typed signature in the form, once; the saved choice and
// signature stand, and nothing is persisted.
func TestNoticesFormFailedInputKeepsText(t *testing.T) {
	e := newEnv(t)
	tok := e.core.ContextFor(e.staff, "")
	if w := e.formPost("/api/prefs", noticesForm(tok, true, "Saved signature")); w.Code != http.StatusSeeOther {
		t.Fatalf("the save answered %d", w.Code)
	}
	f := noticesForm(tok, true, "Saved signature")
	f.Set("notify_unfiled", "maybe")
	f.Set("signature_text", "Typed but not saved\nsecond line")
	w := e.formPost("/api/prefs", f)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("failed input: %d: %s", w.Code, w.Body)
	}
	if loc := w.Header().Get("Location"); !strings.Contains(loc, "notices=failed") {
		t.Errorf("the failed save went to %q", loc)
	}
	body := e.open("/accounts?notices=failed", tok)
	if !strings.Contains(body, "were not saved") {
		t.Error("the screen does not say the save failed")
	}
	if !strings.Contains(body, "Typed but not saved\nsecond line") {
		t.Error("the screen did not keep the typed signature")
	}
	if !strings.Contains(body, `value="true" checked`) {
		t.Error("the screen lost the saved notice choice")
	}
	// The kept text comes back once, as a kept draft does.
	if body := e.open("/accounts?notices=failed", tok); strings.Contains(body, "Typed but not saved") {
		t.Error("the typed signature came back a second time")
	}
	// Nothing was persisted: the saved choice and signature stand.
	var p savedPrefs
	e.json(http.StatusOK, http.MethodGet, "/api/prefs", e.staff, nil, &p)
	if !p.NotifyUnfiled || p.SignatureText != "Saved signature" {
		t.Fatalf("the failed save persisted %+v", p)
	}
}

// TestNoticesMissingChoiceAndSignatureOnItsOwn: a post without the notice choice falls
// to the default, off, and still saves the signature; a signature change stands on its
// own; the JSON API refuses an unreadable choice and saves nothing; and a save upgrades
// in place a preferences row the unfiled notice stamp already created.
func TestNoticesMissingChoiceAndSignatureOnItsOwn(t *testing.T) {
	e := newEnv(t)
	tok := e.core.ContextFor(e.staff, "")
	if w := e.formPost("/api/prefs", noticesForm(tok, true, "First signature")); w.Code != http.StatusSeeOther {
		t.Fatalf("the save answered %d", w.Code)
	}
	// The signature changes on its own: the choice stands, the signature is new.
	f := noticesForm(tok, true, "Second signature")
	if w := e.formPost("/api/prefs", f); w.Code != http.StatusSeeOther {
		t.Fatalf("the signature change answered %d", w.Code)
	}
	var p savedPrefs
	e.json(http.StatusOK, http.MethodGet, "/api/prefs", e.staff, nil, &p)
	if !p.NotifyUnfiled || p.SignatureText != "Second signature" {
		t.Fatalf("after the signature change: %+v", p)
	}
	// A post without the notice choice: the choice falls to its default, off, and the
	// signature still saves.
	delete(f, "notify_unfiled")
	f.Set("signature_text", "Third signature")
	if w := e.formPost("/api/prefs", f); w.Code != http.StatusSeeOther {
		t.Fatalf("the missing-choice post answered %d", w.Code)
	}
	e.json(http.StatusOK, http.MethodGet, "/api/prefs", e.staff, nil, &p)
	if p.NotifyUnfiled || p.SignatureText != "Third signature" {
		t.Fatalf("after the missing choice: %+v", p)
	}
	// The JSON API refuses an unreadable choice and saves nothing.
	code, b, _ := e.call(http.MethodPost, "/api/prefs", e.staff, "", map[string]any{"notify_unfiled": "yes", "signature_text": "Refused"})
	if code != http.StatusBadRequest {
		t.Fatalf("the unreadable choice answered %d: %s", code, b)
	}
	e.json(http.StatusOK, http.MethodGet, "/api/prefs", e.staff, nil, &p)
	if p.NotifyUnfiled || p.SignatureText != "Third signature" {
		t.Fatalf("the refused post persisted %+v", p)
	}
	// A row the unfiled notice stamp already created is upgraded in place: the save
	// fills the choice and the signature and keeps the stamp.
	ctx := context.Background()
	stamp := e.now().UnixMilli()
	if _, err := e.db.Module.ExecContext(ctx, `INSERT INTO user_prefs (user_id, unfiled_notified_at) VALUES ($1, $2)`, e.staff2.ID, stamp); err != nil {
		t.Fatal(err)
	}
	if w := e.formPost("/api/prefs", noticesForm(e.core.ContextFor(e.staff2, ""), true, "Robin's signature")); w.Code != http.StatusSeeOther {
		t.Fatalf("the upgrade save answered %d", w.Code)
	}
	var got int64
	if err := e.db.Module.QueryRowContext(ctx, `SELECT unfiled_notified_at FROM user_prefs WHERE user_id = $1`, e.staff2.ID).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != stamp {
		t.Errorf("the save dropped the notice stamp: %d, want %d", got, stamp)
	}
	var p2 savedPrefs
	e.json(http.StatusOK, http.MethodGet, "/api/prefs", e.staff2, nil, &p2)
	if !p2.NotifyUnfiled || p2.SignatureText != "Robin's signature" {
		t.Fatalf("the upgraded row: %+v", p2)
	}
}
