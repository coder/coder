{{/*
Service account to merge into the libcoder template
*/}}
{{- define "coder.serviceaccount" -}}
{{- end -}}

{{/*
Component annotation for pod metadata.
*/}}
{{- define "coder.componentAnnotation" -}}
{{- if .Values.coder.workspaceProxy -}}
app.kubernetes.io/component: wsproxy
{{- else -}}
app.kubernetes.io/component: coderd
{{- end -}}
{{- end }}

{{/*
Deployment to merge into the libcoder template
*/}}
{{- define "coder.deployment" -}}
spec:
  template:
    spec:
      terminationGracePeriodSeconds: {{ .Values.coder.terminationGracePeriodSeconds }}
      containers:
      -
{{ include "libcoder.containerspec" (list . "coder.containerspec") | indent 8}}

{{- end -}}

{{/*
ContainerSpec for the Coder container of the Coder deployment
*/}}
{{- define "coder.containerspec" -}}
args:
{{- if .Values.coder.commandArgs }}
  {{- toYaml .Values.coder.commandArgs | nindent 12 }}
{{- else }}
  {{- if .Values.coder.workspaceProxy }}
- wsproxy
  {{- end }}
- server
{{- end }}
{{- if .Values.coder.envFrom }}
envFrom:
{{- with .Values.coder.envFrom }}
{{ toYaml . }}
{{- end }}
{{- end }}
env:
- name: CODER_HTTP_ADDRESS
  value: {{ if .Values.coder.singleStackIPv6 }}"[::]:8080"{{ else }}"0.0.0.0:8080"{{ end }}
{{- $hasPrometheusAddress := false }}
{{- $hasPprofAddress := false }}
{{- range .Values.coder.env }}
{{- if eq .name "CODER_PROMETHEUS_ADDRESS" }}
{{- $hasPrometheusAddress = true }}
{{- end }}
{{- if eq .name "CODER_PPROF_ADDRESS" }}
{{- $hasPprofAddress = true }}
{{- end }}
{{- end }}
{{- if not $hasPrometheusAddress }}
- name: CODER_PROMETHEUS_ADDRESS
  value: {{ if .Values.coder.singleStackIPv6 }}"[::]:2112"{{ else }}"0.0.0.0:2112"{{ end }}
{{- end }}
{{- if not $hasPprofAddress }}
- name: CODER_PPROF_ADDRESS
  value: {{ if .Values.coder.singleStackIPv6 }}"[::]:6060"{{ else }}"0.0.0.0:6060"{{ end }}
{{- end }}
{{- if .Values.provisionerDaemon.pskSecretName }}
- name: CODER_PROVISIONER_DAEMON_PSK
  valueFrom:
    secretKeyRef:
      name: {{ .Values.provisionerDaemon.pskSecretName | quote }}
      key: psk
{{- end }}
  # Set the default access URL so a `helm apply` works by default.
  # See: https://github.com/coder/coder/issues/5024
{{- $hasAccessURL := false }}
{{- range .Values.coder.env }}
{{- if eq .name "CODER_ACCESS_URL" }}
{{- $hasAccessURL = true }}
{{- end }}
{{- end }}
{{- if and (not $hasAccessURL) .Values.coder.envUseClusterAccessURL }}
- name: CODER_ACCESS_URL
  value: {{ include "coder.defaultAccessURL" . | quote }}
{{- end }}
# Used for inter-pod communication with high-availability.
- name: KUBE_POD_IP
  valueFrom:
    fieldRef:
      fieldPath: status.podIP
- name: CODER_DERP_SERVER_RELAY_URL
  value: {{ if .Values.coder.singleStackIPv6 }}"http://[$(KUBE_POD_IP)]:8080"{{ else }}"http://$(KUBE_POD_IP):8080"{{ end }}
- name: CODER_CLUSTER_HOST
  valueFrom:
    fieldRef:
      fieldPath: status.podIP
{{- include "coder.tlsEnv" . }}
{{- with .Values.coder.env }}
{{ toYaml . }}
{{- end }}
ports:
- name: "http"
  containerPort: 8080
  protocol: TCP
  {{- if eq (include "coder.tlsEnabled" .) "true" }}
- name: "https"
  containerPort: 8443
  protocol: TCP
  {{- end }}
  {{- range .Values.coder.env }}
  {{- if eq .name "CODER_PROMETHEUS_ENABLE" }}
  {{/*
    This sadly has to be nested to avoid evaluating the second part
    of the condition too early and potentially getting type errors if
    the value is not a string (like a `valueFrom`). We do not support
    `valueFrom` for this env var specifically.
    */}}
  {{- if eq .value "true" }}
- name: "prometheus-http"
  containerPort: 2112
  protocol: TCP
  {{- end }}
  {{- end }}
  {{- end }}
{{- if .Values.coder.readinessProbe.enabled }}
readinessProbe:
  httpGet:
    path: /healthz
    port: "http"
    scheme: "HTTP"
  initialDelaySeconds: {{ .Values.coder.readinessProbe.initialDelaySeconds }}
  {{- if hasKey .Values.coder.readinessProbe "periodSeconds" }}
  periodSeconds: {{ .Values.coder.readinessProbe.periodSeconds }}
  {{- end }}
  {{- if hasKey .Values.coder.readinessProbe "timeoutSeconds" }}
  timeoutSeconds: {{ .Values.coder.readinessProbe.timeoutSeconds }}
  {{- end }}
  {{- if hasKey .Values.coder.readinessProbe "successThreshold" }}
  successThreshold: {{ .Values.coder.readinessProbe.successThreshold }}
  {{- end }}
  {{- if hasKey .Values.coder.readinessProbe "failureThreshold" }}
  failureThreshold: {{ .Values.coder.readinessProbe.failureThreshold }}
  {{- end }}
{{- end }}
{{- if .Values.coder.livenessProbe.enabled }}
livenessProbe:
  httpGet:
    path: /healthz
    port: "http"
    scheme: "HTTP"
  initialDelaySeconds: {{ .Values.coder.livenessProbe.initialDelaySeconds }}
  {{- if hasKey .Values.coder.livenessProbe "periodSeconds" }}
  periodSeconds: {{ .Values.coder.livenessProbe.periodSeconds }}
  {{- end }}
  {{- if hasKey .Values.coder.livenessProbe "timeoutSeconds" }}
  timeoutSeconds: {{ .Values.coder.livenessProbe.timeoutSeconds }}
  {{- end }}
  {{- if hasKey .Values.coder.livenessProbe "successThreshold" }}
  successThreshold: {{ .Values.coder.livenessProbe.successThreshold }}
  {{- end }}
  {{- if hasKey .Values.coder.livenessProbe "failureThreshold" }}
  failureThreshold: {{ .Values.coder.livenessProbe.failureThreshold }}
  {{- end }}
{{- end }}
{{- end }}
