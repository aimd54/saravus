// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package oidc_test

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/aimd54/saravus/internal/oidc"
	"github.com/aimd54/saravus/internal/sender/sendertest"
)

// write replaces a file the way a projected volume does: whole, by rename.
func write(t *testing.T, file, content string) {
	t.Helper()
	next := file + ".next"
	if err := os.WriteFile(next, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(next, file); err != nil {
		t.Fatal(err)
	}
}

// withToken gives an issuer whose keys need the token in a file.
func withToken(t *testing.T, i *sendertest.Issuer, content string) (v *oidc.Issuer, file string) {
	t.Helper()
	file = filepath.Join(t.TempDir(), "token")
	write(t, file, content)
	v, err := oidc.NewIssuer(oidc.IssuerOptions{Issuer: i.URL, Audience: "saravus", JWKSURL: i.URL + "/keys", JWKSTokenFile: file})
	if err != nil {
		t.Fatal(err)
	}
	v.SetRefetch(0)
	v.SetRetry(0)
	return v, file
}

func TestTheTokenIsSentForTheKeysAndReadAgain(t *testing.T) {
	i := sendertest.NewIssuer(t)
	i.RequireToken("first")
	v, file := withToken(t, i, "first\n")
	if _, err := v.Verify(ctx, i.Workload(t, "team-sales", "saravus")); err != nil {
		t.Fatal(err)
	}
	i.Rotate()
	i.RequireToken("second")
	write(t, file, "second\n")
	if _, err := v.Verify(ctx, i.Workload(t, "team-sales", "saravus")); err != nil {
		t.Fatalf("after the token was renewed: %v", err)
	}
	if got, want := i.KeyRequests(), []string{"Bearer first", "Bearer second"}; !slices.Equal(got, want) {
		t.Fatalf("the keys were asked for with %q, want %q", got, want)
	}
}

func TestWithoutATokenFileNoneIsSent(t *testing.T) {
	i := sendertest.NewIssuer(t)
	if _, err := issuer(t, i).Verify(ctx, i.Workload(t, "team-sales", "saravus")); err != nil {
		t.Fatal(err)
	}
	if got := i.KeyRequests(); !slices.Equal(got, []string{""}) {
		t.Fatalf("the keys were asked for with %q, want one request without a token", got)
	}
}

// The other server is on the same host, to which net/http itself would
// forward the header.
func TestNoRedirectIsFollowedWithTheToken(t *testing.T) {
	i := sendertest.NewIssuer(t)
	var asked []string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Header.Get("Authorization"))
		_, _ = w.Write(i.JWKS())
	}))
	defer other.Close()
	i.RedirectKeys(other.URL + "/keys?echo=canary-token")
	v, _ := withToken(t, i, "canary-token")
	_, err := v.Verify(ctx, i.Workload(t, "team-sales", "saravus"))
	if !errors.Is(err, oidc.ErrKeys) || !strings.Contains(err.Error(), "/keys answered 302") {
		t.Fatalf("err %v, want ErrKeys naming the redirect", err)
	}
	if strings.Contains(err.Error(), "canary-token") {
		t.Fatalf("the error holds the token: %v", err)
	}
	if len(asked) != 0 {
		t.Fatalf("the other address was asked with %q", asked)
	}
	if got := i.KeyRequests(); !slices.Equal(got, []string{"Bearer canary-token"}) {
		t.Fatalf("the keys were asked for with %q", got)
	}
}

func TestTheTokenIsNotSentOverPlainHTTP(t *testing.T) {
	i := sendertest.NewIssuer(t)
	file := filepath.Join(t.TempDir(), "token")
	write(t, file, "canary-token")
	v, err := oidc.NewIssuer(oidc.IssuerOptions{Issuer: i.URL, Audience: "saravus", JWKSURL: "http://keys.internal/keys", JWKSTokenFile: file})
	if err != nil {
		t.Fatal(err)
	}
	_, err = v.Verify(ctx, i.Workload(t, "team-sales", "saravus"))
	if !errors.Is(err, oidc.ErrKeys) || !strings.Contains(err.Error(), "must be fetched over https") {
		t.Fatalf("err %v, want ErrKeys refusing plain http", err)
	}
}

