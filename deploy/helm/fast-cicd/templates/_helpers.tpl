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

{{- define "fast-cicd.selfLite" -}}
{{- $self := .Values.selfManagement | default dict -}}
{{- $lite := $self.lite | default dict -}}
{{- $jobPolicy := $lite.jobPolicy | default dict -}}
{{- dict
      "enabled" (default false $lite.enabled)
      "namespace" (default "" $lite.namespace)
      "deployment" (default "" $lite.deployment)
      "repository" (default "" $lite.repository)
      "timeout" (default "20m" $lite.timeout)
      "jobPolicyEnabled" (default false $jobPolicy.enabled) | toYaml -}}
{{- end -}}

{{- define "fast-cicd.selfLiteNamespace" -}}
{{- $lite := include "fast-cicd.selfLite" . | fromYaml -}}
{{- default .Release.Namespace $lite.namespace -}}
{{- end -}}

{{- define "fast-cicd.validateSelfLite" -}}
{{- $lite := include "fast-cicd.selfLite" . | fromYaml -}}
{{- if $lite.enabled -}}
{{- $ns := $lite.namespace -}}
{{- if and $ns (ne $ns .Release.Namespace) -}}
{{- fail (printf "selfManagement.lite.namespace=%s must be empty or equal to the install namespace %s (P1-lite only supports same-namespace)" $ns .Release.Namespace) -}}
{{- end -}}
{{- $dep := $lite.deployment -}}
{{- if and $dep (ne $dep (include "fast-cicd.fullname" .)) -}}
{{- fail (printf "selfManagement.lite.deployment=%s must be empty or equal to the actual Deployment name %s (P1-lite only supports the chart Deployment)" $dep (include "fast-cicd.fullname" .)) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{- define "fast-cicd.selfLiteDeployment" -}}
{{- $lite := include "fast-cicd.selfLite" . | fromYaml -}}
{{- default (include "fast-cicd.fullname" .) $lite.deployment -}}
{{- end -}}

{{/* release 流水线推送的镜像 tag 带 v 前缀（vX.Y.Z），chart 未显式设置 tag 时与之保持一致。 */}}
{{- define "fast-cicd.imageTag" -}}
{{- $app := .Chart.AppVersion | toString -}}
{{- if hasPrefix "v" $app -}}
{{- $app -}}
{{- else -}}
{{- printf "v%s" $app -}}
{{- end -}}
{{- end -}}

{{- define "fast-cicd.image" -}}
{{- printf "%s:%s" .Values.image.repository (default (include "fast-cicd.imageTag" .) .Values.image.tag) -}}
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
