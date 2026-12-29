// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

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
	"math"
	"net"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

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
	Retention Retention `yaml:"retention"`
	Health    Health    `yaml:"health"`
	Metrics   Metrics   `yaml:"metrics"`
	Catalog   Catalog   `yaml:"catalog"`
	Links     []Link    `yaml:"links"`
	// SourceURL is where the interface's link to the source code goes; empty
	// means the commit the binary was built from.
	SourceURL string `yaml:"sourceURL"`
	// Login is nil when web has no login.
	Login *Login `yaml:"login"`
	// Relay is nil in a file that configures no relay.
	Relay *Relay `yaml:"relay"`
}

// Exchange names what, beside a login, a person's token is exchanged for
// to read an API: the audience, and the scope that carries it.
type Exchange struct {
	Audience string `yaml:"audience"`
	Scope    string `yaml:"scope"`
}

// Catalog is the Iceberg REST catalog tables are judged by, and which
// datasets are its tables.
type Catalog struct {
	URL       string `yaml:"url"`
	Warehouse string `yaml:"warehouse"`
	// TokenFile holds the bearer token to send; without it none is sent.
	TokenFile string `yaml:"tokenFile"`
	Exchange  `yaml:",inline"`
	Timeout   time.Duration `yaml:"timeout"`
	Tables    []TableMap    `yaml:"tables"`
}

// TableMap names the table of every dataset whose namespace/name, after
// aliases, it matches whole. Namespace and Table may hold $1 and so on
// from the match; the namespace's levels are separated by dots.
type TableMap struct {
	Match     string `yaml:"match"`
	Namespace string `yaml:"namespace"`
	Table     string `yaml:"table"`
}

type tableRule struct {
	re               *regexp.Regexp
	namespace, table string
}

// Tables are the compiled table maps. The zero value locates nothing.
type Tables struct{ rules []tableRule }

// CompileTables compiles the table maps.
func CompileTables(maps []TableMap) (Tables, error) {
	var t Tables
	var errs []error
	for i, m := range maps {
		re, err := regexp.Compile(`^(?:` + m.Match + `)$`)
		if err != nil {
			errs = append(errs, fmt.Errorf("catalog.tables[%d]: %w", i, err))
			continue
		}
		t.rules = append(t.rules, tableRule{re, m.Namespace, m.Table})
	}
	return t, errors.Join(errs...)
}

// Locate gives the namespace and table the first matching map gives a
// dataset's namespace/name. It is not ok when none matches, or when the
// table or a level of the namespace comes out empty.
func (t Tables) Locate(dataset string) (namespace []string, table string, ok bool) {
	for _, r := range t.rules {
		m := r.re.FindStringSubmatchIndex(dataset)
		if m == nil {
			continue
		}
		namespace = strings.Split(string(r.re.ExpandString(nil, r.namespace, dataset, m)), ".")
		table = string(r.re.ExpandString(nil, r.table, dataset, m))
		if table == "" || slices.Contains(namespace, "") {
			return nil, "", false
		}
		return namespace, table, true
	}
	return nil, "", false
}

// Metrics is the Prometheus API hops are judged by, and what to ask it.
type Metrics struct {
	URL string `yaml:"url"`
	// TokenFile holds the bearer token to send; without it none is sent.
	TokenFile string `yaml:"tokenFile"`
	Exchange  `yaml:",inline"`
	Timeout   time.Duration `yaml:"timeout"`
	Streams   Streams       `yaml:"streams"`
	Topics    Topics        `yaml:"topics"`
}

// Streams are the queries about a running stream.
type Streams struct {
	CheckpointAge Template `yaml:"checkpointAge"`
	Alerts        Template `yaml:"alerts"`
	// LateAfter is the checkpoint age past which a stream is late.
	LateAfter time.Duration `yaml:"lateAfter"`
	Numbers   []Query       `yaml:"numbers"`
}

// Topics are the queries about a topic, asked of each stream reading it.
type Topics struct {
	Lag Template `yaml:"lag"`
}

