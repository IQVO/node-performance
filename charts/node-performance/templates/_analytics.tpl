{{/*
The two containers of the analytics read side (ADR 0014), the single source of each: analytics-deployment.yaml
puts them in two Deployments, or in ONE pod when analytics.colocate is on (warehouse-infra ADR 0012 pattern).
The binaries, image, env, probes and resources are the same either way; container port names stay distinct
(`admin`, `http`), so a Service's named targetPort resolves in both modes.
*/}}

{{/* cmd/np-projector: the ONLY writer of the analytical database. Never the OLTP DATABASE_URL, never the api
ConfigMap; reads only its own two topics (retailnetwork.node-performance.events and .analytics) (ADR 0014). */}}
{{- define "node-performance.analytics.projectorContainer" -}}
- name: projector
  securityContext:
    {{- toYaml .Values.securityContext | nindent 4 }}
  image: {{ include "node-performance.image" . | quote }}
  imagePullPolicy: {{ .Values.image.pullPolicy }}
  command: ["/app/np-projector"]
  ports:
    - name: admin
      containerPort: {{ .Values.analytics.projector.adminPort }}
      protocol: TCP
  env:
    - name: ADMIN_ADDR
      value: {{ .Values.analytics.projector.adminAddr | quote }}
    - name: KAFKA_BROKERS
      value: {{ .Values.kafka.brokers | quote }}
    # The FIXED consumer group: a stable id lets a rescheduled pod resume from its committed offsets; a
    # brand-new group rebuilds the model from the earliest retained offset.
    - name: ANALYTICS_CONSUMER_GROUP
      value: {{ .Values.analytics.projector.consumerGroup | quote }}
    - name: LOG_LEVEL
      value: {{ .Values.analytics.logLevel | quote }}
    - name: SERVICE_VERSION
      value: {{ include "node-performance.serviceVersion" . | quote }}
    - name: ENVIRONMENT
      value: {{ .Values.environment | quote }}
    {{- if .Values.otel.enabled }}
    - name: OTEL_EXPORTER_OTLP_ENDPOINT
      value: {{ .Values.otel.endpoint | quote }}
    - name: OTEL_SERVICE_NAME
      value: {{ printf "%s-projector" .Values.otel.serviceName | quote }}
    {{- end }}
    - name: ANALYTICS_DATABASE_URL
      valueFrom:
        secretKeyRef:
          name: {{ include "node-performance.analyticsSecretName" . }}
          key: ANALYTICS_DATABASE_URL
  startupProbe:
    httpGet:
      path: /healthz
      port: admin
    periodSeconds: 2
    failureThreshold: 30
  livenessProbe:
    httpGet:
      path: /healthz
      port: admin
    initialDelaySeconds: 5
    periodSeconds: 10
  readinessProbe:
    # /readyz flips to 503 as the first step of the shutdown and while the analytical database does not answer.
    httpGet:
      path: /readyz
      port: admin
    initialDelaySeconds: 3
    periodSeconds: 5
  resources:
    {{- toYaml .Values.analytics.projector.resources | nindent 4 }}
{{- end }}

{{/* cmd/np-reports: read-only GET /reports/... over the analytical database through the READER DSN (the
binary's ANALYTICS_DATABASE_URL fallback is for single-role local runs and is deliberately not rendered); no
Kafka, no OLTP DATABASE_URL. */}}
{{- define "node-performance.analytics.reportsContainer" -}}
- name: reports
  securityContext:
    {{- toYaml .Values.securityContext | nindent 4 }}
  image: {{ include "node-performance.image" . | quote }}
  imagePullPolicy: {{ .Values.image.pullPolicy }}
  command: ["/app/np-reports"]
  # Endpoint-removal drain (as cmd/mcp): Kong drops a terminating pod IP only on its next config sync, while
  # cmd/np-reports closes its listener at SIGTERM. terminationGracePeriodSeconds stays above this sleep + the
  # 10 s HTTP drain.
  lifecycle:
    preStop:
      sleep:
        seconds: 10
  ports:
    - name: http
      containerPort: {{ .Values.analytics.reports.service.targetPort }}
      protocol: TCP
  env:
    - name: HTTP_ADDR
      value: {{ .Values.analytics.reports.httpAddr | quote }}
    - name: LOG_LEVEL
      value: {{ .Values.analytics.logLevel | quote }}
    - name: SERVICE_VERSION
      value: {{ include "node-performance.serviceVersion" . | quote }}
    - name: ENVIRONMENT
      value: {{ .Values.environment | quote }}
    {{- if .Values.otel.enabled }}
    - name: OTEL_EXPORTER_OTLP_ENDPOINT
      value: {{ .Values.otel.endpoint | quote }}
    - name: OTEL_SERVICE_NAME
      value: {{ printf "%s-reports" .Values.otel.serviceName | quote }}
    {{- end }}
    - name: ANALYTICS_READER_DATABASE_URL
      valueFrom:
        secretKeyRef:
          name: {{ include "node-performance.analyticsSecretName" . }}
          key: ANALYTICS_READER_DATABASE_URL
  startupProbe:
    httpGet:
      path: /healthz
      port: http
    periodSeconds: 2
    failureThreshold: 30
  livenessProbe:
    httpGet:
      path: /healthz
      port: http
    initialDelaySeconds: 5
    periodSeconds: 10
  readinessProbe:
    httpGet:
      path: /readyz
      port: http
    initialDelaySeconds: 3
    periodSeconds: 5
  resources:
    {{- toYaml .Values.analytics.reports.resources | nindent 4 }}
{{- end }}

{{/* The pod spec shared by both layouts; the caller supplies the list of containers (already indented). */}}
{{- define "node-performance.analytics.podSpec" -}}
{{- with .Values.imagePullSecrets }}
imagePullSecrets:
  {{- toYaml . | nindent 2 }}
{{- end }}
serviceAccountName: {{ include "node-performance.serviceAccountName" . }}
securityContext:
  {{- toYaml .Values.podSecurityContext | nindent 2 }}
terminationGracePeriodSeconds: {{ .Values.terminationGracePeriodSeconds }}
{{- with .Values.nodeSelector }}
nodeSelector:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- with .Values.affinity }}
affinity:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- with .Values.tolerations }}
tolerations:
  {{- toYaml . | nindent 2 }}
{{- end }}
{{- end }}
