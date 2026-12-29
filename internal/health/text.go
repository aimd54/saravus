// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package health

import (
	"cmp"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/aimd54/saravus/internal/lineage"
)

// excerptRunes is the longest an excerpt gets.
const excerptRunes = 300

var namesError = regexp.MustCompile(`\w(Exception|Error): `)

// Excerpt is the line of an error message that says most: the first that
// names an exception or an error and does not only head a trace, else the
// first that is not blank. A failed spark-submit's message is its command line
// and its whole log.
func Excerpt(message string) string {
	message = lineage.WithoutArguments(message)
	var first, named string
	for line := range strings.Lines(message) {
		line = strings.TrimSpace(line)
		first = cmp.Or(first, line)
		if named == "" && namesError.MatchString(line) && !strings.HasSuffix(line, "(most recent call last):") {
			named = line
		}
	}
	out := []rune(cmp.Or(named, first))
	if len(out) > excerptRunes {
		return string(out[:excerptRunes-3]) + "..."
	}
	return string(out)
}

func count(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// tooShort says why runs or writes at even intervals give no cadence.
func (r Rules) tooShort(what string) string {
	return fmt.Sprintf("its %s have not come at an even pace for more than %s", what, span(r.MinTolerance))
}

// span writes a duration in its two largest units.
func span(d time.Duration) string {
	s := int64(d.Round(time.Second) / time.Second)
	units := []struct {
		size int64
		name string
	}{{86400, "d"}, {3600, "h"}, {60, "min"}, {1, "s"}}
	for i, u := range units {
		if s < u.size {
			continue
		}
		out := fmt.Sprintf("%d %s", s/u.size, u.name)
		if i+1 < len(units) {
			if rest := s % u.size / units[i+1].size; rest > 0 {
				out += fmt.Sprintf(" %d %s", rest, units[i+1].name)
			}
		}
		return out
	}
	return "0 s"
}

// clock writes t for a card: its time of day on the day of now, else its
// date.
func (r Rules) clock(t, now time.Time) string {
	t, now = t.In(r.Zone), now.In(r.Zone)
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return t.Format("15:04")
	}
	return t.Format("2 Jan")
}

// stamp writes t in full, for an unfolded card.
func (r Rules) stamp(t time.Time) string { return t.In(r.Zone).Format("2 Jan 15:04 MST") }

// Text describes a cadence for an unfolded card.
func (c Cadence) Text() string {
	switch {
	case c.Missing != "":
		return "no cadence: " + c.Missing
	case c.Scheduled:
		return fmt.Sprintf("usually ends %s after its scheduled start, every %s; late after %s more", span(c.Delay), span(c.Every), span(c.Tolerance))
	}
	return fmt.Sprintf("usually ends every %s; late after %s more", span(c.Every), span(c.Tolerance))
}
