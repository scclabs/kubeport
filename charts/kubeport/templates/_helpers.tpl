{{- /*
Copyright 2026 The scclabs Authors.
Licensed under the Apache License, Version 2.0 (the "License");
*/ -}}
{{- define "kubeport.image" -}}
{{- $repo := .Values.image.repository | default "ghcr.io/scclabs/kubeport" -}}
{{- $tag := .tag | default .Values.image.tag | default .Chart.AppVersion -}}
{{- printf "%s:%s" $repo $tag -}}
{{- end -}}

{{- define "kubeport.labels" -}}
app.kubernetes.io/name: kubeport
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: kubeport
{{- end -}}

{{- /* accountsNamespace returns the configured workspace accounts namespace. */ -}}
{{- define "kubeport.accountsNamespace" -}}
{{- if and .Values.api .Values.api.workspaceIdentity .Values.api.workspaceIdentity.accountsNamespace -}}
{{- .Values.api.workspaceIdentity.accountsNamespace -}}
{{- else -}}
workspace-accounts
{{- end -}}
{{- end -}}

{{- /* managersNamespace returns the configured workspace managers namespace. */ -}}
{{- define "kubeport.managersNamespace" -}}
{{- if and .Values.api .Values.api.workspaceIdentity .Values.api.workspaceIdentity.managersNamespace -}}
{{- .Values.api.workspaceIdentity.managersNamespace -}}
{{- else -}}
workspace-managers
{{- end -}}
{{- end -}}

{{- /* apiserverURL returns the in-cluster service URL for kp-apiserver when api.enabled is true. */ -}}
{{- define "kubeport.apiserverURL" -}}
{{- if .Values.api.enabled -}}
{{- $apiName := printf "%s-kp-apiserver" .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- $port := 8080 -}}
{{- if and (hasKey .Values.api "service") (kindIs "map" .Values.api.service) (.Values.api.service.port) -}}
{{- $port = .Values.api.service.port -}}
{{- end -}}
{{- printf "http://%s.%s.svc:%d" $apiName .Release.Namespace (int $port) -}}
{{- end -}}
{{- end -}}
