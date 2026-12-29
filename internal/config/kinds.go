// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package config

import (
	"errors"
	"fmt"
	"regexp"
	"unicode/utf8"
)

// DatasetKind says that every dataset whose namespace/name, after aliases,
// it matches whole is a topic or a table, and what its card calls it.
type DatasetKind struct {
	Match string `yaml:"match"`
	Kind  string `yaml:"kind"`
	// Label is empty for the words the card has without it.
	Label string `yaml:"label"`
}

type kindRule struct {
	re    *regexp.Regexp
	topic bool
	label string
}

// Kinds are the compiled dataset kinds. The zero value covers nothing.
type Kinds struct{ rules []kindRule }

// maxLabel is the longest label of a kind, in characters.
const maxLabel = 24

// kindLabel is letters and digits, with spaces and a few signs between them.
var kindLabel = regexp.MustCompile(`^[\p{L}\p{N}](?:[\p{L}\p{N} ._/'-]*[\p{L}\p{N}])?$`)

// CompileKinds checks and compiles the dataset kinds.
func CompileKinds(kinds []DatasetKind) (Kinds, error) {
	var out Kinds
	var errs []error
	for i, k := range kinds {
		r, err := compileKind(k)
		if err != nil {
			errs = append(errs, fmt.Errorf("datasets.kinds[%d]: %w", i, err))
			continue
		}
		out.rules = append(out.rules, r)
	}
	return out, errors.Join(errs...)
}

func compileKind(k DatasetKind) (kindRule, error) {
	r := kindRule{topic: k.Kind == "topic", label: k.Label}
	switch {
	case k.Match == "":
		return r, errors.New("a match is required")
	case !r.topic && k.Kind != "table":
		return r, fmt.Errorf("kind %q is not topic or table", k.Kind)
	case k.Label != "" && (utf8.RuneCountInString(k.Label) > maxLabel || !kindLabel.MatchString(k.Label)):
		return r, fmt.Errorf("label %q: at most %d letters, digits, spaces and . _ / ' -, with a letter or digit at both ends", k.Label, maxLabel)
	}
	// Alone first: a parenthesis that closes the group around it would leave
	// a part of the pattern without its anchor.
	if _, err := regexp.Compile(k.Match); err != nil {
		return r, err
	}
	var err error
	r.re, err = regexp.Compile(`^(?:` + k.Match + `)$`)
	return r, err
}

// Of gives what the first kind that covers a dataset's namespace/name says
// of it. It is not ok when none does.
func (k Kinds) Of(dataset string) (topic bool, label string, ok bool) {
	for _, r := range k.rules {
		if r.re.MatchString(dataset) {
			return r.topic, r.label, true
		}
	}
	return false, "", false
}
