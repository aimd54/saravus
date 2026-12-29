// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package replay sends events again to an intake, from files, so that a
// gap left by an outage can be filled. Events go through intake's own
// route with a sender's token, so they pass the same checks as live ones,
// and intake records a repeated event once, so replaying twice is safe.
package replay

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// Options says where to send and as whom.
type Options struct {
	Target    string
	TokenFile string
	Client    *http.Client
	MaxWait   time.Duration
	Attempts  int
}

// Input is one file of events.
type Input struct {
	Name string
	R    io.Reader
}

// Result counts what was sent and how intake answered. Skipped counts a
// log's lines that hold no event.
type Result struct{ Sent, Stored, Duplicates, Skipped int }

// Run sends every event of every input in order, and stops at the first
// event intake refuses.
func Run(ctx context.Context, o Options, inputs []Input) (Result, error) {
	o = o.withDefaults()
	var res Result
	for _, in := range inputs {
		events, skipped, err := read(in)
		if err != nil {
			return res, fmt.Errorf("%s: %w", in.Name, err)
		}
		res.Skipped += skipped
		for _, ev := range events {
			res.Sent++
			dup, err := o.send(ctx, ev.body)
			if err != nil {
				return res, fmt.Errorf("%s:%d: %w", in.Name, ev.line, err)
			}
			if dup {
				res.Duplicates++
			} else {
				res.Stored++
			}
		}
	}
	return res, nil
}

type event struct {
	line int
	body []byte
}

// read returns an input's events by its name: a .ndjson file or standard
// input holds one per line, a .log file one per line that has one, and any
// other file is one event. It also counts a log's other lines.
func read(in Input) ([]event, int, error) {
	log := strings.HasSuffix(in.Name, ".log")
	if in.Name != "-" && !log && !strings.HasSuffix(in.Name, ".ndjson") {
		b, err := io.ReadAll(in.R)
		return []event{{1, b}}, 0, err
	}
	var out []event
	skipped := 0
	sc := bufio.NewScanner(in.R)
	sc.Buffer(make([]byte, 0, 64*1024), 16<<20)
	for n := 1; sc.Scan(); n++ {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		if log {
			body, err := logged(line)
			if err != nil {
				return nil, 0, fmt.Errorf("line %d: %w", n, err)
			}
			if body == nil {
				skipped++
				continue
			}
			line = body
		}
		out = append(out, event{n, bytes.Clone(line)})
	}
	if err := sc.Err(); err != nil {
		return nil, 0, err
	}
	if log && len(out) == 0 {
		return nil, 0, errors.New("no line holds an event")
	}
	return out, skipped, nil
}

// logged returns the event that ends a log line, as OpenLineage's console
// transport writes it after the logger's own prefix, or nil when the line
// holds none. A line with part of an event is an error.
func logged(line []byte) ([]byte, error) {
	if !bytes.Contains(line, []byte(`"eventTime"`)) {
		return nil, nil
	}
	for at := 0; ; at++ {
		i := bytes.IndexByte(line[at:], '{')
		if i < 0 {
			return nil, errors.New("an event is cut short")
		}
		at += i
		var e struct {
			EventTime string `json:"eventTime"`
		}
		if json.Unmarshal(line[at:], &e) == nil && e.EventTime != "" {
			return line[at:], nil
		}
	}
}

func (o Options) withDefaults() Options {
	if o.Client == nil {
		o.Client = &http.Client{Timeout: time.Minute}
	}
	if o.MaxWait == 0 {
		o.MaxWait = 30 * time.Second
	}
	if o.Attempts == 0 {
		o.Attempts = 5
	}
	return o
}

// send posts one event, waiting out 429 and 503 as intake asks. It
// reports whether intake had already recorded the event.
func (o Options) send(ctx context.Context, body []byte) (bool, error) {
	for attempt := 1; ; attempt++ {
		tok, err := os.ReadFile(o.TokenFile)
		if err != nil {
			return false, err
		}
		t := strings.TrimSpace(string(tok))
		if t == "" {
			return false, fmt.Errorf("%s is empty", o.TokenFile)
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(o.Target, "/")+"/api/v1/lineage", bytes.NewReader(body))
		if err != nil {
			return false, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+t)
		res, err := o.Client.Do(req)
		if err != nil {
			return false, err
		}
		b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<16))
		_ = res.Body.Close()
		var answer struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		}
		_ = json.Unmarshal(b, &answer)
		switch {
		case res.StatusCode == http.StatusOK && answer.Status == "stored":
			return false, nil
		case res.StatusCode == http.StatusOK && answer.Status == "duplicate":
			return true, nil
		case res.StatusCode == http.StatusOK:
			return false, fmt.Errorf("200 with no stored or duplicate status: %s", strings.TrimSpace(string(b)))
		case (res.StatusCode == http.StatusTooManyRequests || res.StatusCode == http.StatusServiceUnavailable) && attempt < o.Attempts:
			wait := time.Second
			if s, err := strconv.Atoi(res.Header.Get("Retry-After")); err == nil && s >= 0 {
				wait = time.Duration(s) * time.Second
			}
			select {
			case <-ctx.Done():
				return false, ctx.Err()
			case <-time.After(min(wait, o.MaxWait)):
			}
			continue
		}
		msg := answer.Error
		if msg == "" {
			msg = strings.TrimSpace(string(b))
		}
		return false, errors.New(strconv.Itoa(res.StatusCode) + " " + msg)
	}
}
