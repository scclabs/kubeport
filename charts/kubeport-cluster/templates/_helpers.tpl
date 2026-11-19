{{- /*
Copyright 2026 The scclabs Authors.
Licensed under the Apache License, Version 2.0 (the "License");
*/ -}}
{{- define "kubeport-cluster.image" -}}
{{- $tag := .Values.image.tag | default .Chart.AppVersion -}}
{{- printf "%s/%s:%s" .Values.image.registry .name $tag -}}
{{- end -}}

{{- define "kubeport-cluster.labels" -}}
app.kubernetes.io/name: kubeport
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: kubeport
{{- end -}}

{{- define "kubeport-cluster.serviceAccountName" -}}
{{- if .Values.serviceAccount.name -}}
{{ .Values.serviceAccount.name }}
{{- else -}}
{{ printf "%s-kubeport" .Release.Name | trunc 63 | trimSuffix "-" }}
{{- end -}}
{{- end -}}

{{- /* enabledModules renders the comma-separated module list passed to the
       operators through the KP_MODULES environment variable. */ -}}
{{- define "kubeport-cluster.enabledModules" -}}
{{- $on := list -}}
{{- range $name, $enabled := .Values.modules -}}
{{- if $enabled -}}{{- $on = append $on $name -}}{{- end -}}
{{- end -}}
{{- join "," $on -}}
{{- end -}}
