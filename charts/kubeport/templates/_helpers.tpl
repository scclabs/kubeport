{{- /*
Copyright 2026 The scclabs Authors.
Licensed under the Apache License, Version 2.0 (the "License");
*/ -}}
{{- define "kubeport.labels" -}}
app.kubernetes.io/name: kubeport
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: kubeport
{{- end -}}

{{- /* accountsNamespace returns the configured workspace accounts namespace. */ -}}
{{- define "kubeport.accountsNamespace" -}}
{{- if and .Values.workspaceIdentity .Values.workspaceIdentity.accountsNamespace -}}
{{- .Values.workspaceIdentity.accountsNamespace -}}
{{- else -}}
workspace-accounts
{{- end -}}
{{- end -}}

{{- /* managersNamespace returns the configured workspace managers namespace. */ -}}
{{- define "kubeport.managersNamespace" -}}
{{- if and .Values.workspaceIdentity .Values.workspaceIdentity.managersNamespace -}}
{{- .Values.workspaceIdentity.managersNamespace -}}
{{- else -}}
workspace-managers
{{- end -}}
{{- end -}}
