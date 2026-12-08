package coreapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A scope refusal is read both as the contract's scope_denied and as the 403 forbidden
// "token is missing a scope" the pinned core's routes answer, whose text comes in
// message rather than detail.
func TestIsScopeDenied(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
		want   bool
	}{
		{http.StatusForbidden, `{"code":"scope_denied","detail":"ai:use"}`, true},
		{http.StatusForbidden, `{"code":"forbidden","message":"token is missing a scope"}`, true},
		{http.StatusForbidden, `{"code":"forbidden","message":"not on the matter's wall"}`, false},
		{http.StatusNotFound, `{"code":"not_found"}`, false},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(tc.status)
			fmt.Fprint(w, tc.body)
		}))
		c := &Client{Base: srv.URL, Token: "test-token-" + t.Name(), HTTP: srv.Client()}
		err := c.Call(context.Background(), http.MethodPost, "/api/v1/ai/calls", Auth{}, "", map[string]any{}, nil)
		srv.Close()
		if got := IsScopeDenied(err); got != tc.want {
			t.Errorf("%d %s: IsScopeDenied = %v (%v)", tc.status, tc.body, got, err)
		}
	}
}

// matchMail's answer decodes as the contract shapes it (MailMatchResult): each matter
// carries one via string, and a contact's id is "id".
func TestMatchMailDecodesContract(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"contacts_by_address":{"pat@client.example.test":[{"id":"c1","given_name":"Pat","family_name":"Doe","full_name":"Pat Doe","kind":"person"}]},`+
			`"matters":[{"id":"m1","number":"2026-0042","name":"Doe v. Roe","status":"open","case_number":"","practice_area":"","clients":[{"given_name":"Pat","family_name":"Doe"}],"via":"address"}],`+
			`"match_token":"tok"}`)
	}))
	defer srv.Close()
	c := &Client{Base: srv.URL, Token: "test-token-" + t.Name(), HTTP: srv.Client()}
	ans, err := c.MatchMail(context.Background(), Service, MatchRequest{Addresses: []string{"pat@client.example.test"}})
	if err != nil {
		t.Fatal(err)
	}
	if cs := ans.ContactsByAddress["pat@client.example.test"]; len(cs) != 1 || cs[0].ContactID != "c1" {
		t.Fatalf("contacts %+v", ans.ContactsByAddress)
	}
	if len(ans.Matters) != 1 || !ans.Matters[0].HasVia("address") || ans.MatchToken != "tok" {
		t.Fatalf("matters %+v", ans)
	}
}
