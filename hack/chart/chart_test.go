// Copyright The saravus Authors
// SPDX-License-Identifier: AGPL-3.0-only

//go:build chart

// Package chart renders the Helm chart with the pinned helm and reads what
// it would install.
package chart

import (
	"bytes"
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type object = map[string]any

// render gives the objects of the chart with the values files named and
// then extra, a YAML document of values.
func render(t *testing.T, extra string, files ...string) ([]object, string, error) {
	t.Helper()
	args := []string{"template", "saravus", "charts/saravus", "-n", "saravus"}
	for _, f := range files {
		args = append(args, "-f", "hack/chart/values/"+f)
	}
	cmd := exec.Command("./helm.sh", append(args, "-f", "-")...)
	cmd.Stdin = strings.NewReader(extra)
	var out, errs bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errs
	if err := cmd.Run(); err != nil {
		return nil, errs.String(), err
	}
	var objects []object
	d := yaml.NewDecoder(&out)
	for {
		var o object
		if err := d.Decode(&o); errors.Is(err, io.EOF) {
			return objects, errs.String(), nil
		} else if err != nil {
			t.Fatalf("the output is not YAML: %v", err)
		}
		if o != nil {
			objects = append(objects, o)
		}
	}
}

func mustRender(t *testing.T, extra string, files ...string) []object {
	t.Helper()
	objects, errs, err := render(t, extra, files...)
	if err != nil {
		t.Fatalf("%v: %s", err, errs)
	}
	return objects
}

// at follows keys and indexes from v, and fails the test where one leads
// nowhere.
func at(t *testing.T, v any, path ...any) any {
	t.Helper()
	for i, p := range path {
		switch k := p.(type) {
		case string:
			m, _ := v.(object)
			next, ok := m[k]
			if !ok {
				t.Fatalf("nothing at %v in %v", path[:i+1], v)
			}
			v = next
		case int:
			l, _ := v.([]any)
			if k >= len(l) {
				t.Fatalf("nothing at %v in %v", path[:i+1], v)
			}
			v = l[k]
		}
	}
	return v
}

func find(t *testing.T, objects []object, kind, name string) object {
	t.Helper()
	for _, o := range objects {
		if o["kind"] == kind && at(t, o, "metadata", "name") == name {
			return o
		}
	}
	t.Fatalf("no %s %s", kind, name)
	return nil
}

func names(t *testing.T, objects []object) []string {
	t.Helper()
	var out []string
	for _, o := range objects {
		out = append(out, o["kind"].(string)+" "+at(t, o, "metadata", "name").(string))
	}
	slices.Sort(out)
	return out
}

func want(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %#v\nwant %#v", what, got, want)
	}
}

