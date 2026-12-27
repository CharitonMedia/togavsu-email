package server

// The notices form posts its tick box the way a browser does: a hidden false field
// beside the box, so the choice arrives twice when the box is ticked and once when it
// is not. decode reads the pair as one tick, in any order, and an unreadable choice
// fails the decode so the handler can keep what was typed.

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// tickBoxForm is the notices form's fields.
type tickBoxForm struct {
	NotifyUnfiled bool   `json:"notify_unfiled"`
	Signature     string `json:"signature_text"`
}

// decodePost decodes a browser form post into dst.
func decodePost(t *testing.T, f url.Values, dst any) error {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/prefs", strings.NewReader(f.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return decode(req, dst)
}

func TestDecodeTickBox(t *testing.T) {
	for _, tc := range []struct {
		name  string
		value []string
		want  bool
	}{
		{"a ticked box on its own", []string{"true"}, true},
		{"an unticked box: the hidden false on its own", []string{"false"}, false},
		{"a valueless box", []string{"on"}, true},
		{"the hidden false beside the ticked true box", []string{"false", "true"}, true},
		{"the ticked true box beside the hidden false", []string{"true", "false"}, true},
		{"two hidden falses", []string{"false", "false"}, false},
	} {
		var b tickBoxForm
		f := url.Values{"notify_unfiled": tc.value, "signature_text": {"one\ntwo"}}
		if err := decodePost(t, f, &b); err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if b.NotifyUnfiled != tc.want || b.Signature != "one\ntwo" {
			t.Errorf("%s: got %+v, want tick %v", tc.name, b, tc.want)
		}
	}
	// An unreadable choice fails the decode, so the handler can keep what was typed.
	var b tickBoxForm
	err := decodePost(t, url.Values{"notify_unfiled": {"maybe"}, "signature_text": {"typed"}}, &b)
	if err == nil {
		t.Fatal("an unreadable choice decoded without an error")
	}
	status, code, detail := statusOf(err)
	if status != http.StatusBadRequest || code != "validation_failed" || detail != "bad form fields" {
		t.Errorf("an unreadable choice: %d %q %q, want 400 validation_failed bad form fields", status, code, detail)
	}
}
