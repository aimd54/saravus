// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package oidc_test

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/aimd54/saravus/internal/oidc"
	"github.com/aimd54/saravus/internal/sender/sendertest"
)

const canary = "canary-token"

// holdsNothing fails when err, or any error found by unwrapping it, shows
// the token or carries an error of another package's type.
func holdsNothing(t *testing.T, err error) {
	t.Helper()
	if s := fmt.Sprintf("%v %+v %#v", err, err, err); strings.Contains(s, canary) {
		t.Errorf("%T holds the token: %s", err, s)
	}
	if name := fmt.Sprintf("%T", err); !slices.Contains([]string{"*errors.errorString", "*fmt.wrapError", "*fmt.wrapErrors", "*oidc.statusError"}, name) {
		t.Errorf("a %s can be reached: %v", name, err)
	}
	switch u := err.(type) { //nolint:errorlint // each error in the chain is looked at
	case interface{ Unwrap() error }:
		if inner := u.Unwrap(); inner != nil {
			holdsNothing(t, inner)
		}
	case interface{ Unwrap() []error }:
		for _, inner := range u.Unwrap() {
			holdsNothing(t, inner)
		}
	}
}

// raw answers every request with the bytes given, then holds the
// connection open for a moment.
func raw(t *testing.T, answer string) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				defer func() { _ = c.Close() }()
				_, _ = c.Read(make([]byte, 4096))
				_, _ = c.Write([]byte(answer))
				time.Sleep(50 * time.Millisecond)
			}()
		}
	}()
	return "http://" + l.Addr().String()
}

// at gives an issuer whose keys are at address and need the canary token.
func at(t *testing.T, i *sendertest.Issuer, address, caFile string) *oidc.Issuer {
	t.Helper()
	file := filepath.Join(t.TempDir(), "token")
	write(t, file, canary)
	v, err := oidc.NewIssuer(oidc.IssuerOptions{Issuer: i.URL, Audience: "saravus", JWKSURL: address, JWKSTokenFile: file, CAFile: caFile})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestAnAnswerThatEchoesTheTokenIsNotQuoted(t *testing.T) {
	i := sendertest.NewIssuer(t)
	for name, answer := range map[string]string{
		"location":          "HTTP/1.1 302 Found\r\nLocation: http://[" + canary + "\r\nContent-Length: 0\r\n\r\n",
		"not HTTP":          canary + "\r\n\r\n",
		"status":            "HTTP/1.1 " + canary + "\r\n\r\n",
		"version":           canary + " 200 OK\r\n\r\n",
		"header line":       "HTTP/1.1 200 OK\r\n" + canary + "\r\n\r\n",
		"content length":    "HTTP/1.1 200 OK\r\nContent-Length: " + canary + "\r\n\r\n",
		"transfer encoding": "HTTP/1.1 200 OK\r\nTransfer-Encoding: " + canary + "\r\n\r\n",
		"chunk":             "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n" + canary + "\r\n",
		"trailer":           "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n" + canary + "\r\n\r\n",
		"body cut short":    "HTTP/1.1 200 OK\r\nContent-Length: 99\r\n\r\n{\"" + canary,
		"body of a type":    "HTTP/1.1 200 OK\r\nConnection: close\r\n\r\n{\"keys\":\"" + canary + "\"}",
		"body of a key":     "HTTP/1.1 200 OK\r\nConnection: close\r\n\r\n{\"keys\":[{\"kty\":\"EC\",\"crv\":\"" + canary + "\",\"x\":\"AA\",\"y\":\"AA\"}]}",
		"body not JSON":     "HTTP/1.1 200 OK\r\nConnection: close\r\n\r\n" + canary,
	} {
		t.Run(name, func(t *testing.T) {
			address := raw(t, answer)
			_, err := at(t, i, address, "").Verify(ctx, i.Workload(t, "team-sales", "saravus"))
			if !errors.Is(err, oidc.ErrKeys) {
				t.Fatalf("err %v, want ErrKeys", err)
			}
			holdsNothing(t, err)
			if want := oidc.ErrKeys.Error() + ": " + i.URL + ": " + address + ": the answer could not be read"; err.Error() != want {
				t.Errorf("err  %q\nwant %q", err, want)
			}
		})
	}
}

func TestAFailedRequestNamesItsCause(t *testing.T) {
	quoting := errors.New(canary)
	for want, err := range map[string]error{
		"no answer in time":                       context.DeadlineExceeded,
		"the host name cannot be resolved":        &net.OpError{Op: "dial", Err: &net.DNSError{Err: canary, Name: canary}},
		"the connection was refused":              &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)},
		"the server's certificate is not trusted": &tls.CertificateVerificationError{Err: quoting},
		"no connection could be made":             &net.OpError{Op: "dial", Err: quoting},
		"the answer could not be read":            &net.OpError{Op: "read", Err: quoting},
	} {
		got := oidc.Cause(&url.Error{Op: "Get", URL: canary, Err: err})
		if got.Error() != want {
			t.Errorf("%v: %q, want %q", err, got, want)
		}
		holdsNothing(t, got)
	}
}

