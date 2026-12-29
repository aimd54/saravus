// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package iceberg reads a table's snapshots from an Iceberg REST catalog
// and tells its writes from its rewrites.
package iceberg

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
	"sync"
	"time"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/token"
)

var (
	// ErrNoTable is a 404 naming NoSuchTableException.
	ErrNoTable = errors.New("the catalog has no such table")
	// ErrRefused is a 401 or 403: a missing, bad or insufficient token.
	ErrRefused = errors.New("the catalog refused the request")
	// ErrTooLarge is an answer longer than the limit.
	ErrTooLarge = errors.New("the catalog's answer is over the size limit")
)

// Options are a client's limits and credential. Zero values take the
// defaults: no token, 5 seconds, 16 MiB.
type Options struct {
	Token    token.Source
	Timeout  time.Duration
	MaxBytes int64
}

// Client reads tables from one warehouse of a catalog.
type Client struct {
	base      string
	warehouse string
	opts      Options
	http      *http.Client

	mu        sync.Mutex
	prefix    string
	separator string
	known     bool
}

// New returns a client for the catalog at base, which must use https unless
// it is on this machine.
func New(base, warehouse string, opts Options) (*Client, error) {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("catalog URL %q is not a URL", base)
	}
	if !config.Secure(u) {
		return nil, fmt.Errorf("catalog URL %q must use https", base)
	}
	if opts.Token == nil {
		opts.Token = token.None
	}
	opts.Timeout = cmp.Or(opts.Timeout, 5*time.Second)
	opts.MaxBytes = cmp.Or(opts.MaxBytes, 16<<20)
	return &Client{base: strings.TrimSuffix(base, "/"), warehouse: warehouse, opts: opts, http: &http.Client{}}, nil
}

// Table is what the catalog holds for one table, its times in UTC.
type Table struct {
	Found   bool
	Current *Snapshot
	// LastWrite is the newest snapshot in the log that may have changed
	// the table's data, at the time the log gives it; nil when there is
	// none.
	LastWrite *Snapshot
	// Log is the time of every entry in the history of the main branch,
	// oldest first, and Writes the times of those whose snapshot may have
	// changed the data: every one but a replace.
	Log, Writes []time.Time
}

// Snapshot is one commit to the table. A count the summary leaves out is
// nil.
type Snapshot struct {
	At           time.Time
	Operation    string
	Engine       string
	FlinkJobID   string
	AddedRecords *int64
	TotalRecords *int64
}

type loaded struct {
	Metadata struct {
		CurrentSnapshotID *int64 `json:"current-snapshot-id"`
		Snapshots         []struct {
			ID          int64   `json:"snapshot-id"`
			TimestampMs int64   `json:"timestamp-ms"`
			Summary     summary `json:"summary"`
		} `json:"snapshots"`
		SnapshotLog []struct {
			TimestampMs int64 `json:"timestamp-ms"`
			ID          int64 `json:"snapshot-id"`
		} `json:"snapshot-log"`
	} `json:"metadata"`
}

// summary holds the keys of a snapshot's summary that are read; the rest
// are skipped while decoding.
type summary struct {
	Operation  string `json:"operation"`
	Engine     string `json:"engine-name"`
	FlinkJobID string `json:"flink.job-id"`
	Added      string `json:"added-records"`
	Total      string `json:"total-records"`
}

// rewrite tells a snapshot that only rewrote files, which Iceberg calls
// replace: "files are removed and replaced, without changing the data".
func rewrite(operation string) bool { return operation == "replace" }

// Table is TableAs with the client's own token.
func (c *Client) Table(ctx context.Context, namespace []string, table string) (Table, error) {
	return c.TableAs(ctx, nil, namespace, table)
}

