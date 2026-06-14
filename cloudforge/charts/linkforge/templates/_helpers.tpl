{{/*
Common helpers for the LinkForge chart: names and labels.
*/}}

{{/* Base name, honoring nameOverride. */}}
{{- define "linkforge.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/*
Fully qualified app name. We deliberately keep this as the release-agnostic
"linkforge" by default so in-cluster DNS names (e.g. linkforge-api) are stable
and match the nginx upstream and Prometheus scrape config.
*/}}
{{- define "linkforge.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- include "linkforge.name" . -}}
{{- end -}}
{{- end -}}

{{/* Chart name and version label value. */}}
{{- define "linkforge.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* Common labels applied to every object. */}}
{{- define "linkforge.labels" -}}
helm.sh/chart: {{ include "linkforge.chart" . }}
app.kubernetes.io/name: {{ include "linkforge.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: linkforge
{{- end -}}

{{/*
Per-component selector labels. Call with a dict carrying the root context and a
component, e.g. (dict "ctx" . "component" "api").
*/}}
{{- define "linkforge.selectorLabels" -}}
app.kubernetes.io/name: {{ include "linkforge.name" .ctx }}
app.kubernetes.io/instance: {{ .ctx.Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end -}}

{{/* Component object name, e.g. linkforge-api. */}}
{{- define "linkforge.componentName" -}}
{{- printf "%s-%s" (include "linkforge.fullname" .ctx) .component | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* Name of the credentials Secret. */}}
{{- define "linkforge.secretName" -}}
{{- printf "%s-db" (include "linkforge.fullname" .) -}}
{{- end -}}

{{/* Name of the non-secret ConfigMap. */}}
{{- define "linkforge.configName" -}}
{{- printf "%s-config" (include "linkforge.fullname" .) -}}
{{- end -}}
