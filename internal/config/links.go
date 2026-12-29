// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

package config

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Link is an address of another tool, shown on the hops it covers.
type Link struct {
	Label string `yaml:"label"`
	// Integration is that of the jobs covered; without one, the link is
	// for datasets.
	Integration string `yaml:"integration"`
	// Match covers a hop whose namespace/name it matches whole; without
	// one, every hop is covered.
	Match string `yaml:"match"`
	// URL may hold $1 and so on from the match, and placeholders.
	URL string `yaml:"url"`
}

// LinkedHop is what a link's address may say of a hop. A value that is not
// known is empty.
type LinkedHop struct {
	Dataset                      bool
	Integration, Namespace, Name string
	Team                         string
	// RunID and EngineID are of a job's last run.
	RunID, EngineID string
}

// Address is a link filled in for one hop.
type Address struct{ Label, URL string }

// maxAddress is the longest address given, in bytes.
const maxAddress = 2048

type linkRule struct {
	label, integration string
	re                 *regexp.Regexp // nil matches everything
	parts              []linkPart
}

// linkPart is literal text, a group of the match or a placeholder.
type linkPart struct {
	literal string
	group   int // -1 when it is not a group
	name    string
}

// Links are the compiled links. The zero value gives none.
type Links struct{ rules []linkRule }

var (
	linkRef = regexp.MustCompile(`\$\$|\$(\w+)|\$\{(\w+)\}|\{\{\s*([^{}\s]*)\s*\}\}`)
	// linkOrigin is a scheme, host and port, and what ends them.
	linkOrigin = regexp.MustCompile(`^(?i:https?)://(?:\[[0-9A-Fa-f:.]+\]|[A-Za-z0-9][A-Za-z0-9._-]*)(?::([0-9]{1,5}))?([/?#]|$)`)
	// linkText is what may be written in an address as it is.
	linkText = regexp.MustCompile(`^(?:[A-Za-z0-9._~:/?#\[\]@!$&'()*+,;=-]|%[0-9A-Fa-f]{2})*$`)

	jobPlaceholders     = []string{"job.name", "job.namespace", "team", "run.id", "run.engineID"}
	datasetPlaceholders = []string{"dataset.name", "dataset.namespace", "team"}
)

// CompileLinks checks and compiles the links.
func CompileLinks(links []Link) (Links, error) {
	var out Links
	var errs []error
	for i, l := range links {
		r, err := compileLink(l)
		if err != nil {
			errs = append(errs, fmt.Errorf("links[%d]: %w", i, err))
			continue
		}
		out.rules = append(out.rules, r)
	}
	return out, errors.Join(errs...)
}

func compileLink(l Link) (linkRule, error) {
	r := linkRule{label: l.Label, integration: strings.ToUpper(l.Integration)}
	if strings.TrimSpace(l.Label) == "" || l.URL == "" {
		return r, errors.New("a label and a url are required")
	}
	if l.Match != "" {
		// Alone first: a parenthesis that closes the group around it would
		// leave a part of the pattern without its anchor.
		if _, err := regexp.Compile(l.Match); err != nil {
			return r, err
		}
		var err error
		if r.re, err = regexp.Compile(`^(?:` + l.Match + `)$`); err != nil {
			return r, err
		}
	}
	known := jobPlaceholders
	if l.Integration == "" {
		known = datasetPlaceholders
	}
	at := 0
	for _, m := range linkRef.FindAllStringSubmatchIndex(l.URL, -1) {
		text := func(i int) string {
			if m[i] < 0 {
				return ""
			}
			return l.URL[m[i]:m[i+1]]
		}
		if err := r.write(l.URL[at:m[0]]); err != nil {
			return r, err
		}
		at = m[1]
		switch {
		case text(0) == "$$":
			r.parts = append(r.parts, linkPart{literal: "$", group: -1})
		case m[6] >= 0:
			if !slices.Contains(known, text(6)) {
				return r, fmt.Errorf("no placeholder %q (%s)", text(6), strings.Join(known, ", "))
			}
			r.parts = append(r.parts, linkPart{name: text(6), group: -1})
		default:
			n, ok := r.group(text(2) + text(4))
			if !ok {
				return r, fmt.Errorf("match has no group %q (write ${1}_x for group 1 followed by _x)", text(2)+text(4))
			}
			r.parts = append(r.parts, linkPart{group: n})
		}
	}
	if err := r.write(l.URL[at:]); err != nil {
		return r, err
	}
	return r, r.origin(l.URL)
}