// Query is a number shown on an unfolded card.
type Query struct {
	Label string   `yaml:"label"`
	Query Template `yaml:"query"`
}

// Template is a PromQL query with placeholders, written inside a quoted
// label value: {{job.name}}, {{job.metricName}} and {{team}}.
type Template string

var placeholder = regexp.MustCompile(`\{\{\s*([^}\s]*)\s*\}\}`)

// MetricName is a job's name as Flink's Prometheus reporter writes it:
// every character outside [A-Za-z0-9_] becomes an underscore.
func MetricName(name string) string {
	return strings.Map(func(r rune) rune {
		if r == '_' || r < 128 && (unicode.IsLetter(r) || unicode.IsDigit(r)) {
			return r
		}
		return '_'
	}, name)
}

// Expand fills the placeholders for a job, escaped for a quoted string.
func (t Template) Expand(job, team string) string {
	quote := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	values := map[string]string{"job.name": job, "job.metricName": MetricName(job), "team": team}
	return placeholder.ReplaceAllStringFunc(string(t), func(m string) string {
		return quote.Replace(values[placeholder.FindStringSubmatch(m)[1]])
	})
}

// unknownPlaceholders lists the placeholders t names that Expand cannot
// fill.
func (t Template) unknownPlaceholders() []string {
	var out []string
	for _, m := range placeholder.FindAllStringSubmatch(string(t), -1) {
		if !slices.Contains([]string{"job.name", "job.metricName", "team"}, m[1]) {
			out = append(out, m[1])
		}
	}
	return out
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
	Issuer   string `yaml:"issuer"`
	Audience string `yaml:"audience"`
	Kind     string `yaml:"kind"`
	JWKSURL  string `yaml:"jwksURL"`
	JWKSFile string `yaml:"jwksFile"`
	// JWKSTokenFile holds a bearer token sent to JWKSURL, and nowhere else.
	JWKSTokenFile string `yaml:"jwksTokenFile"`
	CAFile        string `yaml:"caFile"`
	GroupsClaim   string `yaml:"groupsClaim"`
	// ActsFor lists the workloads that may state a job's team.
	ActsFor []ActsFor `yaml:"actsFor"`
}

// ActsFor is a workload that sends for many teams: its ServiceAccount, and
// the job namespaces that it alone may write to, and no other.
type ActsFor struct {
	Namespace     string   `yaml:"namespace"`
	Name          string   `yaml:"name"`
	JobNamespaces []string `yaml:"jobNamespaces"`
	// Rate is this sender's own; what it leaves out is intake's.
	Rate Rate `yaml:"rate"`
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

// Datasets holds the rules that name datasets and say what they are.
type Datasets struct {
	Aliases []Alias `yaml:"aliases"`
	// Kinds say what datasets are, by their names after aliases.
	Kinds []DatasetKind `yaml:"kinds"`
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

// Retention is how long intake keeps what it records, in whole days. No field
// is nil once the file is read: a day count left out has its default, and a 0
// is not taken for one left out. No raw event is kept for 0 days.
type Retention struct {
	RawEventsDays *int `yaml:"rawEventsDays"`
	RunsDays      *int `yaml:"runsDays"`
	HopsDays      *int `yaml:"hopsDays"`
}

const (
	// maxRawEventsDays bounds what each event is looked up in.
	maxRawEventsDays = 90
	minRunsDays      = 7
	// minHopsDays leaves room for a monthly job and a few days.
	minHopsDays = 35
	maxDays     = 36500
)

func (r *Retention) defaults() {
	for _, d := range []struct {
		days **int
		or   int
	}{{&r.RawEventsDays, 14}, {&r.RunsDays, 90}, {&r.HopsDays, 400}} {
		if *d.days == nil {
			*d.days = &d.or
		}
	}
}

func (r Retention) validate(fadeAfter time.Duration) (errs []error) {
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf("retention."+format, a...)) }
	raw, runs, hops := *r.RawEventsDays, *r.RunsDays, *r.HopsDays
	if raw < 0 || raw > maxRawEventsDays {
		add("rawEventsDays %d: from 0, which keeps none, to %d", raw, maxRawEventsDays)
	}
	if runs < minRunsDays || runs > maxDays {
		add("runsDays %d: at least %d, and at most %d", runs, minRunsDays, maxDays)
	}
	switch {
	case hops < minHopsDays:
		add("hopsDays %d: at least %d, or monthly jobs leave their journeys between two runs", hops, minHopsDays)
	case hops > maxDays:
		add("hopsDays %d: at most %d", hops, maxDays)
	case hops < runs:
		add("hopsDays %d: at least runsDays, %d, since runs go with their job", hops, runs)
	case time.Duration(hops)*24*time.Hour < fadeAfter:
		add("hopsDays %d: at least health.fadeAfter, %v", hops, fadeAfter)
	}
	return errs
}