func TestAServerThatCannotBeUsedIsNamed(t *testing.T) {
	i := sendertest.NewIssuer(t)
	gone := httptest.NewServer(nil)
	gone.Close()
	stranger := httptest.NewTLSServer(nil)
	stranger.Config.ErrorLog = log.New(io.Discard, "", 0)
	defer stranger.Close()
	silent := make(chan struct{})
	slow := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-silent }))
	defer slow.Close()
	defer close(silent)
	for address, want := range map[string]string{
		gone.URL:     "the connection was refused",
		stranger.URL: "the server's certificate is not trusted",
		slow.URL:     "no answer in time",
	} {
		_, err := at(t, i, address, "").Verify(ctx, i.Workload(t, "team-sales", "saravus"))
		if !errors.Is(err, oidc.ErrKeys) || !strings.HasSuffix(err.Error(), address+": "+want) {
			t.Errorf("err %v, want ErrKeys saying %q", err, want)
			continue
		}
		holdsNothing(t, err)
	}
}

type lines struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lines) Write(p []byte) (int, error) { l.mu.Lock(); defer l.mu.Unlock(); return l.b.Write(p) }
func (l *lines) String() string              { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// net/http logs what it reads on a connection kept for reuse.
func TestBytesAfterTheAnswerAreNotLogged(t *testing.T) {
	said := &lines{}
	log.SetOutput(said)
	defer log.SetOutput(os.Stderr)
	i := sendertest.NewIssuer(t)
	keys := string(i.JWKS())
	address := raw(t, fmt.Sprintf("HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s%s", len(keys), keys, canary))
	if _, err := at(t, i, address, "").Verify(ctx, i.Workload(t, "team-sales", "saravus")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if strings.Contains(said.String(), canary) {
		t.Fatalf("logged: %s", said)
	}
}

func TestTheTokenOverTLSStopsAtTheFirstAddress(t *testing.T) {
	i := sendertest.NewIssuer(t)
	var mu sync.Mutex
	var asked []string // each request's server, path and token
	note := func(server string, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, server+r.URL.Path+" "+r.Header.Get("Authorization"))
	}
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		note("other", r)
		_, _ = w.Write(i.JWKS())
	}))
	defer other.Close()
	code, to := 0, ""
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		note("first", r)
		if code != 0 && r.URL.Path == "/keys" {
			http.Redirect(w, r, to, code)
			return
		}
		_, _ = w.Write(i.JWKS())
	}))
	defer srv.Close()
	// Both servers present httptest's one certificate.
	ca := filepath.Join(t.TempDir(), "ca.crt")
	write(t, ca, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})))
	workload := i.Workload(t, "team-sales", "saravus")
	want := []string{"first/keys Bearer " + canary}

	if _, err := at(t, i, srv.URL+"/keys", ca).Verify(ctx, workload); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(asked, want) {
		t.Fatalf("asked %q, want %q", asked, want)
	}
	for _, code = range []int{301, 302, 303, 307, 308} {
		for _, to = range []string{srv.URL + "/moved", other.URL + "/moved"} {
			asked = nil
			_, err := at(t, i, srv.URL+"/keys", ca).Verify(ctx, workload)
			if !errors.Is(err, oidc.ErrKeys) || !strings.Contains(err.Error(), fmt.Sprintf("/keys answered %d", code)) {
				t.Errorf("%d to %s: err %v, want ErrKeys naming the redirect", code, to, err)
			}
			if !slices.Equal(asked, want) {
				t.Errorf("%d to %s: asked %q, want %q", code, to, asked, want)
			}
		}
	}
}
