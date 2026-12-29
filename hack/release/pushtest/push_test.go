// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build release

// Package pushtest runs push.sh against a registry of its own, with what
// build.sh left in hack/release/.run.
package pushtest

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
)

func digest(b []byte) string {
	s := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(s[:])
}

type manifest struct {
	kind string
	body []byte
}

// registry keeps what is pushed in memory. A look at a tag of the
// repository in broken is answered with status and body.
type registry struct {
	mu             sync.Mutex
	blobs          map[string][]byte
	manifests      map[string]manifest
	uploads        int
	broken         string
	status         int
	body, tampered string
}

var paths = regexp.MustCompile(`^/v2/(.+)/(blobs|manifests)/(.+)$`)

func (r *registry) ServeHTTP(w http.ResponseWriter, q *http.Request) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if q.URL.Path == "/v2/" {
		return
	}
	m := paths.FindStringSubmatch(strings.TrimSuffix(q.URL.Path, "/"))
	if m == nil && strings.HasSuffix(q.URL.Path, "/blobs/uploads/") {
		m = []string{"", strings.TrimSuffix(strings.TrimPrefix(q.URL.Path, "/v2/"), "/blobs/uploads/"), "blobs", "uploads"}
	}
	if m == nil {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	repo, ref := m[1], m[3]
	read := q.Method == http.MethodGet || q.Method == http.MethodHead
	switch {
	case m[2] == "manifests" && read:
		tag := !strings.HasPrefix(ref, "sha256:")
		if tag && r.broken == repo {
			w.WriteHeader(r.status)
			fmt.Fprint(w, r.body)
			return
		}
		found, ok := r.manifests[repo+"@"+ref]
		if !ok {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"errors":[{"code":"MANIFEST_UNKNOWN","message":"manifest unknown"}]}`)
			return
		}
		if tag && r.tampered == repo {
			found.body = append(slices.Clone(found.body), '\n')
		}
		w.Header().Set("Content-Type", found.kind)
		w.Header().Set("Docker-Content-Digest", digest(found.body))
		w.Header().Set("Content-Length", fmt.Sprint(len(found.body)))
		_, _ = w.Write(found.body)
	case m[2] == "manifests":
		b, _ := io.ReadAll(q.Body)
		kept := manifest{q.Header.Get("Content-Type"), b}
		r.manifests[repo+"@"+ref], r.manifests[repo+"@"+digest(b)] = kept, kept
		r.uploads++
		w.Header().Set("Docker-Content-Digest", digest(b))
		w.WriteHeader(http.StatusCreated)
	case read:
		b, ok := r.blobs[ref]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Length", fmt.Sprint(len(b)))
		_, _ = w.Write(b)
	case q.Method == http.MethodPost:
		r.uploads++
		w.Header().Set("Location", fmt.Sprintf("/v2/%s/blobs/uploads/%d", repo, r.uploads))
		w.WriteHeader(http.StatusAccepted)
	default:
		b, _ := io.ReadAll(q.Body)
		r.blobs[q.URL.Path] = append(r.blobs[q.URL.Path], b...)
		w.Header().Set("Location", q.URL.Path)
		if q.Method == http.MethodPatch {
			w.Header().Set("Range", fmt.Sprintf("0-%d", len(r.blobs[q.URL.Path])-1))
			w.WriteHeader(http.StatusAccepted)
			return
		}
		whole := r.blobs[q.URL.Path]
		delete(r.blobs, q.URL.Path)
		if want := q.URL.Query().Get("digest"); digest(whole) != want {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		r.blobs[digest(whole)] = whole
		w.WriteHeader(http.StatusCreated)
	}
}

// notPulled stands for Docker on a machine that has none of the images yet:
// it says what docker run does of an image that it has to pull first.
const notPulled = `#!/usr/bin/env bash
image=""
for a in "$@"; do if [[ "$a" == *@sha256:* ]]; then image="$a"; break; fi; done
pulled="$PULLED/${image##*:}"
if [[ "$1" == pull ]]; then touch "$pulled"; exit 0; fi
if [[ "$1" == run && ! -e "$pulled" ]]; then
  touch "$pulled"
  printf 'Unable to find image locally\nDigest: sha256:%s\nStatus: Downloaded newer image\n' "${image##*:}" >&2
fi
exec "$DOCKER" "$@"
`

// freshDocker is the environment in which docker is notPulled.
func freshDocker(t *testing.T) []string {
	t.Helper()
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte(notPulled), 0o755); err != nil {
		t.Fatal(err)
	}
	return []string{"DOCKER=" + docker, "PULLED=" + t.TempDir(), "PATH=" + bin + ":" + os.Getenv("PATH")}
}

// push runs push.sh for the version that build.sh left.
func push(t *testing.T, r *registry) (version, out, errs string, err error) {
	t.Helper()
	charts, _ := filepath.Glob("../.run/files/saravus-[0-9]*.tgz")
	if len(charts) != 1 {
		t.Fatalf("build.sh left the charts %q", charts)
	}
	version = strings.TrimSuffix(strings.TrimPrefix(filepath.Base(charts[0]), "saravus-"), ".tgz")
	s := httptest.NewServer(r)
	t.Cleanup(s.Close)
	address := strings.TrimPrefix(s.URL, "http://")
	cmd := exec.Command("../push.sh", version, address+"/saravus", address+"/charts")
	cmd.Env = append(append(cmd.Environ(), "PLAIN_HTTP=1"), freshDocker(t)...)
	var o, e bytes.Buffer
	cmd.Stdout, cmd.Stderr = &o, &e
	err = cmd.Run()
	return version, o.String(), e.String(), err
}

func fresh() *registry {
	return &registry{blobs: map[string][]byte{}, manifests: map[string]manifest{}}
}

const unknownName = `{"errors":[{"code":"NAME_UNKNOWN","message":"repository name not known to registry"}]}`

// Only an answer that says the version is not there lets a push begin.
func TestLookup(t *testing.T) {
	for name, c := range map[string]struct {
		broken, body string
		status       int
		says         string
	}{
		"the registry is down":              {"saravus", "", 503, "cannot tell whether"},
		"no credentials":                    {"saravus", `{"errors":[{"code":"UNAUTHORIZED","message":"authentication required"}]}`, 401, "cannot tell whether"},
		"not allowed":                       {"saravus", `{"errors":[{"code":"DENIED","message":"denied"}]}`, 403, "cannot tell whether"},
		"the chart's registry is down":      {"charts/saravus", "", 503, "cannot tell whether"},
		"an error that says unknown inside": {"saravus", `{"errors":[{"code":"MANIFEST_UNKNOWN","message":"manifest unknown"}]}`, 500, "cannot tell whether"},
	} {
		t.Run(name, func(t *testing.T) {
			r := fresh()
			r.broken, r.status, r.body = c.broken, c.status, c.body
			_, out, errs, err := push(t, r)
			if err == nil || !strings.Contains(errs, c.says) {
				t.Errorf("err %v, says %q, want %q", err, errs, c.says)
			}
			if r.uploads != 0 {
				t.Errorf("it pushed: %d uploads; printed %q", r.uploads, out)
			}
		})
	}
	t.Run("a package that does not exist", func(t *testing.T) {
		r := fresh()
		r.broken, r.status, r.body = "saravus", 404, unknownName
		_, _, errs, _ := push(t, r)
		if r.uploads == 0 || !strings.Contains(errs, "does not exist yet") {
			t.Errorf("%d uploads, says %q", r.uploads, errs)
		}
	})
}

// What is pushed is printed by the digests of the files, and is there. A
// second push of the version is refused.
func TestPush(t *testing.T) {
	r := fresh()
	version, out, errs, err := push(t, r)
	if err != nil {
		t.Fatalf("%v: %s", err, errs)
	}
	got := map[string]string{}
	for line := range strings.Lines(out) {
		name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		got[name] = value
	}
	raw, err := exec.Command("tar", "-xOf", "../.run/image.tar", "index.json").Output()
	if err != nil {
		t.Fatal(err)
	}
	var layout struct{ Manifests []struct{ Digest string } }
	if err := json.Unmarshal(raw, &layout); err != nil || len(layout.Manifests) != 1 {
		t.Fatal(err, layout)
	}
	if got["image"] != layout.Manifests[0].Digest {
		t.Errorf("image %s, want that of image.tar, %s", got["image"], layout.Manifests[0].Digest)
	}
	if len(got) != 4 {
		t.Errorf("printed %q", out)
	}
	for name, repo := range map[string]string{"image": "saravus", "amd64": "saravus", "arm64": "saravus", "chart": "charts/saravus"} {
		if _, ok := r.manifests[repo+"@"+got[name]]; !ok {
			t.Errorf("%s=%s is not in the registry", name, got[name])
		}
	}
	uploads := r.uploads
	s := httptest.NewServer(r)
	defer s.Close()
	address := strings.TrimPrefix(s.URL, "http://")
	cmd := exec.Command("../push.sh", version, address+"/saravus", address+"/charts")
	cmd.Env = append(cmd.Environ(), "PLAIN_HTTP=1")
	again, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(again), "exists already") || r.uploads != uploads {
		t.Errorf("a second push: %v, %d uploads more, %s", err, r.uploads-uploads, again)
	}
}

// A tag that leads to something else than what was pushed is not signed.
func TestAnotherDigestUnderTheTag(t *testing.T) {
	for _, repo := range []string{"saravus", "charts/saravus"} {
		t.Run(repo, func(t *testing.T) {
			r := fresh()
			r.tampered = repo
			_, out, errs, err := push(t, r)
			if err == nil || !strings.Contains(errs, "want sha256:") {
				t.Errorf("err %v, says %q, printed %q", err, errs, out)
			}
		})
	}
}