// Rate is the rate a sender may send at.
type Rate struct {
	PerSecond float64 `yaml:"perSecond"`
	Burst     int     `yaml:"burst"`
}

// Login is the OpenID Connect provider web logs people in through.
type Login struct {
	Issuer   string `yaml:"issuer"`
	ClientID string `yaml:"clientID"`
	// PublicURL is the origin people reach web at.
	PublicURL string `yaml:"publicURL"`
	// AssertionFile holds a token sent as the client's assertion, and
	// ClientSecretFile a secret. One of them is set.
	AssertionFile    string   `yaml:"assertionFile"`
	ClientSecretFile string   `yaml:"clientSecretFile"`
	Scopes           []string `yaml:"scopes"`
	GroupsClaim      string   `yaml:"groupsClaim"`
	// Admins are groups whose members see everything.
	Admins []string `yaml:"admins"`
	// MaxAge is how long a session lasts at most.
	MaxAge time.Duration `yaml:"maxAge"`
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
	for _, s := range c.Senders {
		for i := range s.ActsFor {
			r := &s.ActsFor[i].Rate
			r.PerSecond, r.Burst = cmp.Or(r.PerSecond, c.Intake.Rate.PerSecond), cmp.Or(r.Burst, c.Intake.Rate.Burst)
		}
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
	c.Retention.defaults()
	if c.Metrics.Timeout == 0 {
		c.Metrics.Timeout = 5 * time.Second
	}
	if c.Metrics.Streams.LateAfter == 0 {
		c.Metrics.Streams.LateAfter = 10 * time.Minute
	}
	if c.Catalog.Timeout == 0 {
		c.Catalog.Timeout = 5 * time.Second
	}
	if c.Relay != nil {
		c.Relay.defaults()
	}
	if c.Login == nil {
		// A login section left empty decodes as none, and web would show
		// everything to everyone.
		var sections map[string]any
		if err := yaml.Unmarshal(b, &sections); err != nil {
			return Config{}, err
		}
		if _, ok := sections["login"]; ok {
			return Config{}, errors.New("login: the section is empty")
		}
		return c, c.validate()
	}
	c.Login.PublicURL = strings.TrimSuffix(c.Login.PublicURL, "/")
	if len(c.Login.Scopes) == 0 {
		c.Login.Scopes = []string{"openid"}
	}
	if c.Login.GroupsClaim == "" {
		c.Login.GroupsClaim = "groups"
	}
	if c.Login.MaxAge == 0 {
		c.Login.MaxAge = 12 * time.Hour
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
		if s.JWKSTokenFile != "" && s.JWKSURL == "" {
			add("%s: jwksTokenFile requires jwksURL, the only address the token is sent to", at)
		}
	}
	if c.SourceURL != "" {
		u, err := url.Parse(c.SourceURL)
		if err != nil || u.Host == "" || u.User != nil || u.Scheme != "https" && u.Scheme != "http" {
			add("sourceURL: not an http or https address without a user")
		}
	}
	errs = append(errs, c.validateActsFor()...)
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
	if _, err := CompileKinds(c.Datasets.Kinds); err != nil {
		errs = append(errs, err)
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
	errs = append(errs, c.Retention.validate(c.Health.FadeAfter)...)
	errs = append(errs, c.Metrics.validate()...)
	errs = append(errs, c.Catalog.validate()...)
	errs = append(errs, c.validateLogin()...)
	errs = append(errs, c.Relay.validate()...)
	errs = append(errs, c.validateExchanges()...)
	if _, err := CompileLinks(c.Links); err != nil {
		errs = append(errs, err)
	}
	// The patterns come from a map, so sort for a stable message.
	slices.SortStableFunc(errs, func(a, b error) int { return cmp.Compare(a.Error(), b.Error()) })
	return errors.Join(errs...)
}

var (
	// label is a Kubernetes namespace's name, and subdomain a
	// ServiceAccount's. Neither holds the colon that joins them in a
	// token's subject.
	label     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	subdomain = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`)
)

// validateActsFor checks the workloads that act for many teams. A job
// namespace belongs to one of them, whatever their issuers, and their own
// namespaces name no team.
func (c Config) validateActsFor() []error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	jobs := map[string]bool{}
	for i, s := range c.Senders {
		if s.Kind == "person" && s.ActsFor != nil {
			add("senders[%d]: actsFor applies to workloads only", i)
		}
		accounts := map[string]bool{}
		for k, a := range s.ActsFor {
			at := fmt.Sprintf("senders[%d].actsFor[%d]", i, k)
			if !label.MatchString(a.Namespace) {
				add("%s: namespace %q is not a Kubernetes namespace", at, a.Namespace)
			}
			for n, p := range c.Ownership.Workloads {
				if re, err := regexp.Compile(`^(?:` + p.Match + `)$`); err == nil && re.MatchString(a.Namespace) {
					add("%s: ownership.workloads[%d] gives namespace %q a team, and a workload that states teams may have none", at, n, a.Namespace)
				}
			}
			if !subdomain.MatchString(a.Name) || len(a.Name) > 253 {
				add("%s: name %q is not a ServiceAccount's", at, a.Name)
			}
			account := a.Namespace + "/" + a.Name
			if accounts[account] {
				add("%s: ServiceAccount %s is listed twice", at, account)
			}
			accounts[account] = true
			if len(a.JobNamespaces) == 0 {
				add("%s: a job namespace is required", at)
			}
			for _, ns := range a.JobNamespaces {
				switch trimmed := strings.TrimSpace(ns); {
				case trimmed == "":
					add("%s: a job namespace is empty", at)
				case trimmed != ns:
					add("%s: job namespace %q has spaces around it", at, ns)
				case jobs[ns]:
					add("%s: job namespace %q is listed twice", at, ns)
				}
				jobs[ns] = true
			}
			if r := a.Rate.PerSecond; r < 0 || math.IsNaN(r) || math.IsInf(r, 0) {
				add("%s.rate.perSecond %v: must be positive", at, r)
			}
			if a.Rate.Burst < 1 {
				add("%s.rate.burst %d: at least 1", at, a.Rate.Burst)
			}
		}
	}
	return errs
}

func (m Metrics) validate() []error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	templates := map[string]Template{"metrics.streams.checkpointAge": m.Streams.CheckpointAge,
		"metrics.streams.alerts": m.Streams.Alerts, "metrics.topics.lag": m.Topics.Lag}
	for i, q := range m.Streams.Numbers {
		at := fmt.Sprintf("metrics.streams.numbers[%d]", i)
		if q.Label == "" || q.Query == "" {
			add("%s: a label and a query are required", at)
		}
		templates[at] = q.Query
	}
	asks := false
	for at, t := range templates {
		asks = asks || t != ""
		for _, p := range t.unknownPlaceholders() {
			add("%s: no placeholder %q (job.name, job.metricName or team)", at, p)
		}
	}
	if m.URL != "" {
		u, err := url.Parse(m.URL)
		switch {
		case err != nil || u.Host == "":
			add("metrics.url %q is not a URL", m.URL)
		case !Secure(u):
			add("metrics.url %q must use https", m.URL)
		}
	} else if asks {
		add("metrics.url is required to ask its queries")
	}
	if m.Timeout < 0 {
		add("metrics.timeout %v: must be positive", m.Timeout)
	}
	if m.Streams.LateAfter < 0 {
		add("metrics.streams.lateAfter %v: must be positive", m.Streams.LateAfter)
	}
	return errs
}

func (c Catalog) validate() []error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	for i, m := range c.Tables {
		at := fmt.Sprintf("catalog.tables[%d]", i)
		if m.Match == "" || m.Namespace == "" || m.Table == "" {
			add("%s: match, namespace and table are required", at)
		}
		re, err := regexp.Compile(m.Match)
		if err != nil {
			add("%s: %v", at, err)
			continue
		}
		for _, g := range append(groups(m.Namespace), groups(m.Table)...) {
			if n, err := strconv.Atoi(g); (err == nil && n > re.NumSubexp()) || (err != nil && re.SubexpIndex(g) < 0) {
				add("%s: match has no group %q (write ${1}_x for group 1 followed by _x)", at, g)
			}
		}
	}
	if c.URL != "" {
		u, err := url.Parse(c.URL)
		switch {
		case err != nil || u.Host == "":
			add("catalog.url %q is not a URL", c.URL)
		case !Secure(u):
			add("catalog.url %q must use https", c.URL)
		}
	} else if len(c.Tables) > 0 {
		add("catalog.url is required to read its tables")
	}
	if c.Timeout < 0 {
		add("catalog.timeout %v: must be positive", c.Timeout)
	}
	return errs
}

func (c Config) validateLogin() []error {
	l := c.Login
	if l == nil {
		return nil
	}
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	for _, f := range []struct{ name, value string }{{"issuer", l.Issuer}, {"publicURL", l.PublicURL}} {
		u, err := url.Parse(f.value)
		switch {
		case err != nil || u.Host == "":
			add("login.%s %q is not a URL", f.name, f.value)
		case !Secure(u):
			add("login.%s %q must use https", f.name, f.value)
		case f.name == "publicURL" && f.value != u.Scheme+"://"+u.Host:
			add("login.publicURL %q: give the scheme, host and port alone", f.value)
		}
	}
	if l.ClientID == "" {
		add("login.clientID is required")
	}
	if (l.AssertionFile == "") == (l.ClientSecretFile == "") {
		add("login: give one of assertionFile and clientSecretFile")
	}
	if !slices.Contains(l.Scopes, "openid") {
		add("login.scopes: openid is required")
	}
	if slices.Contains(l.Admins, "") {
		add("login.admins: a group is empty")
	}
	if l.MaxAge < 0 {
		add("login.maxAge %v: must be positive", l.MaxAge)
	}
	if len(c.Ownership.People) == 0 {
		add("login: ownership.people names no team for the people who log in")
	}
	if c.Metrics.TokenFile != "" {
		add("metrics.tokenFile: one token for everyone cannot be used beside login")
	}
	if c.Catalog.TokenFile != "" {
		add("catalog.tokenFile: one token for everyone cannot be used beside login")
	}
	return errs
}

// validateExchanges refuses an audience without its scope, or either
// without a login, which alone has a person's token to exchange.
func (c Config) validateExchanges() []error {
	var errs []error
	for _, s := range []struct {
		name string
		e    Exchange
	}{{"metrics", c.Metrics.Exchange}, {"catalog", c.Catalog.Exchange}} {
		switch {
		case (s.e.Audience == "") != (s.e.Scope == ""):
			errs = append(errs, fmt.Errorf("%s: give both audience and scope, or neither", s.name))
		case s.e.Audience != "" && c.Login == nil:
			errs = append(errs, fmt.Errorf("%s.audience: only a login has a person's token to exchange", s.name))
		}
	}
	return errs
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