// write adds literal text.
func (r *linkRule) write(s string) error {
	if s == "" {
		return nil
	}
	if strings.Contains(s, "$") {
		return errors.New("url: write $$ for a dollar sign")
	}
	if !linkText.MatchString(s) {
		return fmt.Errorf("url: %q holds a character an address does not; write it percent-encoded", s)
	}
	r.parts = append(r.parts, linkPart{literal: s, group: -1})
	return nil
}

// group is the place of a group in the match, by its number or its name.
func (r *linkRule) group(name string) (int, bool) {
	if r.re == nil {
		return 0, false
	}
	n, err := strconv.Atoi(name)
	if err != nil {
		n = r.re.SubexpIndex(name)
	}
	return n, n >= 0 && n <= r.re.NumSubexp()
}

// origin refuses an address whose scheme, host and port are not all written
// out, or that others could read on the way.
func (r *linkRule) origin(whole string) error {
	first := r.parts[0].literal
	if scheme, _, ok := strings.Cut(first, "://"); !ok || !strings.EqualFold(scheme, "https") && !strings.EqualFold(scheme, "http") {
		return fmt.Errorf("url %q must use https", whole)
	}
	m := linkOrigin.FindStringSubmatch(first)
	if m == nil || m[2] == "" && len(r.parts) > 1 {
		return fmt.Errorf("url %q: write out the host and port, with no user and nothing taken from a name", whole)
	}
	if port, _ := strconv.Atoi(m[1]); port > 65535 {
		return fmt.Errorf("url %q: no port %s", whole, m[1])
	}
	u, err := url.Parse(strings.TrimRight(m[0], "/?#"))
	switch {
	case err != nil:
		return fmt.Errorf("url %q is not a URL", whole)
	case !Secure(u):
		return fmt.Errorf("url %q must use https", whole)
	case !opens(u):
		return fmt.Errorf("url %q: no browser opens the host %q", whole, u.Hostname())
	}
	return nil
}

var (
	// numeric is a host that browsers read as an IPv4 address: its last
	// part is a number.
	numeric = regexp.MustCompile(`(?i)(?:^|\.)(?:[0-9]+|0x[0-9a-f]*)\.?$`)
	four    = netip.MustParsePrefix("127.0.0.0/8")
)

// opens reports whether the interface shows a link to u's host: a name, or a
// well-formed address, and over http only one it knows to be loopback.
func opens(u *url.URL) bool {
	host := u.Hostname()
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return !strings.Contains(host, ":") && !numeric.MatchString(host)
	}
	return u.Scheme == "https" || four.Contains(ip) || ip == netip.IPv6Loopback()
}

// Of gives the links of a hop, in the order they are configured. One that
// lacks a value is left out, as is one whose address would be too long.
func (l Links) Of(h LinkedHop) []Address {
	var out []Address
	for _, r := range l.rules {
		if h.Dataset != (r.integration == "") || !h.Dataset && r.integration != h.Integration {
			continue
		}
		if to, ok := r.fill(h); ok {
			out = append(out, Address{r.label, to})
		}
	}
	return out
}

func (r linkRule) fill(h LinkedHop) (string, bool) {
	whole := h.Namespace + "/" + h.Name
	var m []int
	if r.re != nil {
		if m = r.re.FindStringSubmatchIndex(whole); m == nil {
			return "", false
		}
	}
	var b strings.Builder
	for _, p := range r.parts {
		var v string
		switch {
		case p.literal != "":
			b.WriteString(p.literal)
			continue
		case p.name != "":
			v = h.value(p.name)
		case m[2*p.group] >= 0:
			v = whole[m[2*p.group]:m[2*p.group+1]]
		}
		// A dot or two alone would lead out of the path they are put in.
		if v == "" || v == "." || v == ".." {
			return "", false
		}
		if escape(&b, v); b.Len() > maxAddress {
			return "", false
		}
	}
	return b.String(), b.Len() <= maxAddress
}

func (h LinkedHop) value(placeholder string) string {
	switch placeholder {
	case "job.name", "dataset.name":
		return h.Name
	case "job.namespace", "dataset.namespace":
		return h.Namespace
	case "team":
		return h.Team
	case "run.id":
		return h.RunID
	case "run.engineID":
		return h.EngineID
	}
	return ""
}

// escape writes v with every byte percent-encoded but those that mean
// themselves in a path, a query and a fragment alike. It stops once b is
// longer than an address may be.
func escape(b *strings.Builder, v string) {
	const hex = "0123456789ABCDEF"
	for i := 0; i < len(v) && b.Len() <= maxAddress; i++ {
		c := v[i]
		if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || strings.IndexByte("-_.~", c) >= 0 {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
}
