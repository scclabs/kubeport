{{- /* Copyright 2026 The scclabs Authors. Licensed under the Apache License, Version 2.0. */ -}}
{{- define "kubeport-hub.image" -}}
{{- printf "%s/%s:%s" .Values.image.registry .name (.Values.image.tag | default .Chart.AppVersion) -}}
{{- end -}}
{{- define "kubeport-hub.labels" -}}
app.kubernetes.io/name: kubeport-hub
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: kubeport
{{- end -}}
{{- define "kubeport-hub.sa" -}}
{{- .Values.serviceAccount.name | default (printf "%s-kp-hub" .Release.Name | trunc 63 | trimSuffix "-") -}}
{{- end -}}
