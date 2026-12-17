// Copyright The saravus Authors
// SPDX-License-Identifier: Apache-2.0

// Package config reads saravus's configuration: one YAML file for what
// intake and web share, and the database URL from the environment, so
// that the file holds no secret.
package config

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"time"

	"go.yaml.in/yaml/v3"
)

// DatabaseEnv names the variable holding the Postgres URL.
const DatabaseEnv = "SARAVUS_DATABASE_URL"

// Config is the whole file.
type Config struct {
	Senders   []Sender  `yaml:"senders"`
	Ownership Ownership `yaml:"ownership"`
	Datasets  Datasets  `yaml:"datasets"`
	Intake    Intake    `yaml:"intake"`
	Health    Health    `yaml:"health"`
}

// Health holds the thresholds hops are judged by.
type Health struct {
	TimeZone     string        `yaml:"timeZone"`
	Deviations   float64       `yaml:"deviations"`
	MinTolerance time.Duration `yaml:"minTolerance"`
	FadeAfter    time.Duration `yaml:"fadeAfter"`
}

// Sender is one trusted issuer of senders' tokens.
type Sender struct {
	Issuer      string `yaml:"issuer"`
	Audience    string `yaml:"audience"`
	Kind        string `yaml:"kind"`
	JWKSURL     string `yaml:"jwksURL"`
	JWKSFile    string `yaml:"jwksFile"`
	CAFile      string `yaml:"caFile"`
	GroupsClaim string `yaml:"groupsClaim"`
}

// Pattern maps a value to a team.
type Pattern struct {
	Match string `yaml:"match"`
	Team  string `yaml:"team"`
}

// Ownership holds the patterns that name teams.
type Ownership struct {
	Workloads  []Pattern `yaml:"workloads"`
	People     []Pattern `yaml:"people"`
	PersonJobs []Pattern `yaml:"personJobs"`
	Datasets   []Pattern `yaml:"datasets"`
}

// Datasets holds the rules that name datasets.
type Datasets struct {
	Aliases []Alias `yaml:"aliases"`
}

// Alias gives every dataset whose namespace/name it matches another
// namespace and name, which may hold $1 and so on from the match.
type Alias struct {
	Match     string `yaml:"match"`
	Namespace string `yaml:"namespace"`
	Name      string `yaml:"name"`
}

// Intake holds intake's limits.
type Intake struct {
	MaxEventBytes int64 `yaml:"maxEventBytes"`
	Rate          Rate  `yaml:"rate"`
}

// Rate is the rate each sender may send at.
type Rate struct {
	PerSecond float64 `yaml:"perSecond"`
	Burst     int     `yaml:"burst"`
}

const maxEventBytes = 16 << 20

