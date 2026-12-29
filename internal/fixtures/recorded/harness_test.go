// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package recorded_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/aimd54/saravus/internal/fixtures/recorded"
)

const harness = "../../../hack/characterize"

// notPins are the variables compose.yaml reads that are not pins.
var notPins = map[string]bool{"HOST_UID": true, "HOST_GID": true, "CHAR_START": true}

func TestHarnessReadsEveryPinFromPinsEnv(t *testing.T) {
	f, err := os.Open(filepath.Join(harness, "pins.env"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	pins, err := recorded.ReadPins(f)
	if err != nil {
		t.Fatal(err)
	}

	compose, err := os.ReadFile(filepath.Join(harness, "compose.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	images := regexp.MustCompile(`(?m)^\s*image:\s*(\S+)\s*$`).FindAllStringSubmatch(string(compose), -1)
	if len(images) < 3 {
		t.Fatalf("compose.yaml names %d images; the check found nothing to check", len(images))
	}
	pinRef := regexp.MustCompile(`^\$\{([A-Z][A-Z0-9_]*)\}$`)
	for _, m := range images {
		ref := pinRef.FindStringSubmatch(strings.Trim(m[1], `"`))
		if ref == nil || pins[ref[1]] == "" {
			t.Errorf("compose.yaml: image %s is not a pin from pins.env", m[1])
		}
	}
	for _, m := range regexp.MustCompile(`\$\{([A-Z][A-Z0-9_]*)`).FindAllStringSubmatch(string(compose), -1) {
		if _, ok := pins[m[1]]; !ok && !notPins[m[1]] {
			t.Errorf("compose.yaml reads ${%s}, which pins.env does not set", m[1])
		}
	}

	dockerfiles, err := filepath.Glob(filepath.Join(harness, "images", "*", "Dockerfile"))
	if err != nil || len(dockerfiles) == 0 {
		t.Fatalf("no Dockerfile found under images/ (%v)", err)
	}
	from := regexp.MustCompile(`(?m)^FROM\s+(\S+)(?:\s+AS\s+(\S+))?`)
	for _, path := range dockerfiles {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		stages := map[string]bool{"scratch": true}
		for _, m := range from.FindAllStringSubmatch(string(b), -1) {
			ref := pinRef.FindStringSubmatch(m[1])
			switch {
			case stages[m[1]]:
			case ref != nil && pins[ref[1]] != "":
			default:
				t.Errorf("%s: FROM %s is neither a pin nor an earlier stage", path, m[1])
			}
			if m[2] != "" {
				stages[m[2]] = true
			}
		}
	}
}
