// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package prom asks a Prometheus API for instant vectors.
package prom

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/token"
)

var (
	// ErrRefused is a 401 or 403: a missing, bad or insufficient token.
	ErrRefused = errors.New("the metrics API refused the request")
	// ErrTooLarge is an answer longer than the limit.
	ErrTooLarge = errors.New("the metrics API's answer is over the size limit")
)

// Options are a client's limits and credential. Zero values take the
// defaults: no token, 5 seconds, 1 MiB.
type Options struct {
	Token    token.Source
	Timeout  time.Duration
	MaxBytes int64
}

// Client asks one Prometheus API.
type Client struct {
	query *url.URL
	opts  Options
	http  *http.Client
}

// New returns a client for the API at base, which must use https unless it
// is on this machine.
func New(base string, opts Options) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("metrics URL %q is not a URL", base)
	}
	if !config.Secure(u) {
		return nil, fmt.Errorf("metrics URL %q must use https", base)
	}
	if opts.Token == nil {
		opts.Token = token.None
	}
	opts.Timeout = cmp.Or(opts.Timeout, 5*time.Second)
	opts.MaxBytes = cmp.Or(opts.MaxBytes, 1<<20)
	return &Client{query: u.JoinPath("api/v1/query"), opts: opts, http: &http.Client{}}, nil
}

// Sample is one series of a vector.
type Sample struct {
	Labels map[string]string
	Value  float64
}

type answer struct {
	Status    string `json:"status"`
	ErrorType string `json:"errorType"`
	Error     string `json:"error"`
	Data      struct {
		ResultType string          `json:"resultType"`
		Result     json.RawMessage `json:"result"`
	} `json:"data"`
}

type series []struct {
	Metric map[string]string `json:"metric"`
	Value  [2]any            `json:"value"`
}

// Query is QueryAs with the client's own token.
func (c *Client) Query(ctx context.Context, q string) ([]Sample, error) {
	return c.QueryAs(ctx, nil, q)
}

// QueryAs evaluates q now, sending the token tok gives, or the client's
// own when tok is nil. An answer without series is an empty, non-nil
// slice and no error: the caller decides what no data means.
func (c *Client) QueryAs(ctx context.Context, tok token.Source, q string) ([]Sample, error) {
	ctx, cancel := context.WithTimeout(ctx, c.opts.Timeout)
	defer cancel()
	if tok == nil {
		tok = c.opts.Token
	}
	bearer, err := tok(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.query.String(), strings.NewReader(url.Values{"query": {q}}.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, fmt.Errorf("%w (%d)", ErrRefused, resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, c.opts.MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > c.opts.MaxBytes {
		return nil, fmt.Errorf("%w (%d bytes)", ErrTooLarge, c.opts.MaxBytes)
	}
	var a answer
	if err := json.Unmarshal(body, &a); err != nil || a.Status != "success" {
		msg := a.Error
		if err != nil {
			msg = http.StatusText(resp.StatusCode)
		}
		return nil, fmt.Errorf("the metrics API answered %d: %s", resp.StatusCode, msg)
	}
	if a.Data.ResultType != "vector" {
		return nil, fmt.Errorf("the metrics API answered a %s, not a vector", a.Data.ResultType)
	}
	var result series
	if err := json.Unmarshal(a.Data.Result, &result); err != nil {
		return nil, fmt.Errorf("the metrics API answered a vector that does not decode: %w", err)
	}
	out := make([]Sample, 0, len(result))
	for _, r := range result {
		s, _ := r.Value[1].(string)
		v, err := strconv.ParseFloat(s, 64)
		if err != nil {
			return nil, fmt.Errorf("the metrics API answered a value %q: %w", s, err)
		}
		out = append(out, Sample{Labels: r.Metric, Value: v})
	}
	return out, nil
}