// Load reads and checks the file at path.
func Load(path string) (Config, error) {
	b, err := os.ReadFile(path) //nolint:gosec // G304: the operator names the configuration file
	if err != nil {
		return Config{}, err
	}
	c, err := Parse(b)
	if err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// Parse reads and checks a configuration, refusing unknown keys, and
// fills the defaults.
func Parse(b []byte) (Config, error) {
	var c Config
	d := yaml.NewDecoder(bytes.NewReader(b))
	d.KnownFields(true)
	if err := d.Decode(&c); err != nil && !errors.Is(err, io.EOF) {
		return Config{}, err
	}
	for i := range c.Senders {
		if c.Senders[i].Kind == "person" && c.Senders[i].GroupsClaim == "" {
			c.Senders[i].GroupsClaim = "groups"
		}
	}
	if c.Intake.MaxEventBytes == 0 {
		c.Intake.MaxEventBytes = 1 << 20
	}
	if c.Intake.Rate.PerSecond == 0 {
		c.Intake.Rate.PerSecond = 20
	}
	if c.Intake.Rate.Burst == 0 {
		c.Intake.Rate.Burst = 100
	}
	if c.Health.TimeZone == "" {
		c.Health.TimeZone = "UTC"
	}
	if c.Health.Deviations == 0 {
		c.Health.Deviations = 3
	}
	if c.Health.MinTolerance == 0 {
		c.Health.MinTolerance = 10 * time.Minute
	}
	if c.Health.FadeAfter == 0 {
		c.Health.FadeAfter = 7 * 24 * time.Hour
	}
	return c, c.validate()
}

func (c Config) validate() error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	seen := map[string]bool{}
	for i, s := range c.Senders {
		at := fmt.Sprintf("senders[%d]", i)
		u, err := url.Parse(s.Issuer)
		switch {
		case err != nil || u.Host == "":
			add("%s: issuer %q is not a URL", at, s.Issuer)
		case !Secure(u):
			add("%s: issuer %q must use https", at, s.Issuer)
		}
		if seen[s.Issuer] {
			add("%s: issuer %q is listed twice", at, s.Issuer)
		}
		seen[s.Issuer] = true
		if s.Audience == "" {
			add("%s: an audience is required", at)
		}
		if s.Kind != "workload" && s.Kind != "person" {
			add("%s: kind %q is not workload or person", at, s.Kind)
		}
		if s.Kind == "workload" && s.GroupsClaim != "" {
			add("%s: groupsClaim applies to people only", at)
		}
		if s.JWKSURL != "" {
			u, err := url.Parse(s.JWKSURL)
			switch {
			case err != nil || u.Host == "":
				add("%s: jwksURL %q is not a URL", at, s.JWKSURL)
			case !Secure(u):
				add("%s: jwksURL %q must use https", at, s.JWKSURL)
			}
		}
		if s.JWKSURL != "" && s.JWKSFile != "" {
			add("%s: give jwksURL or jwksFile, not both", at)
		}
	}
	for name, ps := range map[string][]Pattern{
		"workloads": c.Ownership.Workloads, "people": c.Ownership.People,
		"personJobs": c.Ownership.PersonJobs, "datasets": c.Ownership.Datasets,
	} {
		for i, p := range ps {
			if _, err := regexp.Compile(p.Match); err != nil {
				add("ownership.%s[%d]: %v", name, i, err)
			}
			if p.Team == "" {
				add("ownership.%s[%d]: a team is required", name, i)
			}
		}
	}
	for i, a := range c.Datasets.Aliases {
		at := fmt.Sprintf("datasets.aliases[%d]", i)
		if a.Match == "" || a.Namespace == "" || a.Name == "" {
			add("%s: match, namespace and name are required", at)
		}
		re, err := regexp.Compile(a.Match)
		if err != nil {
			add("%s: %v", at, err)
			continue
		}
		for _, g := range append(groups(a.Namespace), groups(a.Name)...) {
			if n, err := strconv.Atoi(g); (err == nil && n > re.NumSubexp()) || (err != nil && re.SubexpIndex(g) < 0) {
				add("%s: match has no group %q (write ${1}_x for group 1 followed by _x)", at, g)
			}
		}
	}
	if c.Intake.MaxEventBytes < 1 || c.Intake.MaxEventBytes > maxEventBytes {
		add("intake.maxEventBytes %d: from 1 to %d", c.Intake.MaxEventBytes, maxEventBytes)
	}
	if c.Intake.Rate.PerSecond < 0 {
		add("intake.rate.perSecond %v: must be positive", c.Intake.Rate.PerSecond)
	}
	if c.Intake.Rate.Burst < 1 {
		add("intake.rate.burst %d: at least 1", c.Intake.Rate.Burst)
	}
	if _, err := time.LoadLocation(c.Health.TimeZone); err != nil {
		add("health.timeZone: %v", err)
	}
	if c.Health.Deviations < 0 {
		add("health.deviations %v: must be positive", c.Health.Deviations)
	}
	if c.Health.MinTolerance < 0 {
		add("health.minTolerance %v: must be positive", c.Health.MinTolerance)
	}
	if c.Health.FadeAfter < 0 {
		add("health.fadeAfter %v: must be positive", c.Health.FadeAfter)
	}
	// The patterns come from a map, so sort for a stable message.
	slices.SortStableFunc(errs, func(a, b error) int { return cmp.Compare(a.Error(), b.Error()) })
	return errors.Join(errs...)
}

var groupRef = regexp.MustCompile(`\$\$|\$(\w+)|\$\{(\w+)\}`)

// groups lists the groups a replacement names, as regexp.Expand reads it:
// $name takes the longest run of letters, digits and underscores, and $$
// is a dollar sign.
func groups(template string) []string {
	var out []string
	for _, m := range groupRef.FindAllStringSubmatch(template, -1) {
		if g := m[1] + m[2]; g != "" {
			out = append(out, g)
		}
	}
	return out
}

// Secure reports whether keys may be fetched from u: over https, or over
// http to this machine.
func Secure(u *url.URL) bool {
	if u.Scheme == "https" {
		return true
	}
	host := u.Hostname()
	ip := net.ParseIP(host)
	return u.Scheme == "http" && (host == "localhost" || (ip != nil && ip.IsLoopback()))
}

// DatabaseURL returns the Postgres URL from the environment.
func DatabaseURL() (string, error) {
	u := os.Getenv(DatabaseEnv)
	if u == "" {
		return "", fmt.Errorf("%s is not set", DatabaseEnv)
	}
	return u, nil
}
