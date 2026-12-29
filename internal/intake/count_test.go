// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package intake_test

import (
	"bytes"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/aimd54/saravus/internal/intake"
)

type counts struct {
	mu  sync.Mutex
	all []intake.Result
}

func (c *counts) add(r intake.Result) { c.mu.Lock(); c.all = append(c.all, r); c.mu.Unlock() }

// taken gives what was counted since the last call.
func (c *counts) taken() []intake.Result {
	c.mu.Lock()
	defer c.mu.Unlock()
	all := c.all
	c.all = nil
	return all
}

// Every refusal intake can give has a reason of its own, in words a label
// can hold.
func TestEveryRefusalIsCountedByItsReason(t *testing.T) {
	listed := intake.Results()
	for _, msg := range intake.Reasons {
		r, ok := intake.ResultOf[msg]
		if !ok || r.Reason == "other" || r.Outcome != intake.Refused && r.Outcome != intake.Failed || !slices.Contains(listed, r) {
			t.Errorf("%q counts as %+v", msg, r)
		}
		if strings.Trim(r.Reason, "abcdefghijklmnopqrstuvwxyz_") != "" {
			t.Errorf("%q is not a plain word", r.Reason)
		}
	}
	if len(intake.ResultOf) != len(intake.Reasons) {
		t.Errorf("%d refusals are counted, of %d", len(intake.ResultOf), len(intake.Reasons))
	}
}

// Words intake does not know never become a label.
func TestAnUnknownRefusalIsCountedWithoutItsWords(t *testing.T) {
	for status, want := range map[int]intake.Result{400: {Outcome: "refused", Reason: "other"}, 403: {Outcome: "refused", Reason: "other"},
		500: {Outcome: "failed", Reason: "other"}, 503: {Outcome: "failed", Reason: "other"}} {
		if got := intake.ResultFor(status, "the job team-sales.revenue"); got != want || !slices.Contains(intake.Results(), got) {
			t.Errorf("%d counts as %+v, want %+v", status, got, want)
		}
	}
}

func TestEachAnswerIsCountedOnce(t *testing.T) {
	var c counts
	r := newRig(t, func(o *intake.Options) { o.Count = c.add; o.MaxBytes = 20_000 })
	flink, sales := body(t, "0001-flink"), r.token(t, "team-sales")
	post := func(token string, b []byte) func() (int, bool) {
		return func() (int, bool) {
			req, err := http.NewRequest(http.MethodPost, r.url+"/api/v1/lineage", bytes.NewReader(b))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Content-Type", "application/json")
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = res.Body.Close()
			return res.StatusCode, res.Close
		}
	}
	for _, step := range []struct {
		what   string
		do     func() (int, bool)
		status int
		closed bool
		want   intake.Result
	}{
		{"a new event", post(r.token(t, "team-ingest"), flink), 200, false, intake.Result{Outcome: "stored"}},
		{"the same again", post(r.token(t, "team-ingest"), flink), 200, false, intake.Result{Outcome: "duplicate"}},
		{"another team's", post(sales, body(t, "0002-flink")), 403, false, intake.Result{Outcome: "refused", Reason: "job_claimed"}},
		{"no token", post("", flink), 401, false, intake.Result{Outcome: "refused", Reason: "no_token"}},
		{"a bad token", post("x", flink), 401, false, intake.Result{Outcome: "refused", Reason: "bad_token"}},
		{"no event", post(sales, []byte(`{"team-sales": 1}`)), 400, false, intake.Result{Outcome: "refused", Reason: "schema"}},
		// The server closes the connection rather than read the rest.
		{"too large", post(sales, bytes.Repeat([]byte(" "), 20_001)), 413, true, intake.Result{Outcome: "refused", Reason: "size"}},
	} {
		status, closed := step.do()
		if got := c.taken(); status != step.status || closed != step.closed || !slices.Equal(got, []intake.Result{step.want}) {
			t.Errorf("%s: %d, connection closed %v, counted %+v; want %d, %v, %+v", step.what, status, closed, got, step.status, step.closed, step.want)
		}
	}
	if res, err := http.Get(r.url + "/healthz"); err != nil {
		t.Fatal(err)
	} else {
		_ = res.Body.Close()
	}
	if got := c.taken(); len(got) != 0 {
		t.Errorf("a probe counted %+v", got)
	}
}
