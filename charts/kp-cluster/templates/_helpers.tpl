{{- /*
Copyright 2026 The scclabs Authors.
Licensed under the Apache License, Version 2.0 (the "License");
*/ -}}
{{- define "kp-cluster.image" -}}
{{- $tag := .Values.image.tag | default .Chart.AppVersion -}}
{{- printf "%s/%s:%s" .Values.image.registry .name $tag -}}
{{- end -}}

{{- define "kp-cluster.labels" -}}
app.kubernetes.io/name: kubeport
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: kubeport
{{- end -}}

{{- define "kp-cluster.serviceAccountName" -}}
{{- if .Values.serviceAccount.name -}}
{{ .Values.serviceAccount.name }}
{{- else -}}
{{ printf "%s-kubeport" .Release.Name | trunc 63 | trimSuffix "-" }}
{{- end -}}
{{- end -}}

{{- /* enabledModules renders the comma-separated module list passed to the
       operators through the KP_MODULES environment variable.

       Two spellings are accepted because both are natural to write:
         --set modules.train=false     the chart's own table
         --set train.enabled=false     the per-module block, as documented
       The block wins, so a cluster can start from the table's defaults and
       switch single modules off. */ -}}
{{- define "kp-cluster.enabledModules" -}}
{{- $on := list -}}
{{- $root := . -}}
{{- range $name, $enabled := .Values.modules -}}
{{- $flag := $enabled -}}
{{- if hasKey $root.Values $name -}}
{{- $block := index $root.Values $name -}}
{{- if and (kindIs "map" $block) (hasKey $block "enabled") -}}
{{- $flag = $block.enabled -}}
{{- end -}}
{{- end -}}
{{- if $flag -}}{{- $on = append $on $name -}}{{- end -}}
{{- end -}}
{{- join "," $on -}}
{{- end -}}

{{- /* moduleEnabled reports whether one module is on, using the same two
       spellings as enabledModules. */ -}}
{{- define "kp-cluster.moduleEnabled" -}}
{{- $name := .name -}}
{{- $root := .root -}}
{{- $flag := index $root.Values.modules $name | default false -}}
{{- if hasKey $root.Values $name -}}
{{- $block := index $root.Values $name -}}
{{- if and (kindIs "map" $block) (hasKey $block "enabled") -}}
{{- $flag = $block.enabled -}}
{{- end -}}
{{- end -}}
{{- if $flag -}}true{{- end -}}
{{- end -}}
