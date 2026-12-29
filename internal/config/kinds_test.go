// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package config_test

import (
	"strings"
	"testing"

	"github.com/aimd54/saravus/internal/config"
)

func TestKindsOfDatasets(t *testing.T) {
	kinds, err := config.CompileKinds([]config.DatasetKind{
		{Match: `amqp://[^/]+/audit\..*`, Kind: "table", Label: "AUDIT LOG"},
		{Match: `amqp://.*`, Kind: "topic", Label: "RabbitMQ queue"},
		{Match: `pubsub/topic:.*|pulsar://.*`, Kind: "topic"},
	})
	if err != nil {
		t.Fatal(err)
	}
	type said struct {
		topic bool
		label string
		ok    bool
	}
	for dataset, want := range map[string]said{
		"amqp://rabbitmq.internal:5672/orders":     {true, "RabbitMQ queue", true},
		"amqp://rabbitmq.internal:5672/audit.year": {false, "AUDIT LOG", true},
		"pubsub/topic:shop:orders":                 {true, "", true},
		"pulsar://pulsar.internal:6650/orders":     {true, "", true},
		// Each side of the bar covers the whole name, or nothing.
		"x/pubsub/topic:shop:orders":  {},
		"kafka://kafka.internal/amqp": {},
		"x/amqp://rabbitmq/orders":    {},
	} {
		var got said
		got.topic, got.label, got.ok = kinds.Of(dataset)
		if got != want {
			t.Errorf("%s: %+v, want %+v", dataset, got, want)
		}
	}
	if _, _, ok := (config.Kinds{}).Of("kafka://kafka.internal/orders"); ok {
		t.Error("no kinds cover a dataset")
	}
}

func TestKindsThatAreRefused(t *testing.T) {
	const at = "datasets:\n  kinds:\n    - "
	for _, tc := range []struct{ entry, want string }{
		{`{kind: topic}`, "datasets.kinds[0]: a match is required"},
		{`{match: 'a/.*'}`, `datasets.kinds[0]: kind "" is not topic or table`},
		{`{match: 'a/.*', kind: queue}`, `kind "queue" is not topic or table`},
		{`{match: 'a/(', kind: topic}`, "missing closing"},
		{`{match: 'a)|(?:b', kind: topic}`, "unexpected )"},
		{`{match: 'a/.*', kind: topic, label: ' QUEUE'}`, "a letter or digit at both ends"},
		{`{match: 'a/.*', kind: topic, label: "A\nB"}`, "label"},
		{`{match: 'a/.*', kind: topic, label: "A\u202EB"}`, "label"},
		{`{match: 'a/.*', kind: topic, label: '<b>QUEUE</b>'}`, "label"},
		{`{match: 'a/.*', kind: topic, label: ` + strings.Repeat("É", 25) + `}`, "at most 24"},
		{`{match: 'a/.*', kind: topic, name: x}`, "field name not found"},
	} {
		if _, err := config.Parse([]byte(at + tc.entry + "\n")); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", tc.entry, err, tc.want)
		}
	}
	for _, label := range []string{"Q", "RABBITMQ QUEUE", "Pub/Sub topic", "FILE D'ATTENTE", strings.Repeat("É", 24)} {
		if _, err := config.CompileKinds([]config.DatasetKind{{Match: "a/.*", Kind: "topic", Label: label}}); err != nil {
			t.Errorf("label %q: %v", label, err)
		}
	}
}
