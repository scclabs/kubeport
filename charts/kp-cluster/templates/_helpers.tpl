{{- /*
Copyright 2026 The scclabs Authors.
Licensed under the Apache License, Version 2.0 (the "License");
*/ -}}
{{- define "kp-cluster.image" -}}
{{- $tag := .tag | default .Values.image.tag | default .Chart.AppVersion -}}
{{- printf "%s/%s:%s" .Values.image.registry .name $tag -}}
{{- end -}}

{{- /*
The image-helper tag. It is the same tag as the operators on purpose: the
helper's result contract (one JSON line on stdout) is read by this module's
reconciler, so a helper from another release is a status field that quietly
changes shape. A build pod running :latest against a pinned control plane is
exactly that failure.
*/ -}}
{{- define "kp-cluster.helperImage" -}}
{{- $tag := .Values.image.tag | default .Chart.AppVersion -}}
{{- printf "%s/image-helper:%s" .Values.image.registry $tag -}}
{{- end -}}

{{- /* Resolve the kp-devbox-init image used to bootstrap DevBox OverlayFS roots. */ -}}
{{- define "kp-cluster.devboxInitImage" -}}
{{- if .Values.image.devboxInitImage -}}
{{- .Values.image.devboxInitImage -}}
{{- else -}}
{{- $tag := .Values.image.tag | default .Chart.AppVersion -}}
{{- printf "%s/kp-devbox-init:%s" .Values.image.registry $tag -}}
{{- end -}}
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

{{- /* probesServe reports whether the operator serves its health endpoints.

       A `:0` health address is the operators' documented way to say "no
       probe server at all": controller-runtime opens no listener, so the
       kubelet's liveness probe gets "connection refused" and kills the
       container on a loop. The chart must therefore drop the probes and the
       whole deployment is meant to be judged by its readiness gate alone,
       which is what hack/e2e/run.sh relies on when it sets healthAddr=:0.
       Emitting a probe against a port nothing listens on is a 15-second
       crash loop, not a health check. */ -}}
{{- define "kp-cluster.probesServe" -}}
{{- $addr := .Values.operator.healthAddr | default "" | toString -}}
{{- $port := $addr | splitList ":" | last -}}
{{- if and (ne $addr "") (ne $port "0") -}}true{{- end -}}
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

{{- /* metricsPort extracts the numeric port from operator.metricsAddr, or empty when disabled (:0 / 0 / ""). */ -}}
{{- define "kp-cluster.metricsPort" -}}
{{- $addr := .Values.operator.metricsAddr | default "" | toString -}}
{{- $port := $addr | splitList ":" | last -}}
{{- if and (ne $addr "") (ne $port "") (ne $port "0") -}}{{ $port | int }}{{- end -}}
{{- end -}}

{{- /* healthPort extracts the numeric port from operator.healthAddr, or empty when disabled (:0 / 0 / ""). */ -}}
{{- define "kp-cluster.healthPort" -}}
{{- $addr := .Values.operator.healthAddr | default "" | toString -}}
{{- $port := $addr | splitList ":" | last -}}
{{- if and (ne $addr "") (ne $port "") (ne $port "0") -}}{{ $port | int }}{{- end -}}
{{- end -}}

{{- /* apiserverURL returns the in-cluster service URL for kp-apiserver when api.enabled is true. */ -}}
{{- define "kp-cluster.apiserverURL" -}}
{{- if .Values.api.enabled -}}
{{- $apiName := printf "%s-kp-apiserver" .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- $port := 8080 -}}
{{- if and (hasKey .Values.api "service") (kindIs "map" .Values.api.service) (.Values.api.service.port) -}}
{{- $port = .Values.api.service.port -}}
{{- end -}}
{{- printf "http://%s.%s.svc:%d" $apiName .Release.Namespace (int $port) -}}
{{- end -}}
{{- end -}}
