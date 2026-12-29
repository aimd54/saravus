// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package server

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	// sameView is how long after its last request a view can go on.
	sameView = 5 * time.Minute
	// longestHop is how many bytes of a hop's ID a line holds. A real one is
	// shorter; anything else is whatever the asker wrote.
	longestHop = 128
	// mostViews is how many views are kept at once. Past it, a request that
	// starts a view is logged and its view is not kept.
	mostViews = 10_000

	pageJourney = "journey"
	pageHistory = "history"
)

// viewKey is what two requests of the same view have in common, beside
// their result.
type viewKey struct {
	session   uint64
	hop, page string
}

type viewing struct {
	result string
	last   time.Time
	open   int // requests and streams under way
}

// audit counts the requests of people logged in into views.
type audit struct {
	now func() time.Time

	mu    sync.Mutex
	views map[viewKey]*viewing
	swept time.Time
}

func newAudit(now func() time.Time) *audit {
	return &audit{now: now, views: map[viewKey]*viewing{}, swept: now()}
}

// enter counts a request into its view and reports whether it starts one,
// as it does when the result is not the last one. leave ends the request.
func (a *audit) enter(k viewKey, result string) (starts bool, leave func()) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	over := func(v *viewing) bool { return v.open == 0 && now.Sub(v.last) > sameView }
	if now.Sub(a.swept) > sameView {
		a.swept = now
		for k, v := range a.views {
			if over(v) {
				delete(a.views, k)
			}
		}
	}
	v := a.views[k]
	if v == nil || over(v) || v.result != result {
		kept := v != nil || len(a.views) < mostViews
		v, starts = &viewing{result: result}, true
		if kept {
			a.views[k] = v
		}
	}
	v.last = now
	v.open++
	return starts, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		v.last = a.now()
		v.open--
	}
}

// saw records that the person asking was answered about a hop with status,
// writing a line when that starts a view, and returns what to call when
// the answer has ended. Only an answer that shows the hop, or says there
// is none, is a view.
func (s *server) saw(ctx context.Context, hop, page string, status int) (left func()) {
	var result string
	switch status {
	case http.StatusOK:
		result = "shown"
	case http.StatusNotFound:
		result = "not found"
	}
	if s.login == nil || result == "" {
		return func() {}
	}
	who, ok := s.login.Visitor(ctx)
	if !ok {
		return func() {}
	}
	// A copy, so that a view does not keep the whole URL in memory.
	hop = strings.Clone(hop[:min(len(hop), longestHop)])
	starts, left := s.audit.enter(viewKey{who.Session, hop, page}, result)
	if starts {
		s.log.Info("view", "subject", who.Subject, "username", who.Name, "hop", hop, "page", page, "result", result)
	}
	return left
}
