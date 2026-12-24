// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

package relay

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/aimd54/saravus/internal/intake"
	"github.com/aimd54/saravus/internal/owner"
	"github.com/aimd54/saravus/internal/token"
)

// client sends one event at a time to intake.
type client struct {
	url   string
	token token.Source
	http  *http.Client
	log   *slog.Logger
	// firstWait doubles up to maxWait between failed attempts. maxWait
	// bounds Retry-After too.
	firstWait, maxWait time.Duration
}

// attempts bounds the tries of an event intake answers with an error of
// its own, which can be about the event.
const attempts = 10

func newClient(target, caFile string, tok token.Source, log *slog.Logger) (*client, error) {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if caFile != "" {
		pem, err := os.ReadFile(caFile) //nolint:gosec // G304: the operator names the CA file
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%s: no certificate", caFile)
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	return &client{url: strings.TrimSuffix(target, "/") + "/api/v1/lineage", token: tok, log: log, firstWait: time.Second, maxWait: time.Minute,
		// A redirect is not followed: it would carry the token elsewhere.
		http: &http.Client{Timeout: 30 * time.Second, Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// answer is what intake said to one attempt.
type answer struct {
	code   int
	status string // stored or duplicate
	// reason is one of intake's own refusals, or empty.
	reason     string
	retryAfter time.Duration // negative when not given
}

// errNoToken reports a token that cannot be read.
var errNoToken = errors.New("no token to send with")

func (c *client) post(ctx context.Context, team string, body []byte) (answer, error) {
	tok, err := c.token(ctx)
	if err != nil {
		return answer{}, fmt.Errorf("%w: %w", errNoToken, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return answer{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	if team != owner.Unowned {
		req.Header.Set(intake.TeamHeader, team)
	}
	res, err := c.http.Do(req)
	if err != nil {
		return answer{}, err
	}
	defer func() { _ = res.Body.Close() }()
	var said struct {
		Status string `json:"status"`
		Error  string `json:"error"`
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 1<<16))
	if err != nil {
		return answer{}, err
	}
	_ = json.Unmarshal(b, &said)
	a := answer{code: res.StatusCode, status: said.Status, reason: intake.Reason(said.Error), retryAfter: -1}
	if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && s >= 0 {
		a.retryAfter = time.Duration(min(s, 3600)) * time.Second
	}
	return a, nil
}

// unreached reports that nothing was sent, for want of a token, a
// connection or a certificate to trust, which concerns every event.
func unreached(err error) bool {
	var op *net.OpError
	var bad *tls.CertificateVerificationError
	return errors.Is(err, errNoToken) || errors.As(err, &bad) || errors.As(err, &op) && op.Op == "dial"
}

// describe is an error in words that quote nothing the other end sent,
// which may be the request, token included.
func describe(err error) string {
	var timeout net.Error
	switch {
	case unreached(err):
		return err.Error()
	case errors.As(err, &timeout) && timeout.Timeout():
		return "no answer in time"
	}
	return "the connection gave no answer"
}

// outcome is what one attempt leaves to do.
type outcome int

const (
	stored  outcome = iota
	refused         // the event is not sent again
	later           // this event is tried again, and others go before it
	paused          // no event goes before this one is tried again
)

// send tries the next event of a run once. For later and paused it gives
// how long to wait.
func (c *client) send(ctx context.Context, r *run) (outcome, time.Duration) {
	body := r.start
	if r.started {
		body = r.end
	}
	log := c.log.With("job", r.job.name, "query", r.query)
	pause := max(r.wait, c.firstWait)
	r.wait = min(2*pause, c.maxWait)
	a, err := c.post(ctx, r.job.team, body)
	switch {
	case ctx.Err() != nil:
		r.maybe = true
		return paused, 0
	case err != nil:
		r.maybe = r.maybe || !unreached(err)
		log.Warn("intake not reached, trying again", "err", describe(err), "in", pause.String())
		if unreached(err) {
			return paused, pause
		}
		return later, pause
	case a.code == http.StatusOK && (a.status == "stored" || a.status == "duplicate" && r.maybe):
		return stored, 0
	case a.code == http.StatusOK && a.status == "duplicate":
		log.Error("intake already had a run that was never sent: another sender may use this run's ID", "run", r.id)
		return refused, 0
	case a.code == http.StatusConflict:
		log.Error("intake has this run under another job: another sender may use this run's ID", "run", r.id, "reason", a.reason)
		return refused, 0
	case a.code == http.StatusTooManyRequests || a.code == http.StatusServiceUnavailable:
		r.maybe = r.maybe || a.code == http.StatusServiceUnavailable
		if a.retryAfter >= 0 {
			pause = min(a.retryAfter, c.maxWait)
		}
		log.Warn("intake asked to wait", "status", a.code, "in", pause.String())
		return paused, pause
	case a.code == http.StatusBadGateway || a.code == http.StatusGatewayTimeout:
		r.maybe = true
		log.Warn("a gateway did not reach intake, trying again", "status", a.code, "in", pause.String())
		return later, pause
	case a.code >= 500 && r.errored < attempts-1:
		r.maybe = true
		r.errored++
		log.Warn("intake failed, trying again", "status", a.code, "reason", a.reason, "in", pause.String())
		return later, pause
	}
	log.Error("event refused", "status", a.code, "reason", a.reason)
	return refused, 0
}
