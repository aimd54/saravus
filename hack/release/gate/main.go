// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Command gate stops the release of a commit unless the repository is public,
// the tag is a version, the commit is on main, and every check of the list
// passed on it. It runs from the tagged commit, so it catches mistakes and
// not somebody who may push a tag. It reads what GitHub Actions sets: GITHUB_REPOSITORY,
// GITHUB_REF_NAME, GITHUB_SHA, GITHUB_API_URL, and a token in GH_TOKEN.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"time"
)

// required are the checks that must have run and passed: every job of
// ci.yml, docs.yml and codeql.yml. A test compares the list with them.
var required = []string{
	"Detect changes", "Lint", "Test", "Store on Postgres", "Token providers", "Interface", "Interface end-to-end",
	"Image", "Chart", "Vulnerability scan", "CI gate",
	"Lint docs",
	"Analyze (go)", "Analyze (javascript-typescript)",
}

var version = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-rc\.[1-9][0-9]*)?$`)

type checkRun struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	App        struct {
		Slug string `json:"slug"`
	} `json:"app"`
}

// unpassed gives an error for each required check whose newest run did not
// end in success. A skipped one did not.
func unpassed(runs []checkRun) []error {
	newest := map[string]checkRun{}
	for _, r := range runs {
		if r.App.Slug == "github-actions" && r.ID > newest[r.Name].ID {
			newest[r.Name] = r
		}
	}
	var errs []error
	for _, name := range required {
		switch r, ok := newest[name]; {
		case !ok:
			errs = append(errs, fmt.Errorf("check %q never ran on this commit", name))
		case r.Status != "completed":
			errs = append(errs, fmt.Errorf("check %q is %s", name, r.Status))
		case r.Conclusion != "success":
			errs = append(errs, fmt.Errorf("check %q ended in %s", name, r.Conclusion))
		}
	}
	return errs
}

type api struct{ base, token string }

// get decodes the answer to a GET of path, below the API's address.
func (a api) get(ctx context.Context, path string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.base+path, nil) //nolint:gosec // G704: GitHub Actions gives the address
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+a.token)
	res, err := http.DefaultClient.Do(req) //nolint:gosec // G704: as above
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %s", path, res.Status)
	}
	return json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(into)
}

func check(ctx context.Context, a api, repo, tag, sha string) error {
	var errs []error
	if !version.MatchString(tag) {
		errs = append(errs, fmt.Errorf("the tag %q is not vX.Y.Z or vX.Y.Z-rc.N", tag))
	}
	// Private is a pointer, so that an answer without it is no yes.
	var r struct {
		Private *bool `json:"private"`
	}
	if err := a.get(ctx, "/repos/"+repo, &r); err != nil {
		return err
	}
	if r.Private == nil || *r.Private {
		errs = append(errs, errors.New("the repository is not public: its signatures would name it in a public log, and nobody could download the release"))
	}
	var c struct {
		Status string `json:"status"`
	}
	if err := a.get(ctx, "/repos/"+repo+"/compare/"+url.PathEscape(sha)+"...main", &c); err != nil {
		return err
	}
	if c.Status != "ahead" && c.Status != "identical" {
		errs = append(errs, fmt.Errorf("the commit is not on main, which is %q from it", c.Status))
	}
	var runs []checkRun
	for page := 1; ; page++ {
		var p struct {
			Total int        `json:"total_count"`
			Runs  []checkRun `json:"check_runs"`
		}
		if err := a.get(ctx, fmt.Sprintf("/repos/%s/commits/%s/check-runs?filter=all&per_page=100&page=%d", repo, url.PathEscape(sha), page), &p); err != nil {
			return err
		}
		runs = append(runs, p.Runs...)
		if len(p.Runs) == 0 || len(runs) >= p.Total {
			break
		}
	}
	return errors.Join(append(errs, unpassed(runs)...)...)
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	a := api{os.Getenv("GITHUB_API_URL"), os.Getenv("GH_TOKEN")}
	if err := check(ctx, a, os.Getenv("GITHUB_REPOSITORY"), os.Getenv("GITHUB_REF_NAME"), os.Getenv("GITHUB_SHA")); err != nil {
		fmt.Fprintf(os.Stderr, "no release:\n%v\n", err)
		os.Exit(1)
	}
	fmt.Println("the commit may be released")
}
