// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package lineage_test

import (
	"os/exec"
	"strings"
	"testing"
)

// The SDK's event package pulls in its transports and through them Google
// Cloud's client libraries; the binary links only its facets.
func TestBinaryLeavesOutTheSDKTransports(t *testing.T) {
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(gobin, "list", "-deps", "github.com/aimd54/saravus/cmd/saravus").Output()
	if err != nil {
		t.Fatal(err)
	}
	pkgs := strings.Fields(string(out))
	if !contains(pkgs, "github.com/OpenLineage/openlineage/client/go/pkg/facets") {
		t.Fatal("the binary does not link the SDK's facets; the check below would pass on nothing")
	}
	for _, p := range pkgs {
		for _, banned := range []string{
			"github.com/OpenLineage/openlineage/client/go/pkg/openlineage",
			"github.com/OpenLineage/openlineage/client/go/pkg/transport",
			"cloud.google.com/", "google.golang.org/grpc", "go.opentelemetry.io/",
		} {
			if strings.HasPrefix(p, banned) {
				t.Errorf("the binary links %s", p)
			}
		}
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
