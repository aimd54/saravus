// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package lineage_test

import (
	"os"
	"strings"
	"testing"

	"github.com/aimd54/saravus/internal/lineage"
)

func recordedEvent(t *testing.T, name string) lineage.Event {
	t.Helper()
	body, err := os.ReadFile("../fixtures/recorded/http/" + name)
	if err != nil {
		t.Fatal(err)
	}
	e, err := lineage.Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestParseReadsSparksException(t *testing.T) {
	want := "org.apache.spark.SparkRuntimeException: [USER_RAISED_EXCEPTION] deliberate failure SQLSTATE: P0001"
	if got := recordedEvent(t, "0064-spark.json").Exception; got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestACommandsArgumentsAreLeftOut(t *testing.T) {
	said := lineage.WithoutArguments(recordedEvent(t, "0067-airflow.json").RunFacets.ErrorMessageRunFacet.Message)
	if !strings.HasPrefix(said, "Cannot execute: spark-submit (arguments left out). Error code is: 1.\n") || strings.Contains(said, "--conf") || !strings.Contains(said, "SparkContext") {
		t.Errorf("Airflow's message: %.300q", said)
	}
	for message, want := range map[string]string{
		"Cannot execute: /opt/spark/bin/spark-submit --conf spark.key=k3y\n--name 'a. b' app.py": "Cannot execute: /opt/spark/bin/spark-submit (arguments left out)",
		// One quoted in the log of another, and one after it that was cut short.
		"Cannot execute: spark-submit a.py. Error code is: 1.\nX: Cannot execute: spark-submit --conf k=k3y b.py. Error code is: 2.\nX: Cannot execute: spark-submit --conf k=k3y": "Cannot execute: spark-submit (arguments left out). Error code is: 1.\nX: Cannot execute: spark-submit (arguments left out). Error code is: 2.\nX: Cannot execute: spark-submit (arguments left out)",
		// An argument that holds the mark of the end.
		"Cannot execute: spark-submit --name 'x. Error code is: 3.' --conf k=k3y a.py. Error code is: 1.":   "Cannot execute: spark-submit (arguments left out). Error code is: 1.",
		"Command 'a --m \"x' timed out after y\" --k k3y' returned non-zero exit status 2.":                 "Command (left out) returned non-zero exit status 2.",
		"Cannot execute: spark-submit a.py. Error code is: 0. Kubernetes spark exit code is: 1":             "Cannot execute: spark-submit (arguments left out). Error code is: 0. Kubernetes spark exit code is: 1",
		"Cannot execute 'select\n1' on yarn (additional parameters: '--conf k=k3y'). Process exit code: 1.": "Cannot execute a query (left out). Process exit code: 1.",
		// Errors that quote no command.
		"Cannot execute: statement is not valid\nValueError: y":                    "Cannot execute: statement is not valid\nValueError: y",
		"Command 'VACUUM' cannot run\nX: disk full\ndb timed out after 30 seconds": "Command 'VACUUM' cannot run\nX: disk full\ndb timed out after 30 seconds",
		"Command '['load', '--key', 'k3y']' returned non-zero exit status 2.":      "Command (left out) returned non-zero exit status 2.",
		"Command 'load --key k3y' timed out after 5 seconds":                       "Command (left out) timed out after 5 seconds",
		"Command 'x' is not known\nValueError: y":                                  "Command 'x' is not known\nValueError: y",
		"Division by zero": "Division by zero", "": "",
	} {
		if got := lineage.WithoutArguments(message); got != want {
			t.Errorf("got  %q\nwant %q", got, want)
		}
	}
}
