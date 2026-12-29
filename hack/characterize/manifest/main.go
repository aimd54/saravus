// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Command manifest writes a recording's manifest.json, or searches a
// recording for values from the workstation that must not be published.
//
//	manifest write -dir D -pins F -platform P -date YYYY-MM-DD
//	manifest scrub -dir D -needle X [-needle Y ...]
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/aimd54/saravus/internal/fixtures/recorded"
)

type needles []string

func (n *needles) String() string     { return strings.Join(*n, ",") }
func (n *needles) Set(v string) error { *n = append(*n, v); return nil }

func main() {
	if len(os.Args) < 2 {
		fail("usage: manifest write|scrub [flags]")
	}
	fl := flag.NewFlagSet(os.Args[1], flag.ExitOnError)
	dir := fl.String("dir", "", "the recording's directory")
	pinsFile := fl.String("pins", "", "pins.env (write)")
	platform := fl.String("platform", "", "platform and tool versions (write)")
	date := fl.String("date", "", "recording date, YYYY-MM-DD (write)")
	wantEvents := fl.Bool("events", true, "require a complete recording of every engine's events (write)")
	var search needles
	fl.Var(&search, "needle", "a value to search for (scrub); repeat")
	_ = fl.Parse(os.Args[2:])
	if *dir == "" {
		fail("-dir is required")
	}
	fsys := os.DirFS(*dir)

	switch os.Args[1] {
	case "write":
		f, err := os.Open(*pinsFile) //nolint:gosec // G703: the path is the caller's own argument
		if err != nil {
			fail(err.Error())
		}
		pins, err := recorded.ReadPins(f)
		_ = f.Close()
		if err != nil {
			fail(err.Error())
		}
		var events []recorded.Event
		if *wantEvents {
			if events, err = recorded.Events(fsys); err != nil {
				fail(err.Error())
			}
			if errs := recorded.Complete(events); len(errs) > 0 {
				for _, e := range errs {
					fmt.Fprintln(os.Stderr, "incomplete:", e)
				}
				os.Exit(1)
			}
		}
		files, err := recorded.Hashes(fsys)
		if err != nil {
			fail(err.Error())
		}
		m := recorded.Manifest{Recorded: *date, Platform: *platform, Pins: pins, Files: files, OpenRuns: recorded.OpenRuns(events)}
		b, err := json.MarshalIndent(m, "", "  ")
		if err != nil {
			fail(err.Error())
		}
		if err := os.WriteFile(*dir+"/manifest.json", append(b, '\n'), 0o600); err != nil { //nolint:gosec // G703: the path is the caller's own argument
			fail(err.Error())
		}
		fmt.Printf("manifest: %d events, %d files, %d open runs\n", len(events), len(files), len(m.OpenRuns))
	case "scrub":
		leaks, searched, err := recorded.Leaks(fsys, search)
		if err != nil {
			fail(err.Error())
		}
		for _, l := range leaks {
			fmt.Fprintln(os.Stderr, "leak:", l)
		}
		if len(leaks) > 0 {
			os.Exit(1)
		}
		fmt.Printf("scrub: %d files searched for %d values, none found\n", searched, len(search))
	default:
		fail("unknown command " + os.Args[1])
	}
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "manifest:", msg)
	os.Exit(1)
}
