// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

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

// Result counts what was sent and how intake answered.
type Result struct{ Sent, Stored, Duplicates int }

// Run sends every event of every input in order, and stops at the first
// event intake refuses.
func Run(ctx context.Context, o Options, inputs []Input) (Result, error) {
	o = o.withDefaults()
	var res Result
	for _, in := range inputs {
		events, err := read(in)
		if err != nil {
			return res, fmt.Errorf("%s: %w", in.Name, err)
		}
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

func read(in Input) ([]event, error) {
	if in.Name != "-" && !strings.HasSuffix(in.Name, ".ndjson") {
		b, err := io.ReadAll(in.R)
		return []event{{1, b}}, err
	}
	var out []event
	sc := bufio.NewScanner(in.R)
	sc.Buffer(make([]byte, 0, 64*1024), 16<<20)
	for n := 1; sc.Scan(); n++ {
		if line := bytes.TrimSpace(sc.Bytes()); len(line) > 0 {
			out = append(out, event{n, bytes.Clone(line)})
		}
	}
	return out, sc.Err()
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
