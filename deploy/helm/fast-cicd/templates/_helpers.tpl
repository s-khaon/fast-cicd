# SPDX-License-Identifier: Apache-2.0
{{- define "fast-cicd.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "fast-cicd.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- $name := default .Chart.Name .Values.nameOverride -}}
{{- if contains $name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{- define "fast-cicd.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "fast-cicd.labels" -}}
helm.sh/chart: {{ include "fast-cicd.chart" . }}
{{ include "fast-cicd.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: fast-cicd
{{- end -}}

{{- define "fast-cicd.selectorLabels" -}}
app.kubernetes.io/name: {{ include "fast-cicd.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end -}}

{{- define "fast-cicd.serviceAccountName" -}}
{{- if .Values.serviceAccount.create -}}
{{- default (include "fast-cicd.fullname" .) .Values.serviceAccount.name -}}
{{- else -}}
{{- default "default" .Values.serviceAccount.name -}}
{{- end -}}
{{- end -}}

{{- define "fast-cicd.selfDispatchServiceAccountName" -}}
{{- printf "%s-self-dispatch" (include "fast-cicd.selfLiteDeployment" .) -}}
{{- end -}}

{{- define "fast-cicd.selfUpgraderServiceAccountName" -}}
{{- printf "%s-self-upgrader" (include "fast-cicd.selfLiteDeployment" .) -}}
{{- end -}}

{{- define "fast-cicd.selfLiteNamespace" -}}
{{- default .Release.Namespace .Values.selfManagement.lite.namespace -}}
{{- end -}}

{{- define "fast-cicd.selfLiteDeployment" -}}
{{- default (include "fast-cicd.fullname" .) .Values.selfManagement.lite.deployment -}}
{{- end -}}

{{- define "fast-cicd.image" -}}
{{- printf "%s:%s" .Values.image.repository (default .Chart.AppVersion .Values.image.tag) -}}
{{- end -}}

{{- define "fast-cicd.postgresName" -}}
{{- printf "%s-postgres" (include "fast-cicd.fullname" .) -}}
{{- end -}}

{{- define "fast-cicd.secretName" -}}
{{- if .Values.secrets.existingSecret -}}
{{- .Values.secrets.existingSecret -}}
{{- else -}}
{{- printf "%s-app" (include "fast-cicd.fullname" .) -}}
{{- end -}}
{{- end -}}
