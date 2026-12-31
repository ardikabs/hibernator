{{- include "hibernator.apiVersion" }}
{{- include "hibernator.apiKind" }}

{{/*
Expand the name of the chart.
*/}}
{{- define "hibernator.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
*/}}
{{- define "hibernator.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{/*
Create chart name and version as used by the chart label.
*/}}
{{- define "hibernator.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Common labels
*/}}
{{- define "hibernator.labels" -}}
helm.sh/chart: {{ include "hibernator.chart" . }}
{{ include "hibernator.selectorLabels" . }}
app.kubernetes.io/part-of: hibernator
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- with .Values.labels }}
{{ toYaml . }}
{{- end }}
{{- end }}

{{/*
Selector labels
*/}}
{{- define "hibernator.selectorLabels" -}}
app.kubernetes.io/name: {{ include "hibernator.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{/*
Create the name of the service account to use
*/}}
{{- define "hibernator.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "hibernator.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{/*
Create the name of the runner service account to use
*/}}
{{- define "hibernator.runnerServiceAccountName" -}}
{{- if .Values.runnerServiceAccount.create }}
{{- default "hibernator-runner" .Values.runnerServiceAccount.name }}
{{- else }}
{{- default "hibernator-runner" .Values.runnerServiceAccount.name }}
{{- end }}
{{- end }}

{{/*
Create the fully qualified name for the API server component
*/}}
{{- define "hibernator.apiServer.fullname" -}}
{{- printf "%s-apiserver" (include "hibernator.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}


{{/*
Create the fully qualified name for the Web UI component
*/}}
{{- define "hibernator.ui.fullname" -}}
{{- printf "%s-ui" (include "hibernator.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create the fully qualified name for the optional bundled Valkey component
*/}}
{{- define "hibernator.valkey.fullname" -}}
{{- printf "%s-valkey" (include "hibernator.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Name of the Secret holding ACL credentials for the bundled Valkey Deployment
*/}}
{{- define "hibernator.valkey.authSecretName" -}}
{{- $valkey := .Values.valkey | default dict }}
{{- $deploy := $valkey.deployment | default dict }}
{{- $auth := $deploy.auth | default dict }}
{{- if $auth.existingSecret }}
{{- $auth.existingSecret }}
{{- else }}
{{- printf "%s-auth" (include "hibernator.valkey.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}

{{/*
Name of the ServiceAccount the Web UI runs as. It is the one identity hibernator-api trusts to
name end users, so it must be a dedicated ServiceAccount rather than "default".
*/}}
{{- define "hibernator.ui.serviceAccountName" -}}
{{- if .Values.ui.serviceAccount.create }}
{{- default (include "hibernator.ui.fullname" .) .Values.ui.serviceAccount.name }}
{{- else }}
{{- required "ui.serviceAccount.name is required when ui.serviceAccount.create is false" .Values.ui.serviceAccount.name }}
{{- end }}
{{- end }}

{{/*
Namespace of the ServiceAccount hibernator-api trusts to act for end users.
*/}}
{{- define "hibernator.apiServer.trustedSANamespace" -}}
{{- default .Release.Namespace .Values.apiServer.auth.trustedServiceAccount.namespace }}
{{- end }}

{{/*
Name of the ServiceAccount hibernator-api trusts to act for end users:
the explicit value, else this chart's Web UI ServiceAccount.
*/}}
{{- define "hibernator.apiServer.trustedSAName" -}}
{{- if .Values.apiServer.auth.trustedServiceAccount.name }}
{{- .Values.apiServer.auth.trustedServiceAccount.name }}
{{- else if .Values.ui.enabled }}
{{- include "hibernator.ui.serviceAccountName" . }}
{{- else }}
{{- fail "hibernator-api needs a trusted UI ServiceAccount: enable ui, or set apiServer.auth.trustedServiceAccount.name (and .namespace) to the ServiceAccount of an externally deployed UI" }}
{{- end }}
{{- end }}

{{/*
Create the name of the Casbin RBAC policy ConfigMap
*/}}
{{- define "hibernator.rbacConfigMapName" -}}
{{- default "hibernator-rbac-cm" .Values.apiServer.rbacPolicy.configMapName }}
{{- end }}

{{/*
Get webhook CA bundle from Secret or use provided value
*/}}
{{- define "hibernator.webhook.caBundle" -}}
{{- if .Values.webhook.certManager.enabled -}}
{{- /* cert-manager will inject the CA bundle automatically */ -}}
{{- else -}}
{{- $secret := lookup "v1" "Secret" .Release.Namespace .Values.webhook.certs.secretName -}}
{{- if $secret -}}
{{- /* Use ca from the generated Secret */ -}}
{{- index $secret.data "ca" | default "" -}}
{{- else -}}
{{- /* Fallback to manually provided CA bundle (if any) */ -}}
{{- .Values.webhook.certs.caBundle | default "" | b64enc -}}
{{- end -}}
{{- end -}}
{{- end -}}