func parse(t *testing.T, s string) any {
	t.Helper()
	var v any
	if err := yaml.Unmarshal([]byte(s), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestObjects(t *testing.T) {
	t.Parallel()
	least := []string{
		"ConfigMap saravus", "Deployment saravus-intake", "Deployment saravus-web", "NetworkPolicy saravus-intake", "NetworkPolicy saravus-web",
		"PodDisruptionBudget saravus-intake", "Service saravus-intake", "Service saravus-web", "ServiceAccount saravus-intake", "ServiceAccount saravus-web",
	}
	want(t, "with only what is required", names(t, mustRender(t, "", "minimal.yaml")), least)
	all := append([]string{"HTTPRoute saravus-intake", "HTTPRoute saravus-web", "PrometheusRule saravus"}, least...)
	slices.Sort(all)
	want(t, "with everything on", names(t, mustRender(t, "", "full.yaml")), all)
}

func TestPods(t *testing.T) {
	t.Parallel()
	for _, file := range []string{"minimal.yaml", "full.yaml"} {
		objects := mustRender(t, "", file)
		for _, role := range []string{"intake", "web"} {
			d := find(t, objects, "Deployment", "saravus-"+role)
			pod := at(t, d, "spec", "template", "spec")
			want(t, "the pod's security", at(t, pod, "securityContext"), parse(t,
				`{runAsNonRoot: true, runAsUser: 65532, runAsGroup: 65532, fsGroup: 65532, seccompProfile: {type: RuntimeDefault}}`))
			want(t, "containers", len(at(t, pod, "containers").([]any)), 1)
			c := at(t, pod, "containers", 0)
			want(t, "the container's security", at(t, c, "securityContext"), parse(t,
				`{allowPrivilegeEscalation: false, readOnlyRootFilesystem: true, capabilities: {drop: [ALL]}}`))
			want(t, "the automatic token", at(t, pod, "automountServiceAccountToken"), false)
			want(t, "the ServiceAccount", at(t, pod, "serviceAccountName"), "saravus-"+role)
			want(t, "its automatic token", at(t, find(t, objects, "ServiceAccount", "saravus-"+role), "automountServiceAccountToken"), false)
			want(t, "the strategy", at(t, d, "spec", "strategy", "rollingUpdate"), parse(t, `{maxSurge: 1, maxUnavailable: 0}`))
			want(t, "before stopping", at(t, c, "lifecycle"), parse(t, `{preStop: {sleep: {seconds: 5}}}`))
			want(t, "the grace period", at(t, pod, "terminationGracePeriodSeconds"), 30)
			var dns any
			if role == "intake" {
				dns = parse(t, `{options: [{name: timeout, value: "2"}]}`)
			}
			want(t, "the resolver's options", pod.(object)["dnsConfig"], dns)
			want(t, "liveness", at(t, c, "livenessProbe", "httpGet"), parse(t, `{path: /healthz, port: http}`))
			want(t, "readiness", at(t, c, "readinessProbe", "httpGet"), parse(t, `{path: /readyz, port: http}`))
			want(t, "the database's variable", at(t, c, "env", 0, "name"), "SARAVUS_DATABASE_URL")
			want(t, "the database's Secret", at(t, c, "env", 0, "valueFrom", "secretKeyRef", "name"), "saravus-database")
			for _, e := range at(t, c, "env").([]any) {
				if name := at(t, e, "name"); e.(object)["value"] != nil && name != "SSL_CERT_DIR" {
					t.Errorf("%v holds a value of its own", name)
				}
			}
			ports := len(at(t, c, "ports").([]any))
			metrics := slices.Contains(at(t, c, "args").([]any), any("--metrics-addr=:9091"))
			want(t, "metrics served, in "+file, metrics, file == "full.yaml")
			want(t, "ports, in "+file, ports, map[bool]int{false: 1, true: 2}[metrics])
			// Nothing leads to the metrics but the pod's own port.
			want(t, "the Service's ports", at(t, find(t, objects, "Service", "saravus-"+role), "spec", "ports"),
				parse(t, `[{name: http, port: 80, targetPort: http, appProtocol: http}]`))
		}
		want(t, "replicas of web", at(t, find(t, objects, "Deployment", "saravus-web"), "spec", "replicas"), 1)
	}
	intake := find(t, mustRender(t, "", "minimal.yaml"), "Deployment", "saravus-intake")
	want(t, "replicas of intake", at(t, intake, "spec", "replicas"), 2)
	want(t, "the image", at(t, intake, "spec", "template", "spec", "containers", 0, "image"), "ghcr.io/aimd54/saravus:1.2.3")
}

// Each role gets the tokens it needs and none of the other's.
func TestTokens(t *testing.T) {
	t.Parallel()
	extra := `web: {clientSecret: {existingSecret: saravus-client}}`
	objects := mustRender(t, extra, "full.yaml")
	volumes := func(role string) string {
		b, err := yaml.Marshal(at(t, find(t, objects, "Deployment", "saravus-"+role), "spec", "template", "spec", "volumes"))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	want(t, "intake's volumes", parse(t, volumes("intake")), parse(t, `
- {name: config, configMap: {name: saravus}}
- {name: trusted-ca, configMap: {name: internal-ca, items: [{key: ca.crt, path: ca.crt}]}}
- name: api-server
  projected:
    defaultMode: 288
    sources:
      - serviceAccountToken: {path: token, expirationSeconds: 3600}
      - configMap: {name: kube-root-ca.crt, items: [{key: ca.crt, path: ca.crt}]}
`))
	want(t, "web's volumes", parse(t, volumes("web")), parse(t, `
- {name: config, configMap: {name: saravus}}
- {name: trusted-ca, configMap: {name: internal-ca, items: [{key: ca.crt, path: ca.crt}]}}
- name: credentials
  projected:
    defaultMode: 288
    sources:
      - serviceAccountToken: {path: idp-token, audience: "https://sso.internal/realms/platform", expirationSeconds: 3600}
      - secret: {name: saravus-client, items: [{key: client-secret, path: client-secret}]}
`))
	plain := find(t, mustRender(t, "", "minimal.yaml"), "Deployment", "saravus-web")
	want(t, "web's volumes without a login", at(t, plain, "spec", "template", "spec", "volumes"), parse(t, `[{name: config, configMap: {name: saravus}}]`))
}

// The configuration arrives byte for byte, and a new one restarts the pods.
func TestConfiguration(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("values/full.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var values struct{ Config string }
	if err := yaml.Unmarshal(b, &values); err != nil {
		t.Fatal(err)
	}
	sum := func(extra string) any {
		objects := mustRender(t, extra, "full.yaml")
		return at(t, find(t, objects, "Deployment", "saravus-intake"), "spec", "template", "metadata", "annotations", "checksum/config")
	}
	objects := mustRender(t, "", "full.yaml")
	want(t, "the file", at(t, find(t, objects, "ConfigMap", "saravus"), "data", "saravus.yaml"), any(values.Config))
	if before := sum(""); before != sum("intake: {replicas: 4}") {
		t.Error("another value restarts the pods")
	}
	changed, err := yaml.Marshal(object{"config": values.Config + "# changed\n"})
	if err != nil {
		t.Fatal(err)
	}
	if sum("") == sum(string(changed)) {
		t.Error("a new configuration does not restart the pods")
	}
}

func TestNetworkPolicies(t *testing.T) {
	t.Parallel()
	closed := mustRender(t, "metrics: {enabled: true}", "minimal.yaml")
	open := mustRender(t, "", "full.yaml")
	from := func(ns, port string) string {
		return `{from: [{namespaceSelector: {matchExpressions: [{key: kubernetes.io/metadata.name, operator: In, values: [` + ns + `]}]}}], ports: [{port: ` + port + `}]}`
	}
	for role, senders := range map[string]string{"intake": "team-sales, gateway", "web": "gateway"} {
		// A policy that selects a role's pods and has no rule lets nobody in.
		p := find(t, closed, "NetworkPolicy", "saravus-"+role)
		want(t, "rules without namespaces", at(t, p, "spec", "ingress"), []any{})
		want(t, "what the policy covers", at(t, p, "spec", "policyTypes"), []any{"Ingress"})
		want(t, "whom it covers", at(t, p, "spec", "podSelector"), at(t, find(t, closed, "Deployment", "saravus-"+role), "spec", "selector"))
		want(t, "rules with namespaces", at(t, find(t, open, "NetworkPolicy", "saravus-"+role), "spec", "ingress"),
			parse(t, "["+from(senders, "http")+", "+from("monitoring", "metrics")+"]"))
	}
	want(t, "what restricts intake's own requests", at(t, find(t, open, "NetworkPolicy", "saravus-intake"), "spec", "policyTypes"), []any{"Ingress", "Egress"})
	// Metrics that are off open nothing.
	off := mustRender(t, "{metrics: {enabled: false}, prometheusRule: {enabled: false}}", "full.yaml")
	want(t, "rules without metrics", len(at(t, find(t, off, "NetworkPolicy", "saravus-web"), "spec", "ingress").([]any)), 1)
}

func TestRoutes(t *testing.T) {
	t.Parallel()
	objects := mustRender(t, "", "full.yaml")
	want(t, "intake's rules", at(t, find(t, objects, "HTTPRoute", "saravus-intake"), "spec", "rules"),
		parse(t, `[{matches: [{path: {type: Exact, value: /api/v1/lineage}, method: POST}], backendRefs: [{name: saravus-intake, port: 80}]}]`))
	want(t, "web's rules", at(t, find(t, objects, "HTTPRoute", "saravus-web"), "spec", "rules"),
		parse(t, `[{matches: [{path: {type: PathPrefix, value: /}}], backendRefs: [{name: saravus-web, port: 80}], timeouts: {request: 0s}}]`))
	want(t, "web's hosts", at(t, find(t, objects, "HTTPRoute", "saravus-web"), "spec", "hostnames"), []any{"saravus.internal"})
}

// longName is a host name of n characters, in labels of at most 63.
func longName(n int) string {
	return strings.Repeat("abcdefg.", n/8+1)[:n-1] + "z"
}

// The longest host name the Gateway API takes, and a gateway without a
// namespace, which is one in the route's own.
func TestRouteLimits(t *testing.T) {
	t.Parallel()
	hosts := []any{longName(253), "*." + longName(251)}
	for _, role := range []string{"intake", "web"} {
		values, err := yaml.Marshal(object{role: object{"route": object{
			"parentRefs": []any{object{"name": "public", "sectionName": "https"}},
			"hostnames":  hosts,
		}}})
		if err != nil {
			t.Fatal(err)
		}
		spec := at(t, find(t, mustRender(t, string(values), "full.yaml"), "HTTPRoute", "saravus-"+role), "spec")
		want(t, role+"'s hosts", at(t, spec, "hostnames"), any(hosts))
		want(t, role+"'s gateways", at(t, spec, "parentRefs"), parse(t, `[{name: public, sectionName: https}]`))
	}
}

// rules are the alert rules of the file at path.
func rules(t *testing.T, path string) []any {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return at(t, parse(t, string(b)), "groups", 0, "rules").([]any)
}

// The rules are those of alerts/, less the ones left out, both from the
// repository and from the packaged chart, whose rules PACKAGED names.
func TestAlertRules(t *testing.T) {
	t.Parallel()
	all := rules(t, "../../alerts/saravus.rules.yaml")
	got := func(extra string) any {
		return at(t, find(t, mustRender(t, extra, "full.yaml"), "PrometheusRule", "saravus"), "spec", "groups", 0, "rules")
	}
	want(t, "with every rule", got("prometheusRule: {without: []}"), any(all))
	want(t, "without the relay's", got(""), any(slices.DeleteFunc(slices.Clone(all), func(r any) bool { return at(t, r, "alert") == "SaravusRelayDown" })))
	packaged := os.Getenv("PACKAGED")
	if packaged == "" {
		t.Fatal("PACKAGED names no unpacked chart; make chart-check sets it")
	}
	want(t, "in the package", any(rules(t, filepath.Join(packaged, "files", "saravus.rules.yaml"))), any(all))
}

func TestRefused(t *testing.T) {
	t.Parallel()
	config := func(s string) string {
		b, err := yaml.Marshal(object{"config": s})
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	route := "\nweb: {route: {enabled: true, parentRefs: [{name: public, sectionName: https}], hostnames: [saravus.internal]}}\n"
	for name, c := range map[string]struct{ extra, says string }{
		"no configuration":                 {`config: ""`, "config: required"},
		"a blank configuration":            {config(" \n"), "config: required"},
		"a configuration as a mapping":     {`config: {senders: []}`, "want string"},
		"a configuration that is no YAML":  {config("senders: ["), "config: not a YAML mapping"},
		"a configuration that is a list":   {config("- a"), "config: not a YAML mapping"},
		"a password in the configuration":  {config("metrics: {url: 'https://reader:s3cret@metrics.internal'}"), "config: it holds a URL with credentials"},
		"no database":                      {`database: {existingSecret: ""}`, "database.existingSecret: required"},
		"a database URL":                   {`database: {url: "postgres://a:b@c/d"}`, "additional properties 'url' not allowed"},
		"a database URL as a Secret":       {`database: {existingSecret: "postgres://a:b@c/d"}`, "database.existingSecret: not the name of"},
		"a chart from the source":          {`image: {tag: ""}`, "image.tag: this chart comes from the source"},
		"replicas of web":                  {`web: {replicas: 2}`, "additional properties 'replicas' not allowed"},
		"no replica of intake":             {`intake: {replicas: 0}`, "/intake/replicas"},
		"web's route without a login":      {route, "web.route.enabled: refused"},
		"with an empty login":              {route + config("login: {}"), "web.route.enabled: refused"},
		"with login null":                  {route + config("login:"), "web.route.enabled: refused"},
		"with a commented login":           {route + config("health: {}\n# login: {issuer: x}"), "web.route.enabled: refused"},
		"with a login of another section":  {route + config("health: {login: {issuer: x}}"), "web.route.enabled: refused"},
		"with login in a second document":  {route + config("health: {}\n---\nlogin: {issuer: x}"), "config: it holds more than one document"},
		"a route without a gateway":        {`intake: {route: {enabled: true, hostnames: [a.internal]}}`, "intake.route: enabled without"},
		"a route without a host":           {`intake: {route: {enabled: true, parentRefs: [{name: public, sectionName: https}]}}`, "intake.route: enabled without"},
		"alerts without metrics":           {`prometheusRule: {enabled: true}`, "prometheusRule.enabled: needs metrics.enabled"},
		"an unknown alert left out":        {`{metrics: {enabled: true}, prometheusRule: {enabled: true, without: [SaravusRelayGone]}}`, "prometheusRule.without[0]: no alert has this name"},
		"a login's token not mounted":      {config("login: {assertionFile: /var/run/secrets/saravus/idp-token}"), "login.assertionFile names a file that is not mounted"},
		"a login's secret elsewhere":       {config("login: {clientSecretFile: /etc/client-secret}") + "web: {clientSecret: {existingSecret: a}}", "login.clientSecretFile names a file that is not mounted"},
		"the metrics API's token":          {config("metrics: {tokenFile: /var/run/secrets/saravus/metrics-token}"), "metrics.tokenFile names a file that is not mounted"},
		"two tokens in one file":           {`web: {tokens: [{file: a, audience: b}, {file: a, audience: c}]}`, "web.tokens: two entries"},
		"a token in the place of a secret": {`web: {tokens: [{file: client-secret, audience: b}], clientSecret: {existingSecret: a}}`, "web.tokens: two entries"},
		"a token outside its directory":    {`web: {tokens: [{file: ../a, audience: b}]}`, "web.tokens[0].file: not a file name"},
		"a token for no audience":          {`web: {tokens: [{file: a}]}`, "missing property 'audience'"},
		"every namespace":                  {`networkPolicy: {web: {from: ["*"]}}`, "networkPolicy.web.from[0]: not the name of"},
		"YAML in an image's tag":           {`image: {tag: "1\n          command: [sh]"}`, "image.tag: not a tag"},
		"YAML in a Secret's name":          {`imagePullSecrets: ["a\n      hostNetwork: true"]`, "imagePullSecrets[0]: not the name of"},
		"YAML in a key":                    {`database: {key: "url\"\n"}`, "database.key: not a key"},
		"a misspelt value":                 {`networkpolicy: {enabled: false}`, "additional properties 'networkpolicy' not allowed"},
		"no word on the network policies":  {"networkPolicy:", "networkPolicy"},
		"a blank word on them":             {"networkPolicy: {enabled: }", "networkPolicy"},
		"a route to any listener":          {`intake: {route: {enabled: true, hostnames: [a.internal], parentRefs: [{name: public}]}}`, "intake.route.parentRefs[0]: names no listener"},
		"a password with a slash":          {config("metrics: {url: 'https://reader:s3cret/x@metrics.internal'}"), "config: metrics.url holds a URL with credentials"},
		"a password with a space":          {config("metrics: {url: 'https://reader:s3cret x@metrics.internal'}"), "config: metrics.url holds a URL with credentials"},
		"an escaped colon":                 {config(`metrics: {url: "https\x3a//reader\x3as3cret@metrics.internal"}`), "config: metrics.url holds a URL with credentials"},
		"a token before the host":          {config("catalog: {url: 'https://s3cret@catalog.internal'}"), "config: it holds a URL with credentials"},
		"a URL with credentials in a list": {config("senders: [{issuer: a}, {jwksURL: 'https://a:s3cret/@b'}]"), "config: senders[1].jwksURL holds a URL with credentials"},
		"a URL with credentials as a key":  {config(`{"https\x3a//s3cret@a": b}`), "config: a key holds a URL with credentials"},
		"a password in a query":            {config("metrics: {url: 'https://metrics.internal/?user=a&password=s3cret'}"), "config: metrics.url holds a URL with credentials"},
		"a password in a comment":          {config("health: {}\n# postgres://saravus:s3cret@postgres.internal/saravus"), "config: it holds a URL with credentials"},
		"a client's secret":                {config("login: {clientSecret: s3cret}"), "config: login.clientSecret looks like a secret"},
		"a secret in place of its file":    {config("login: {clientSecretFile: s3cret}"), "login.clientSecretFile names a file that is not mounted"},
		"a secret that is no YAML":         {config("a: b\ns3cret"), "config: not a YAML mapping (line "},
		"a leaking Secret's name":          {`database: {existingSecret: "postgres://saravus:s3cret@postgres.internal/saravus"}`, "database.existingSecret: not the name of"},
		"a leaking image":                  {`image: {repository: "https://a:s3cret@registry.internal/saravus"}`, "image.repository: not a repository"},
		"a leaking tag":                    {`image: {tag: "https://a:s3cret@b"}`, "image.tag: not a tag"},
		"a leaking digest":                 {`image: {digest: "s3cret"}`, "image.digest: not sha256"},
		"a leaking pull Secret":            {`imagePullSecrets: ["a:s3cret@b"]`, "imagePullSecrets[0]: not the name of"},
		"a leaking key":                    {`database: {key: "a:s3cret@b"}`, "database.key: not a key"},
		"a leaking authority":              {`trustedCA: {existingConfigMap: "a:s3cret@b"}`, "trustedCA.existingConfigMap: not the name of"},
		"a leaking authority's key":        {`trustedCA: {key: "a:s3cret@b"}`, "trustedCA.key: not a key"},
		"a leaking client's Secret":        {`web: {clientSecret: {existingSecret: "a:s3cret@b"}}`, "web.clientSecret.existingSecret: not the name of"},
		"a leaking client's key":           {`web: {clientSecret: {key: "a:s3cret@b"}}`, "web.clientSecret.key: not a key"},
		"a leaking token's file":           {`web: {tokens: [{file: "a:s3cret@b", audience: c}]}`, "web.tokens[0].file: not a file name"},
		"a leaking audience":               {`web: {tokens: [{file: a, audience: "s3cret s3cret"}]}`, "web.tokens[0].audience: empty or with a space"},
		"a leaking host":                   {`web: {route: {hostnames: ["https://a:s3cret@b"]}}`, "web.route.hostnames[0]: not a host name"},
		"a leaking gateway":                {`intake: {route: {parentRefs: [{name: "a:s3cret@b", port: 443}]}}`, "intake.route.parentRefs[0].name: not the name of"},
		"a leaking gateway's namespace":    {`intake: {route: {parentRefs: [{name: a, namespace: "a:s3cret@b", port: 443}]}}`, "intake.route.parentRefs[0].namespace: not the name of"},
		"a long host of intake":            {`intake: {route: {hostnames: [` + longName(254) + `]}}`, "intake.route.hostnames[0]: longer than 253 characters"},
		"a long host of web":               {`web: {route: {hostnames: [a.internal, "*.` + longName(252) + `"]}}`, "web.route.hostnames[1]: longer than 253 characters"},
		"intake's gateway in no namespace": {`intake: {route: {parentRefs: [{name: a, namespace: "", port: 443}]}}`, "intake.route.parentRefs[0].namespace: not the name of a namespace; leave it out"},
		"web's gateway in no namespace":    {`web: {route: {parentRefs: [{name: a, namespace: "", port: 443}]}}`, "web.route.parentRefs[0].namespace: not the name of a namespace; leave it out"},
		"a leaking namespace":              {`networkPolicy: {intake: {from: ["a:s3cret@b"]}}`, "networkPolicy.intake.from[0]: not the name of"},
		"a leaking pull policy":            {`image: {pullPolicy: s3cret}`, "/image/pullPolicy"},
		"a leaking alert":                  {`{metrics: {enabled: true}, prometheusRule: {enabled: true, without: [s3cret]}}`, "prometheusRule.without[0]: no alert has this name"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			objects, errs, err := render(t, c.extra, "minimal.yaml")
			if err == nil {
				t.Fatalf("rendered %d objects", len(objects))
			}
			if !strings.Contains(errs, c.says) {
				t.Errorf("says %s\nwant %q", errs, c.says)
			}
			if strings.Contains(errs, "s3cret") {
				t.Errorf("repeats the password: %s", errs)
			}
		})
	}
}

// Names that Kubernetes refuses: a reference to one can be accepted, and its
// pod never starts or its route joins no gateway.
func TestNamesRefused(t *testing.T) {
	t.Parallel()
	ref := func(role, fields string) string {
		return role + `: {route: {parentRefs: [{name: a, port: 443, ` + fields + `}]}}`
	}
	type refusal struct{ extra, says string }
	cases := map[string]refusal{
		"a pull Secret":               {`imagePullSecrets: [a..b]`, "imagePullSecrets[0]: not the name of"},
		"the database's Secret":       {`database: {existingSecret: a..b}`, "database.existingSecret: not the name of"},
		"the authority's ConfigMap":   {`trustedCA: {existingConfigMap: a..b}`, "trustedCA.existingConfigMap: not the name of"},
		"the client's Secret":         {`web: {clientSecret: {existingSecret: a..b}}`, "web.clientSecret.existingSecret: not the name of"},
		"a hyphen before a dot":       {`database: {existingSecret: a-.b}`, "database.existingSecret: not the name of"},
		"a hyphen after a dot":        {`database: {existingSecret: a.-b}`, "database.existingSecret: not the name of"},
		"a name of 254 characters":    {`database: {existingSecret: ` + longName(254) + `}`, "database.existingSecret: not the name of"},
		"the database's key":          {`database: {key: ..a}`, "database.key: not a key"},
		"the authority's key":         {`trustedCA: {key: ..}`, "trustedCA.key: not a key"},
		"the client's key":            {`web: {clientSecret: {key: .}}`, "web.clientSecret.key: not a key"},
		"a key of 254 characters":     {`database: {key: ` + longName(254) + `}`, "database.key: not a key"},
		"a key of 254 after a dot":    {`database: {key: .` + longName(253) + `}`, "database.key: not a key"},
		"a listener of 254":           {ref("web", `sectionName: `+longName(254)), "web.route.parentRefs[0].sectionName: not the name of"},
		"a kind of 64 characters":     {ref("web", `kind: `+strings.Repeat("G", 64)), "web.route.parentRefs[0].kind: not a kind"},
		"a kind with a dot":           {ref("web", `kind: a.b`), "web.route.parentRefs[0].kind: not a kind"},
		"a kind that starts by digit": {ref("web", `kind: 1a`), "web.route.parentRefs[0].kind: not a kind"},
		"a group in capitals":         {ref("web", `group: A.b`), "web.route.parentRefs[0].group: not a group"},
		"a group of 254 characters":   {ref("web", `group: `+longName(254)), "web.route.parentRefs[0].group: not a group"},
	}
	for _, role := range []string{"intake", "web"} {
		at := role + ".route.parentRefs[0]."
		cases[role+"'s gateway"] = refusal{role + `: {route: {parentRefs: [{name: a..b, port: 443}]}}`, at + "name: not the name of"}
		cases[role+"'s listener"] = refusal{ref(role, `sectionName: a..b`), at + "sectionName: not the name of"}
		cases[role+"'s empty listener"] = refusal{ref(role, `sectionName: ""`), at + "sectionName: not the name of a listener; leave it out"}
		cases[role+"'s empty kind"] = refusal{ref(role, `kind: ""`), at + "kind: not a kind of the API, such as Gateway; leave it out"}
		cases[role+"'s group"] = refusal{ref(role, `group: a..b`), at + "group: not a group"}
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			objects, errs, err := render(t, c.extra, "minimal.yaml")
			if err == nil {
				t.Fatalf("rendered %d objects", len(objects))
			}
			if !strings.Contains(errs, c.says) {
				t.Errorf("says %s\nwant %q", errs, c.says)
			}
		})
	}
}

// The longest names, and the empty group, which is that of a Service.
func TestNamesAccepted(t *testing.T) {
	t.Parallel()
	long, kind := longName(253), strings.Repeat("G", 63)
	refs := []any{
		object{"name": long, "sectionName": long, "group": long, "kind": kind},
		object{"name": "a.b-c", "port": 443, "group": "", "kind": "Service"},
	}
	for _, key := range []string{long, "." + longName(252), "a..b", "_"} {
		values, err := yaml.Marshal(object{
			"imagePullSecrets": []any{long},
			"database":         object{"existingSecret": long, "key": key},
			"intake":           object{"route": object{"parentRefs": refs}},
		})
		if err != nil {
			t.Fatal(err)
		}
		objects := mustRender(t, string(values), "full.yaml")
		want(t, "the gateways", at(t, find(t, objects, "HTTPRoute", "saravus-intake"), "spec", "parentRefs"), any(refs))
		pod := at(t, find(t, objects, "Deployment", "saravus-intake"), "spec", "template", "spec")
		want(t, "the pull Secrets", at(t, pod, "imagePullSecrets"), any([]any{object{"name": long}}))
		want(t, "the database's Secret", at(t, pod, "containers", 0, "env", 0, "valueFrom", "secretKeyRef"), any(object{"name": long, "key": key}))
	}
}

// Helm drops a value that is left blank, default included, so a blank one
// must be refused rather than read as off.
func TestBlankValues(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("../../charts/saravus/values.yaml")
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	var walk func(v object, path []string)
	walk = func(v object, path []string) {
		for key, below := range v {
			at := append(slices.Clone(path), key)
			// What a container may use is the operator's to leave open.
			if len(at) == 3 && at[1] == "resources" {
				continue
			}
			seen++
			extra := strings.Repeat("{", len(at)) + strings.Join(at, ": {") + ": " + strings.Repeat("}", len(at))
			t.Run(strings.Join(at, "."), func(t *testing.T) {
				t.Parallel()
				if objects, _, err := render(t, extra, "minimal.yaml"); err == nil {
					t.Errorf("%s renders %d objects", extra, len(objects))
				}
			})
			if m, ok := below.(object); ok {
				walk(m, at)
			}
		}
	}
	walk(parse(t, string(b)).(object), nil)
	if seen < 40 {
		t.Errorf("only %d values were tried", seen)
	}
}

// Patterns and queries that hold an address, an @ or a word such as token
// are not taken for credentials.
func TestConfigurationsAccepted(t *testing.T) {
	t.Parallel()
	example, err := os.ReadFile("../../docs/saravus.example.yaml")
	if err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]string{
		"the example":       string(example),
		"a pattern":         `ownership: {datasets: [{match: '^kafka://[^/@]+/([a-z]+)@', team: $1}]}`,
		"a query":           `metrics: {streams: {checkpointAge: 'max(up{instance="https://a.internal"}) @ end()'}}`,
		"Trino's users":     `relay: {users: {token: team-a, vault-secret: team-b}}`,
		"a document's mark": "# A comment.\n---\nhealth: {}\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			values, err := yaml.Marshal(object{"config": c, "web": object{"tokens": []any{object{"file": "idp-token", "audience": "a"}}}})
			if err != nil {
				t.Fatal(err)
			}
			want(t, "the file", at(t, find(t, mustRender(t, string(values), "minimal.yaml"), "ConfigMap", "saravus"), "data", "saravus.yaml"), any(c))
		})
	}
}

// Two releases in one namespace share no name, and a long name still fits.
func TestReleaseNames(t *testing.T) {
	t.Parallel()
	for release, prefix := range map[string]string{
		"lineage": "lineage-saravus",
		"abcdefghij-abcdefghij-abcdefghij-abcdefghij-abcdefghi": "abcdefghij-abcdefghij-abcdefghij-abcdefghi-saravus",
	} {
		cmd := exec.Command("./helm.sh", "template", release, "charts/saravus", "-f", "hack/chart/values/minimal.yaml")
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		seen := map[string]bool{}
		for doc := range strings.SplitSeq(string(out), "\n---\n") {
			if o, ok := parse(t, doc).(object); ok {
				name := at(t, o, "metadata", "name").(string)
				if !strings.HasPrefix(name, prefix) || len(name) > 63 {
					t.Errorf("%v is named %s", o["kind"], name)
				}
				seen[name] = true
			}
		}
		want(t, "names", slices.Sorted(maps.Keys(seen)), []string{prefix, prefix + "-intake", prefix + "-web"})
	}
}
