// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package demo

import (
	"fmt"
	"time"

	"github.com/aimd54/saravus/internal/journey"
)

// runHistory is 90 daily runs, newest first, the newest in state last.
func runHistory(id string, last journey.State, newest time.Time) []journey.HistoryRun {
	runs := make([]journey.HistoryRun, 0, 90)
	for i := range 90 {
		d := newest.AddDate(0, 0, -i)
		start := time.Date(d.Year(), d.Month(), d.Day(), 2, 0, 0, 0, time.UTC)
		end := start.Add(time.Duration(360+(i*37)%120) * time.Second)
		state, reason := journey.StateOK, ""
		switch {
		case i == 0:
			state = last
		case i%23 == 11:
			state, reason = journey.StateFailed, "ExecutorLostFailure: executor 2 exited, OOMKilled (exit code 137)"
		case i%17 == 5:
			state, end = journey.StateLate, end.Add(24*time.Minute)
		}
		if state == journey.StateFailed && reason == "" {
			reason = "ExecutorLostFailure: executor 4 exited, OOMKilled (exit code 137)"
		}
		var rows *int64
		if state != journey.StateFailed {
			n := int64(48000 + (i*131)%900)
			rows = &n
		}
		runs = append(runs, journey.HistoryRun{
			ID: fmt.Sprintf("%s-%s", id, start.Format("20060102")), Start: start, End: end,
			State: state, Rows: rows, Reason: reason,
		})
	}
	return runs
}
