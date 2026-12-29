// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package lineage

import (
	"encoding/json"
	"regexp"
	"strings"
)

// exception reads what Spark says of a failure in the spark.exception run
// facet, which the SDK has no type for: the lines of its stack trace before
// the first frame.
func exception(raw rawFacets, dropped *[]string) string {
	msg, ok := raw["spark.exception"]
	if !ok {
		return ""
	}
	var f struct {
		StackTrace string `json:"stackTrace"`
	}
	if err := json.Unmarshal(msg, &f); err != nil {
		*dropped = append(*dropped, "run.spark.exception")
		return ""
	}
	said, _, _ := strings.Cut(f.StackTrace, "\n\tat ")
	return strings.TrimSpace(said)
}

// The messages that quote a command: Airflow's for spark-submit and for
// spark-sql, and Python's for any other. Each command ends at the last mark of
// its end on the line that has the first, since an argument can hold one too.
// One without an end, as in a message cut short, goes on to the end.
var (
	submitted = regexp.MustCompile(`Cannot execute: (\S+)\s(?s:.*?).*(\. Error code is: )`)
	unended   = regexp.MustCompile(`(?s)Cannot execute: (\S*spark\S*)\s+[^(\s].*`)
	queried   = regexp.MustCompile(`Cannot execute '(?s:.*?).*('\)\. Process exit code: )`)
	called    = regexp.MustCompile(`Command '(?s:.*?).*' (returned non-zero exit status|died with|timed out after) `)
)

// leftOut stands for the arguments of a command.
const leftOut = "(arguments left out)"

// WithoutArguments leaves the arguments of a command out of an error message:
// they can hold what only the command's owner should read.
func WithoutArguments(message string) string {
	message = submitted.ReplaceAllString(message, "Cannot execute: $1 "+leftOut+"$2")
	message = unended.ReplaceAllString(message, "Cannot execute: $1 "+leftOut)
	message = queried.ReplaceAllString(message, "Cannot execute a query (left out). Process exit code: ")
	return called.ReplaceAllString(message, "Command (left out) $1 ")
}
