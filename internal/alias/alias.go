// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

// Package alias gives a dataset one name when engines call it by several.
package alias

import (
	"errors"
	"fmt"
	"regexp"

	"github.com/aimd54/saravus/internal/config"
	"github.com/aimd54/saravus/internal/lineage"
)

type rule struct {
	re              *regexp.Regexp
	namespace, name string
}

// Rules are the compiled aliases. The zero value renames nothing.
type Rules struct{ rules []rule }

// Compile compiles the configured aliases. Each must match a dataset's
// namespace/name whole.
func Compile(aliases []config.Alias) (Rules, error) {
	var r Rules
	var errs []error
	for i, a := range aliases {
		re, err := regexp.Compile(`^(?:` + a.Match + `)$`)
		if err != nil {
			errs = append(errs, fmt.Errorf("datasets.aliases[%d]: %w", i, err))
			continue
		}
		r.rules = append(r.rules, rule{re, a.Namespace, a.Name})
	}
	return r, errors.Join(errs...)
}

// Resolve returns the name the first matching rule gives d, or d when
// none matches. The result is not matched again.
func (r Rules) Resolve(d lineage.Ref) lineage.Ref {
	v := d.String()
	for _, a := range r.rules {
		if m := a.re.FindStringSubmatchIndex(v); m != nil {
			return lineage.Ref{
				Namespace: string(a.re.ExpandString(nil, a.namespace, v, m)),
				Name:      string(a.re.ExpandString(nil, a.name, v, m)),
			}
		}
	}
	return d
}
