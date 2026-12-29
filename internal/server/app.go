// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package server

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/aimd54/saravus/internal/session"
)

// app serves the interface's files, and its index.html for every other
// path, so deep links such as /journey/<id> load the interface. The files
// hold nothing recorded and are open; index.html sends a browser without a
// session to log in.
func (s *server) app(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if name != "" && name != "index.html" {
		if st, err := fs.Stat(s.ui, name); err == nil && !st.IsDir() {
			if strings.HasPrefix(name, "assets/") {
				// Vite puts a content hash in every asset's name.
				w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
			}
			http.ServeFileFS(w, r, s.ui, name) //nolint:gosec // G703: name is cleaned from a rooted path, and an fs.FS refuses any name outside its root
			return
		}
	}
	if _, err := s.viewer(r.Context()); errors.Is(err, session.ErrNone) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Location", session.LoginPath(r.URL.RequestURI()))
		w.WriteHeader(http.StatusFound)
		return
	} else if err != nil {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Retry-After", "5")
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprintln(w, "The identity provider cannot be reached. Try again in a moment.")
		return
	}
	index, err := fs.ReadFile(s.ui, "index.html")
	if err != nil {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		fmt.Fprintln(w, "The interface is not built into this binary: run make web, then make build.")
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	if s.login != nil {
		// Kept whole for the Back button, the page would show one person's
		// view to the next.
		w.Header().Set("Cache-Control", "no-store")
	}
	_, _ = w.Write(index)
}