func TestAnUnusableTokenFileIsRefusedAtStart(t *testing.T) {
	dir := t.TempDir()
	empty, closed := filepath.Join(dir, "empty"), filepath.Join(dir, "closed")
	write(t, empty, " \n")
	write(t, closed, "canary-token")
	if err := os.Chmod(closed, 0); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct{ url, file, want string }{
		"missing":    {"https://a.internal/k", filepath.Join(dir, "missing"), "no such file"},
		"empty":      {"https://a.internal/k", empty, "is empty"},
		"unreadable": {"https://a.internal/k", closed, "permission denied"},
		"no address": {"", closed, "requires their address"},
	} {
		if name == "unreadable" && os.Geteuid() == 0 {
			continue // root reads any file
		}
		_, err := oidc.NewIssuer(oidc.IssuerOptions{Issuer: "https://a.internal", Audience: "saravus", JWKSURL: tc.url, JWKSTokenFile: tc.file})
		if err == nil || !strings.Contains(err.Error(), tc.want) || (tc.url != "" && !strings.Contains(err.Error(), tc.file)) {
			t.Errorf("%s: err %v, want it to say %q and name the file", name, err, tc.want)
		}
	}
}

// Keys already held go on verifying; an unknown key is an outage, not a
// bad token, and is not asked for without the token.
func TestATokenFileThatGoesAwayLater(t *testing.T) {
	for name, tc := range map[string]struct {
		spoil func(t *testing.T, file string)
		want  string
	}{
		"missing": {func(t *testing.T, file string) {
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
		}, "no such file"},
		"empty":     {func(t *testing.T, file string) { write(t, file, "") }, "is empty"},
		"two lines": {func(t *testing.T, file string) { write(t, file, "canary-token\ncanary-token") }, "holds a character that cannot be sent"},
	} {
		t.Run(name, func(t *testing.T) {
			i := sendertest.NewIssuer(t)
			i.RequireToken("canary-token")
			v, file := withToken(t, i, "canary-token")
			held := i.Workload(t, "team-sales", "saravus")
			if _, err := v.Verify(ctx, held); err != nil {
				t.Fatal(err)
			}
			tc.spoil(t, file)
			i.Rotate()
			unknown := i.Workload(t, "team-sales", "saravus")
			_, err := v.Verify(ctx, unknown)
			if !errors.Is(err, oidc.ErrKeys) || errors.Is(err, oidc.ErrToken) || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err %v, want ErrKeys saying %q", err, tc.want)
			}
			if strings.Contains(err.Error(), "canary-token") {
				t.Fatalf("the error holds the token: %v", err)
			}
			if got := i.KeyRequests(); len(got) != 1 {
				t.Fatalf("the keys were asked for with %q, want the first request alone", got)
			}
			if _, err := v.Verify(ctx, held); err != nil {
				t.Fatalf("a token whose key is held: %v", err)
			}
			write(t, file, "canary-token")
			if _, err := v.Verify(ctx, unknown); err != nil {
				t.Fatalf("after the file returned: %v", err)
			}
		})
	}
}

func TestARefusedTokenIsNotInTheError(t *testing.T) {
	i := sendertest.NewIssuer(t)
	i.RequireToken("another")
	v, _ := withToken(t, i, "canary-token")
	_, err := v.Verify(ctx, i.Workload(t, "team-sales", "saravus"))
	if !errors.Is(err, oidc.ErrKeys) || !strings.Contains(err.Error(), "answered 401") || strings.Contains(err.Error(), "canary-token") {
		t.Fatalf("err %v, want ErrKeys saying 401 without the token", err)
	}
}

// A password in the address of the keys shows in no error, with a token or
// without, for a refusal or for no answer.
func TestThePasswordInTheAddressIsNotInTheError(t *testing.T) {
	i := sendertest.NewIssuer(t)
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer refusing.Close()
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()
	file := filepath.Join(t.TempDir(), "token")
	write(t, file, "token")
	for what, server := range map[string]string{"refused": refusing.URL, "no answer": gone.URL} {
		for _, tokenFile := range []string{"", file} {
			keys := strings.Replace(server, "http://", "http://reader:hunter2@", 1) + "/keys"
			v, err := oidc.NewIssuer(oidc.IssuerOptions{Issuer: i.URL, Audience: "saravus", JWKSURL: keys, JWKSTokenFile: tokenFile})
			if err != nil {
				t.Fatal(err)
			}
			_, err = v.Verify(ctx, i.Workload(t, "team-sales", "saravus"))
			if err == nil || !strings.Contains(err.Error(), "reader:") {
				t.Errorf("%s, token file %q: %v, want an error with the address", what, tokenFile, err)
			} else if strings.Contains(err.Error(), "hunter2") {
				t.Errorf("%s, token file %q: the password is in %q", what, tokenFile, err)
			}
		}
	}
}
