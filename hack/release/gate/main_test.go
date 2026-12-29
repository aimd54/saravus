// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const sha = "0123456789012345678901234567890123456789"

type fake struct {
	private, status string
	runs            []checkRun
	// failing is the end of the path answered with status 500, and with the
	// same body as otherwise.
	failing string
}

func run(id int64, name, status, conclusion string) checkRun {
	r := checkRun{ID: id, Name: name, Status: status, Conclusion: conclusion}
	r.App.Slug = "github-actions"
	return r
}

// good is a repository whose commit may be released.
func good() fake {
	f := fake{private: `{"private": false}`, status: "ahead"}
	for i, name := range required {
		f.runs = append(f.runs, run(int64(i+1), name, "completed", "success"))
	}
	return f
}

// ask runs check against f, which gives its check runs two to a page.
func ask(t *testing.T, f fake, tag string) error {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /repos/o/r", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer token" {
			w.WriteHeader(http.StatusUnauthorized)
		}
		fmt.Fprint(w, f.private)
	})
	mux.HandleFunc("GET /repos/o/r/compare/"+sha+"...main", func(w http.ResponseWriter, _ *http.Request) { fmt.Fprintf(w, `{"status": %q}`, f.status) })
	mux.HandleFunc("GET /repos/o/r/commits/"+sha+"/check-runs", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("filter") != "all" {
			t.Errorf("asked for %s", r.URL.RawQuery)
		}
		var page int
		_, _ = fmt.Sscan(r.URL.Query().Get("page"), &page)
		first := min(2*(page-1), len(f.runs))
		_ = json.NewEncoder(w).Encode(map[string]any{"total_count": len(f.runs), "check_runs": f.runs[first:min(first+2, len(f.runs))]})
	})
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.failing != "" && strings.HasSuffix(r.URL.Path, f.failing) {
			w.WriteHeader(http.StatusInternalServerError)
		}
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(s.Close)
	return check(t.Context(), api{s.URL, "token"}, "o/r", tag, sha)
}

func TestCheck(t *testing.T) {
	last := required[len(required)-1]
	for name, c := range map[string]struct {
		tag  string
		with func(*fake)
		says string
	}{
		"all is well":                   {},
		"a candidate":                   {tag: "v0.1.0-rc.1"},
		"the commit is main's last":     {with: func(f *fake) { f.status = "identical" }},
		"a skipped run, then a passed":  {with: func(f *fake) { f.runs = append([]checkRun{run(0, "Test", "completed", "skipped")}, f.runs...) }},
		"a private repository":          {with: func(f *fake) { f.private = `{"private": true}` }, says: "not public"},
		"no word on it":                 {with: func(f *fake) { f.private = `{}` }, says: "not public"},
		"a branch":                      {with: func(f *fake) { f.status = "diverged" }, says: "not on main"},
		"ahead of main":                 {with: func(f *fake) { f.status = "behind" }, says: "not on main"},
		"no check":                      {with: func(f *fake) { f.runs = nil }, says: `"Lint" never ran`},
		"a check missing":               {with: func(f *fake) { f.runs = f.runs[:len(f.runs)-1] }, says: fmt.Sprintf("%q never ran", last)},
		"one skipped":                   {with: func(f *fake) { f.runs[2].Conclusion = "skipped" }, says: `"Test" ended in skipped`},
		"one neutral":                   {with: func(f *fake) { f.runs[2].Conclusion = "neutral" }, says: `"Test" ended in neutral`},
		"one cancelled":                 {with: func(f *fake) { f.runs[2].Conclusion = "cancelled" }, says: `"Test" ended in cancelled`},
		"one under way":                 {with: func(f *fake) { f.runs[2] = run(3, "Test", "in_progress", "") }, says: `"Test" is in_progress`},
		"passed, then failed":           {with: func(f *fake) { f.runs = append(f.runs, run(99, "Test", "completed", "failure")) }, says: `"Test" ended in failure`},
		"passed, then skipped":          {with: func(f *fake) { f.runs = append(f.runs, run(99, "Test", "completed", "skipped")) }, says: `"Test" ended in skipped`},
		"another app's check":           {with: func(f *fake) { f.runs[2].App.Slug = "other" }, says: `"Test" never ran`},
		"an error about the repository": {with: func(f *fake) { f.failing = "/repos/o/r" }, says: "500"},
		"an error about main":           {with: func(f *fake) { f.failing = "...main" }, says: "500"},
		"an error about the checks":     {with: func(f *fake) { f.failing = "/check-runs" }, says: "500"},
		"no version":                    {tag: "v1", says: "is not vX.Y.Z"},
		"a leading zero":                {tag: "v0.01.0", says: "is not vX.Y.Z"},
		"a shell in the tag":            {tag: "v0.1.0-$(id)", says: "is not vX.Y.Z"},
		"a line in the tag":             {tag: "v0.1.0\nx", says: "is not vX.Y.Z"},
	} {
		t.Run(name, func(t *testing.T) {
			f := good()
			if c.with != nil {
				c.with(&f)
			}
			tag := c.tag
			if tag == "" {
				tag = "v0.1.0"
			}
			err := ask(t, f, tag)
			switch {
			case c.says == "" && err != nil:
				t.Errorf("refused: %v", err)
			case c.says != "" && (err == nil || !strings.Contains(err.Error(), c.says)):
				t.Errorf("got %v, want %q", err, c.says)
			}
		})
	}
}

// The list holds every job of the workflows that check a commit.
func TestRequiredIsEveryJob(t *testing.T) {
	var jobs []string
	for _, file := range []string{"ci.yml", "docs.yml", "codeql.yml"} {
		b, err := os.ReadFile("../../../.github/workflows/" + file)
		if err != nil {
			t.Fatal(err)
		}
		var w struct {
			Jobs map[string]struct {
				Name     string
				Strategy struct {
					Matrix struct{ Include []map[string]string }
				}
			}
		}
		if err := yaml.Unmarshal(b, &w); err != nil {
			t.Fatal(err)
		}
		if len(w.Jobs) == 0 {
			t.Fatalf("%s has no job", file)
		}
		for _, j := range w.Jobs {
			if len(j.Strategy.Matrix.Include) == 0 {
				jobs = append(jobs, j.Name)
			}
			for _, m := range j.Strategy.Matrix.Include {
				jobs = append(jobs, strings.ReplaceAll(j.Name, "${{ matrix.language }}", m["language"]))
			}
		}
	}
	slices.Sort(jobs)
	want := slices.Sorted(slices.Values(required))
	if !slices.Equal(jobs, want) {
		t.Errorf("the workflows' jobs are\n%q\nand the list holds\n%q", jobs, want)
	}
}