// TableAs reads the table's snapshots and tells its writes from its
// rewrites, asking the catalog for its prefix first if it has not answered
// yet.
// Every request sends the token tok gives, or the client's own when tok
// is nil.
func (c *Client) TableAs(ctx context.Context, tok token.Source, namespace []string, table string) (Table, error) {
	if tok == nil {
		tok = c.opts.Token
	}
	ctx, cancel := context.WithTimeout(ctx, c.opts.Timeout)
	defer cancel()
	prefix, sep, err := c.config(ctx, tok)
	if err != nil {
		return Table{}, err
	}
	parts := make([]string, len(namespace))
	for i, n := range namespace {
		parts[i] = url.PathEscape(n)
	}
	path := c.base + "/v1/"
	if prefix != "" {
		path += prefix + "/"
	}
	path += "namespaces/" + strings.Join(parts, sep) + "/tables/" + url.PathEscape(table) + "?snapshots=all"
	body, err := c.get(ctx, tok, path)
	if err != nil {
		return Table{}, err
	}
	var l loaded
	if err := json.Unmarshal(body, &l); err != nil {
		return Table{}, fmt.Errorf("the catalog answered a table that does not decode: %w", err)
	}
	m := l.Metadata
	byID := make(map[int64]Snapshot, len(m.Snapshots))
	for _, s := range m.Snapshots {
		byID[s.ID] = Snapshot{
			At:           time.UnixMilli(s.TimestampMs).UTC(),
			Operation:    s.Summary.Operation,
			Engine:       s.Summary.Engine,
			FlinkJobID:   s.Summary.FlinkJobID,
			AddedRecords: count(s.Summary.Added),
			TotalRecords: count(s.Summary.Total),
		}
	}
	t := Table{Found: true, Log: make([]time.Time, 0, len(m.SnapshotLog)), Writes: make([]time.Time, 0, len(m.SnapshotLog))}
	for _, e := range m.SnapshotLog {
		at := time.UnixMilli(e.TimestampMs).UTC()
		t.Log = append(t.Log, at)
		s, known := byID[e.ID]
		if known && rewrite(s.Operation) {
			continue
		}
		t.Writes = append(t.Writes, at)
		s.At = at
		t.LastWrite = &s
	}
	if m.CurrentSnapshotID == nil || *m.CurrentSnapshotID == -1 {
		return t, nil
	}
	current, ok := byID[*m.CurrentSnapshotID]
	if !ok {
		return Table{}, fmt.Errorf("the catalog's answer lacks its current snapshot %d", *m.CurrentSnapshotID)
	}
	t.Current = &current
	if len(m.SnapshotLog) == 0 && !rewrite(current.Operation) {
		t.LastWrite = t.Current
	}
	return t, nil
}

func count(s string) *int64 {
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return nil
	}
	return &n
}

// config gives the catalog's prefix and namespace separator, asked once
// and kept; a failed answer is asked again on the next call.
func (c *Client) config(ctx context.Context, tok token.Source) (prefix, sep string, err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.known {
		return c.prefix, c.separator, nil
	}
	body, err := c.get(ctx, tok, c.base+"/v1/config?"+url.Values{"warehouse": {c.warehouse}}.Encode())
	if err != nil {
		return "", "", err
	}
	var cfg struct {
		Overrides map[string]string `json:"overrides"`
		Defaults  map[string]string `json:"defaults"`
	}
	if err := json.Unmarshal(body, &cfg); err != nil {
		return "", "", fmt.Errorf("the catalog answered a configuration that does not decode: %w", err)
	}
	setting := func(k string) string { return cmp.Or(cfg.Overrides[k], cfg.Defaults[k]) }
	c.prefix, c.separator, c.known = setting("prefix"), cmp.Or(setting("namespace-separator"), "%1F"), true
	return c.prefix, c.separator, nil
}

type failure struct {
	Error struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

// get reads the answer to a GET of u, turning a refusal, an error status
// or an answer over the limit into an error.
func (c *Client) get(ctx context.Context, tok token.Source, u string) ([]byte, error) {
	bearer, err := tok(ctx)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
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
	if resp.StatusCode == http.StatusOK {
		return body, nil
	}
	var f failure
	_ = json.Unmarshal(body, &f)
	if resp.StatusCode == http.StatusNotFound && f.Error.Type == "NoSuchTableException" {
		return nil, fmt.Errorf("%w: %s", ErrNoTable, f.Error.Message)
	}
	msg := cmp.Or(f.Error.Message, http.StatusText(resp.StatusCode))
	return nil, fmt.Errorf("the catalog answered %d: %s", resp.StatusCode, msg)
}
