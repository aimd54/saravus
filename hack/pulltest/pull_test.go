// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package pulltest runs pull.sh with a docker that gives the answers of a
// registry.
package pulltest

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const image = "registry.internal/tool:1@sha256:4290000000000000000000000000000000000000000000000000000000005035"

// docker refuses the first REFUSALS pulls with SAYS, and has an image once it
// is pulled.
const docker = `#!/usr/bin/env bash
case "$1 $2" in
"image inspect") [[ "$3" == "$IMAGE" && -e "$STATE/here" ]] ;;
"pull --quiet")
  [[ "$3" == "$IMAGE" ]] || { echo "asked for $3"; exit 1; }
  echo pull >>"$STATE/pulls"
  if (($(wc -l <"$STATE/pulls") <= REFUSALS)); then echo "$SAYS" >&2; exit 1; fi
  touch "$STATE/here"; echo "$3" ;;
*) echo "unexpected: $*" >&2; exit 1 ;;
esac
`

func TestPull(t *testing.T) {
	const daemon = "Error response from daemon: "
	for _, c := range []struct {
		name, refusals, says string
		here, ok             bool
		pulls                int
	}{
		{name: "present", here: true, ok: true, pulls: 0},
		{name: "answered", refusals: "0", ok: true, pulls: 1},
		{name: "limited, then answered", refusals: "2", says: daemon + "toomanyrequests: slow down", ok: true, pulls: 3},
		{name: "failing, then answered", refusals: "1", says: daemon + "received unexpected HTTP status: 503 Service Unavailable", ok: true, pulls: 2},
		{name: "failing, with the containerd store", refusals: "1", says: daemon + "unknown: failed to resolve reference \"" + image + "\": unexpected status from HEAD request to https://registry.internal/v2/tool/manifests/1: 502 Bad Gateway", ok: true, pulls: 2},
		{name: "unreachable", refusals: "1", says: daemon + "Get \"https://registry.internal/v2/\": dial tcp: connect: connection refused", ok: true, pulls: 2},
		{name: "limited for good", refusals: "99", says: daemon + "toomanyrequests: slow down", pulls: 4},
		{name: "missing", refusals: "99", says: daemon + "manifest for " + image + " not found: manifest unknown: manifest unknown", pulls: 1},
		{name: "denied", refusals: "99", says: daemon + "pull access denied for tool, repository does not exist or may require 'docker login'", pulls: 1},
		{name: "wrong digest", refusals: "99", says: "manifest verification failed for digest sha256:4290", pulls: 1},
		{name: "wrong digest, with the containerd store", refusals: "99", says: "failed commit on ref \"manifest-sha256:4290\": commit failed: unexpected commit digest sha256:5030, expected sha256:4290: failed precondition", pulls: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "docker"), []byte(docker), 0o755); err != nil { //nolint:gosec // it is run
				t.Fatal(err)
			}
			if c.here {
				if err := os.WriteFile(filepath.Join(dir, "here"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("../pull.sh", image)
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "PULL_WAITS=0 0 0",
				"STATE="+dir, "IMAGE="+image, "REFUSALS="+c.refusals, "SAYS="+c.says)
			out, err := cmd.CombinedOutput()
			if (err == nil) != c.ok {
				t.Errorf("pull.sh: %v, want success %t:\n%s", err, c.ok, out)
			}
			pulls, _ := os.ReadFile(filepath.Join(dir, "pulls"))
			if got := strings.Count(string(pulls), "\n"); got != c.pulls {
				t.Errorf("%d pulls, want %d:\n%s", got, c.pulls, out)
			}
			if _, err := os.Stat(filepath.Join(dir, "here")); (err == nil) != c.ok {
				t.Errorf("the image is here: %t, want %t", err == nil, c.ok)
			}
		})
	}
}
