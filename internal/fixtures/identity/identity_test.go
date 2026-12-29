// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package identity_test checks what Keycloak was recorded answering to
// token exchanges (hack/characterize/identity).
package identity_test

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"

	"github.com/aimd54/saravus/internal/fixtures/recorded"
)

func TestTheAnswersMatchTheirManifestAndThePins(t *testing.T) {
	f, err := os.Open("../../../hack/characterize/identity/pins.env")
	if err != nil {
		t.Fatal(err)
	}
	pins, err := recorded.ReadPins(f)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}
	for _, err := range recorded.Verify(os.DirFS("."), pins) {
		t.Error(err)
	}
}

type answer struct {
	Status   int
	Error    string
	Detail   string `json:"errorDescription"`
	Returned []string
	Claims   map[string]any
	IDClaims map[string]any
	Asked    map[string]string
}

func read(t *testing.T, name string) answer {
	t.Helper()
	b, err := os.ReadFile("http/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var a answer
	if err := json.Unmarshal(b, &a); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return a
}

func TestAnExchangeGivesOneAudience(t *testing.T) {
	filters := map[string]any{"metrics_extra_filters": []any{`{team="sales"}`}}
	person := read(t, "login").Claims["sub"]
	if person == nil {
		t.Fatal("the login names nobody")
	}
	for name, want := range map[string]struct {
		audience string
		access   any
	}{
		"metrics":                  {"metrics", filters},
		"catalog":                  {"catalog", nil},
		"both-scopes-one-audience": {"metrics", filters},
		"scope-without-audience":   {"metrics", filters},
	} {
		a := read(t, name)
		if a.Status != 200 || !reflect.DeepEqual(a.Returned, []string{"access_token"}) {
			t.Errorf("%s: status %d, returned %v", name, a.Status, a.Returned)
		}
		for claim, v := range map[string]any{
			"aud": want.audience, "azp": "saravus", "sub": person,
			"groups": []any{"/team-sales"}, "vm_access": want.access,
		} {
			if !reflect.DeepEqual(a.Claims[claim], v) {
				t.Errorf("%s: %s is %v, want %v", name, claim, a.Claims[claim], v)
			}
		}
	}
}

func TestWhatKeycloakRefuses(t *testing.T) {
	for name, want := range map[string]answer{
		"audience-without-scope":         {Status: 400, Error: "invalid_request", Detail: "Requested audience not available: metrics"},
		"audience-not-allowed":           {Status: 400, Error: "invalid_request", Detail: "Requested audience not available: reports"},
		"audience-and-scope-not-allowed": {Status: 400, Error: "invalid_scope", Detail: "Invalid scopes: reports"},
		"audience-unknown":               {Status: 400, Error: "invalid_client", Detail: "Audience not found"},
		"assertion-for-another-audience": {Status: 400, Error: "invalid_client", Detail: "Invalid token audience"},
		"assertion-of-another-account":   {Status: 400, Error: "invalid_client", Detail: "client_id parameter does not match authenticated client"},
		"no-assertion":                   {Status: 401, Error: "invalid_client", Detail: "Invalid client or Invalid client credentials"},
		"client-without-exchange":        {Status: 400, Error: "invalid_request", Detail: "Standard token exchange is not enabled for the requested client"},
		"subject-of-another-client":      {Status: 403, Error: "access_denied", Detail: "Client is not within the token audience"},
		"refresh-after-logout":           {Status: 400, Error: "invalid_grant", Detail: "Session not active"},
		"exchange-after-logout":          {Status: 400, Error: "invalid_request", Detail: "Invalid token"},
	} {
		got := read(t, name)
		got.Asked = nil
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %+v, want %+v", name, got, want)
		}
	}
}

func TestASecondLoginShowsNoPage(t *testing.T) {
	first, again := read(t, "login"), read(t, "login-again")
	if first.Asked["page"] != "login form" || again.Asked["page"] != "none" {
		t.Errorf("pages shown: %q, then %q", first.Asked["page"], again.Asked["page"])
	}
	if sid := first.IDClaims["sid"]; sid == nil || again.IDClaims["sid"] != sid {
		t.Errorf("sessions %v, then %v", sid, again.IDClaims["sid"])
	}
	for name, a := range map[string]answer{"login": first, "login-again": again} {
		if a.IDClaims["nonce"] != "n-"+name {
			t.Errorf("%s: nonce %v", name, a.IDClaims["nonce"])
		}
	}
}

func TestARefreshCarriesTheGroupsOfTheMoment(t *testing.T) {
	for name, group := range map[string]string{"refresh": "/team-sales", "refresh-after-group-change": "/team-ops"} {
		a := read(t, name)
		if a.Status != 200 || !reflect.DeepEqual(a.Returned, []string{"access_token", "id_token", "refresh_token"}) {
			t.Errorf("%s: status %d, returned %v", name, a.Status, a.Returned)
		}
		for token, claims := range map[string]map[string]any{"access": a.Claims, "ID": a.IDClaims} {
			if !reflect.DeepEqual(claims["groups"], []any{group}) {
				t.Errorf("%s: the %s token's groups are %v, want %s", name, token, claims["groups"], group)
			}
		}
		if _, ok := a.IDClaims["nonce"]; ok {
			t.Errorf("%s: the ID token has a nonce", name)
		}
	}
}
