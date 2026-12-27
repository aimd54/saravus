{{/*
Copyright The saravus Authors
SPDX-License-Identifier: Apache-2.0

No message here repeats a value, since one may hold a password put in the
wrong place.
*/}}

{{/* Refuses a value that does not match; takes (list value path pattern what). */}}
{{- define "saravus.matches" -}}
{{- if not (regexMatch (index . 2) (index . 0)) -}}
{{- fail (printf "%s: not %s" (index . 1) (index . 3)) -}}
{{- end -}}
{{- end -}}

{{/* The same, for what Kubernetes holds to 253 characters. */}}
{{- define "saravus.limited" -}}
{{- if gt (len (index . 0)) 253 -}}
{{- fail (printf "%s: not %s" (index . 1) (index . 3)) -}}
{{- end -}}
{{- include "saravus.matches" . -}}
{{- end -}}

{{/*
Refuses what looks like a secret in the parsed configuration; takes (list
value path key). A check for common mistakes: it cannot know every secret.
*/}}
{{- define "saravus.secretless" -}}
{{- $value := index . 0 -}}
{{- $path := index . 1 -}}
{{- $key := index . 2 -}}
{{- $credentials := "a URL with credentials, and the configuration goes into a ConfigMap" -}}
{{- if kindIs "map" $value -}}
{{- range $name, $below := $value -}}
{{- if regexMatch `://.*@` $name -}}
{{- fail (printf "config: a key holds %s" $credentials) -}}
{{- end -}}
{{- $at := ternary $name (printf "%s.%s" $path $name) (eq $path "") -}}
{{- /* Under users, the names are people's and services'. */ -}}
{{- if and $below (ne $key "users") (regexMatch `(?i)(password|passwd|secret|token|api_?key|credentials?|private_?key)$` $name) -}}
{{- fail (printf "config: %s looks like a secret, and the configuration goes into a ConfigMap; a setting for one ends in File and names a mounted file" $at) -}}
{{- end -}}
{{- include "saravus.secretless" (list $below $at $name) -}}
{{- end -}}
{{- else if kindIs "slice" $value -}}
{{- range $i, $below := $value -}}
{{- include "saravus.secretless" (list $below (printf "%s[%d]" $path $i) $key) -}}
{{- end -}}
{{- else if and (kindIs "string" $value) (ne $key "match") -}}
{{- $address := and (regexMatch `(?i)(url|issuer|target)$` $key) (regexMatch `(?s)://.*@` $value) -}}
{{- if or $address (regexMatch `://[^/?#@\s]*@` $value) (regexMatch `(?i)[?&;](password|passwd|secret|client_secret|token|access_token|api_?key)=` $value) -}}
{{- fail (printf "config: %s holds %s" $path $credentials) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/* Refuses names that are not names, so that no value adds YAML. */}}
{{- define "saravus.names" -}}
{{- $v := .Values -}}
{{- $name := `^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$` -}}
{{- $label := `^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$` -}}
{{- $key := `^\.?[A-Za-z0-9_-][A-Za-z0-9._-]*$` -}}
{{- include "saravus.matches" (list $v.image.repository "image.repository" `^[a-z0-9][a-z0-9.-]*(:[0-9]+)?(/[a-z0-9][a-z0-9._-]*)*$` "a repository, such as registry.internal/saravus") -}}
{{- with $v.image.tag -}}
{{- include "saravus.matches" (list . "image.tag" `^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$` "a tag") -}}
{{- end -}}
{{- with $v.image.digest -}}
{{- include "saravus.matches" (list . "image.digest" `^sha256:[a-f0-9]{64}$` "sha256: and 64 hexadecimal digits") -}}
{{- end -}}
{{- range $i, $secret := $v.imagePullSecrets -}}
{{- include "saravus.limited" (list $secret (printf "imagePullSecrets[%d]" $i) $name "the name of a Secret") -}}
{{- end -}}
{{- with $v.database.existingSecret -}}
{{- include "saravus.limited" (list . "database.existingSecret" $name "the name of a Secret; the database URL goes into the Secret itself") -}}
{{- end -}}
{{- include "saravus.limited" (list $v.database.key "database.key" $key "a key of a Secret") -}}
{{- with $v.trustedCA.existingConfigMap -}}
{{- include "saravus.limited" (list . "trustedCA.existingConfigMap" $name "the name of a ConfigMap") -}}
{{- end -}}
{{- include "saravus.limited" (list $v.trustedCA.key "trustedCA.key" $key "a key of a ConfigMap") -}}
{{- with $v.web.clientSecret.existingSecret -}}
{{- include "saravus.limited" (list . "web.clientSecret.existingSecret" $name "the name of a Secret") -}}
{{- end -}}
{{- include "saravus.limited" (list $v.web.clientSecret.key "web.clientSecret.key" $key "a key of a Secret") -}}
{{- range $i, $token := $v.web.tokens -}}
{{- include "saravus.matches" (list $token.file (printf "web.tokens[%d].file" $i) `^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$` "a file name") -}}
{{- if not (regexMatch `^\S+$` $token.audience) -}}
{{- fail (printf "web.tokens[%d].audience: empty or with a space" $i) -}}
{{- end -}}
{{- end -}}
{{- range $role := list "intake" "web" -}}
{{- $route := (index $v $role).route -}}
{{- range $i, $ref := $route.parentRefs -}}
{{- $at := printf "%s.route.parentRefs[%d]" $role $i -}}
{{- include "saravus.limited" (list $ref.name (printf "%s.name" $at) $name "the name of a gateway") -}}
{{- /* Each of these can be left out, and the API refuses an empty one. */ -}}
{{- if not (kindIs "invalid" $ref.namespace) -}}
{{- include "saravus.matches" (list $ref.namespace (printf "%s.namespace" $at) $label "the name of a namespace; leave it out for the release's own") -}}
{{- end -}}
{{- if not (kindIs "invalid" $ref.sectionName) -}}
{{- include "saravus.limited" (list $ref.sectionName (printf "%s.sectionName" $at) $name "the name of a listener; leave it out to name a port alone") -}}
{{- end -}}
{{- if not (kindIs "invalid" $ref.kind) -}}
{{- include "saravus.matches" (list $ref.kind (printf "%s.kind" $at) `^[A-Za-z]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$` "a kind of the API, such as Gateway; leave it out for that one") -}}
{{- end -}}
{{- /* The empty group is that of a Service. */ -}}
{{- with $ref.group -}}
{{- include "saravus.limited" (list . (printf "%s.group" $at) $name "a group of the API") -}}
{{- end -}}
{{- end -}}
{{- range $i, $host := $route.hostnames -}}
{{- include "saravus.matches" (list $host (printf "%s.route.hostnames[%d]" $role $i) `^(\*\.)?[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$` "a host name") -}}
{{- if gt (len $host) 253 -}}
{{- fail (printf "%s.route.hostnames[%d]: longer than 253 characters" $role $i) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- range $who := list "intake" "web" "metrics" -}}
{{- range $i, $namespace := (index $v.networkPolicy $who).from -}}
{{- include "saravus.matches" (list $namespace (printf "networkPolicy.%s.from[%d]" $who $i) $label "the name of a namespace") -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
Refuses values that cannot work or would expose something. It gives the
checked configuration back as JSON.
*/}}
{{- define "saravus.config" -}}
{{- $v := .Values -}}
{{- /* Helm drops a blank value and its default with it, and the schema can
be skipped. */ -}}
{{- if not (kindIs "bool" (dig "enabled" "" ($v.networkPolicy | default dict))) -}}
{{- fail "networkPolicy.enabled: must be true or false, and blank is neither" -}}
{{- end -}}
{{- include "saravus.names" . -}}
{{- if not (trim $v.config) -}}
{{- fail "config: required, the whole configuration file as text; --set-file config=saravus.yaml reads one" -}}
{{- end -}}
{{- if regexMatch `://[^/?#@\s\["']+@` $v.config -}}
{{- fail "config: it holds a URL with credentials, and it goes into a ConfigMap; the database URL goes into the Secret that database.existingSecret names" -}}
{{- end -}}
{{- $body := regexReplaceAll `^(?:[ \t]*(?:#[^\n]*)?\r?\n)*---[^\n]*\n` $v.config "" -}}
{{- if regexMatch `(?m)^---(\s|$)` $body -}}
{{- fail "config: it holds more than one document, and only the first would be read" -}}
{{- end -}}
{{- $config := fromYaml $v.config -}}
{{- if hasKey $config "Error" -}}
{{- fail (printf "config: not a YAML mapping (%s)" (regexFind `line [0-9]+` $config.Error | default "no line is named")) -}}
{{- end -}}
{{- include "saravus.secretless" (list $config "" "") -}}
{{- if not $v.database.existingSecret -}}
{{- fail "database.existingSecret: required, the name of a Secret that holds the Postgres URL under the key database.key" -}}
{{- end -}}
{{- if and $v.web.route.enabled (not $config.login) -}}
{{- fail "web.route.enabled: refused, because the configuration has no login, and web would show every team's names to whoever reaches the gateway; add a login section to config" -}}
{{- end -}}
{{- range $role := list "intake" "web" -}}
{{- $route := (index $v $role).route -}}
{{- if $route.enabled -}}
{{- if or (not $route.parentRefs) (not $route.hostnames) -}}
{{- fail (printf "%s.route: enabled without parentRefs and hostnames, so it would lead nowhere or take every host of the gateway" $role) -}}
{{- end -}}
{{- range $i, $ref := $route.parentRefs -}}
{{- if not (or $ref.sectionName $ref.port) -}}
{{- fail (printf "%s.route.parentRefs[%d]: names no listener, so the route would also join one without TLS; set sectionName or port" $role $i) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- if and $v.prometheusRule.enabled (not $v.metrics.enabled) -}}
{{- fail "prometheusRule.enabled: needs metrics.enabled, or its alerts would fire for want of metrics" -}}
{{- end -}}
{{- $mounted := list -}}
{{- range $v.web.tokens -}}
{{- $mounted = append $mounted .file -}}
{{- end -}}
{{- if $v.web.clientSecret.existingSecret -}}
{{- $mounted = append $mounted "client-secret" -}}
{{- end -}}
{{- if ne (len $mounted) (len (uniq $mounted)) -}}
{{- fail "web.tokens: two entries have one file name, or one has that of web.clientSecret, client-secret" -}}
{{- end -}}
{{- range $at := list (list "login" "assertionFile") (list "login" "clientSecretFile") (list "metrics" "tokenFile") (list "catalog" "tokenFile") -}}
{{- $section := index $config (index $at 0) -}}
{{- if kindIs "map" $section -}}
{{- with index $section (index $at 1) -}}
{{- $file := toString . -}}
{{- $name := trimPrefix "/var/run/secrets/saravus/" $file -}}
{{- if or (eq $name $file) (not (has $name $mounted)) -}}
{{- fail (printf "config: %s names a file that is not mounted in web; web.tokens and web.clientSecret mount files in /var/run/secrets/saravus" (join "." $at)) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- $config | toJson -}}
{{- end -}}
