{{/*
Copyright The saravus Authors
SPDX-License-Identifier: Apache-2.0
*/}}

{{/* The prefix of every name, short enough for a role after it. */}}
{{- define "saravus.fullname" -}}
{{- if contains "saravus" .Release.Name -}}
{{- .Release.Name | trunc 50 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-saravus" (.Release.Name | trunc 42 | trimSuffix "-") -}}
{{- end -}}
{{- end -}}

{{/* What selects the pods of a role; takes (list $ role). */}}
{{- define "saravus.selector" -}}
{{- $root := index . 0 -}}
app.kubernetes.io/name: saravus
app.kubernetes.io/instance: {{ $root.Release.Name | quote }}
app.kubernetes.io/component: {{ index . 1 }}
{{- end -}}

{{/* The labels of an object; takes (list $ role), or (list $) for both. */}}
{{- define "saravus.labels" -}}
{{- $root := index . 0 -}}
{{- if eq (len .) 2 -}}
{{ include "saravus.selector" . }}
{{- else -}}
app.kubernetes.io/name: saravus
app.kubernetes.io/instance: {{ $root.Release.Name | quote }}
{{- end }}
app.kubernetes.io/version: {{ $root.Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ $root.Release.Service | quote }}
helm.sh/chart: {{ printf "saravus-%s" ($root.Chart.Version | replace "+" "_") | trunc 63 | trimSuffix "-" | quote }}
{{- end -}}

{{- define "saravus.image" -}}
{{- $i := .Values.image -}}
{{- if $i.digest -}}
{{- printf "%s@%s" $i.repository $i.digest -}}
{{- else if $i.tag -}}
{{- printf "%s:%s" $i.repository $i.tag -}}
{{- else if eq .Chart.AppVersion "0.0.0" -}}
{{- fail "image.tag: this chart comes from the source, which names no image; set image.tag or image.digest" -}}
{{- else -}}
{{- printf "%s:%s" $i.repository .Chart.AppVersion -}}
{{- end -}}
{{- end -}}

{{/* Every pod of the namespaces in a list, for a network policy. */}}
{{- define "saravus.namespaces" -}}
- namespaceSelector:
    matchExpressions:
      - key: kubernetes.io/metadata.name
        operator: In
        values: {{ . | toJson }}
{{- end -}}
