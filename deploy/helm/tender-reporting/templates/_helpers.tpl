{{/*
Chart label and the labels every resource carries.
*/}}
{{- define "tr.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "tr.commonLabels" -}}
helm.sh/chart: {{ include "tr.chart" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/part-of: tender-reporting
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
{{- end }}

{{/*
Selector labels of the API and the worker (LLD §7.1). Every workload shares app.kubernetes.io/name tender-reporting, so a
peer that admits the service admits all of them; app.kubernetes.io/component tells them apart.
*/}}
{{- define "tr.apiSelector" -}}
app.kubernetes.io/name: tender-reporting
app.kubernetes.io/component: api
{{- end }}

{{- define "tr.workerSelector" -}}
app.kubernetes.io/name: tender-reporting
app.kubernetes.io/component: worker
{{- end }}

{{/*
Image reference, pinned by digest.
*/}}
{{- define "tr.image" -}}
{{- $digest := required "image.digest is required: the chart deploys the signed image by digest" .Values.image.digest -}}
{{- printf "%s@%s" .Values.image.repository $digest -}}
{{- end }}

{{/*
terminationGracePeriodSeconds = shutdownGraceSeconds + 5 s: the pod fails readiness, waits 5 s, then drains (LLD §8.1 item 3).
*/}}
{{- define "tr.terminationGrace" -}}
{{- add (int .Values.shutdownGraceSeconds) 5 -}}
{{- end }}

{{/*
Kebab form of a job name: inbox_prune -> inbox-prune.
*/}}
{{- define "tr.jobKebab" -}}
{{- . | replace "_" "-" -}}
{{- end }}

{{/*
Mesh principal "<namespace>/<service account>" -> "<trust domain>/ns/<namespace>/sa/<service account>", the form the
AuthorizationPolicy admits and the handler compares. Takes (dict "trustDomain" td "principal" p).
*/}}
{{- define "tr.principal" -}}
{{- $parts := splitList "/" .principal -}}
{{- if ne (len $parts) 2 -}}
{{- fail (printf "mesh caller %q must be <namespace>/<service account>" .principal) -}}
{{- end -}}
{{- printf "%s/ns/%s/sa/%s" .trustDomain (index $parts 0) (index $parts 1) -}}
{{- end }}

{{/*
Whether a mesh peer serves a workload: its workloads list names "api", "worker" or a job name.
Takes (dict "peer" $peer "workload" "api").
*/}}
{{- define "tr.peerServes" -}}
{{- if has .workload (.peer.workloads | default list) -}}true{{- end -}}
{{- end }}

{{/*
Variables written from a dict, sorted by name. An empty value is left unset.
*/}}
{{- define "tr.dictEnv" -}}
{{- range $key := keys . | sortAlpha }}
{{- $val := get $ $key }}
{{- if ne (toString $val) "" }}
- name: {{ $key }}
  value: {{ $val | toString | quote }}
{{- end }}
{{- end }}
{{- end }}

{{/*
The variables every workload reads from env.* and from the values of LLD §8.1 that all of them share.
*/}}
{{- define "tr.env" -}}
{{- include "tr.dictEnv" .Values.env }}
{{- include "tr.dictEnv" (dict "HTTP_PORT" .Values.port "METRICS_PORT" .Values.metricsPort "PROMETHEUS_PUSHGATEWAY_URL" .Values.pushgateway.url "OTEL_EXPORTER_OTLP_ENDPOINT" .Values.otel.endpoint "SHUTDOWN_GRACE" .Values.shutdownGraceSeconds) }}
{{- end }}

{{/*
The API's peers and callers: the engine, the Tender ACL Service and the Catalog, and the mesh principals of LLD §6.2 as
the CALLER_* variables the handler compares.
*/}}
{{- define "tr.apiEnv" -}}
{{- $c := .Values.mesh.callers }}
{{- $td := .Values.mesh.trustDomain }}
{{- include "tr.dictEnv" (dict "ENGINE_BASE_URL" .Values.engine.baseUrl "TENDER_ACL_BASE_URL" .Values.tenderAcl.baseUrl "CATALOG_BASE_URL" .Values.catalog.baseUrl) }}
{{- range $key, $caller := dict "CALLER_GATEWAY" $c.gateway "CALLER_TENDER_DEPARTURE" $c.tenderDeparture "CALLER_OPERATOR" $c.operator "CALLER_METRICS_SCRAPER" $c.metricsScraper }}
{{- if $caller }}
- name: {{ $key }}
  value: {{ include "tr.principal" (dict "trustDomain" $td "principal" $caller) | quote }}
{{- end }}
{{- end }}
{{- end }}

{{/*
The worker's peers, queues and runner settings.
*/}}
{{- define "tr.workerEnv" -}}
{{- include "tr.dictEnv" (dict "TENDER_BASE_URL" .Values.tender.baseUrl "ENGINE_BASE_URL" .Values.engine.baseUrl "TENDER_QUEUE_URL" .Values.queues.tenderUrl "ENGINE_QUEUE_URL" .Values.queues.engineUrl "REBUILD_LEASE_SECONDS" .Values.rebuild.leaseSeconds "REBUILD_POLL_SECONDS" .Values.rebuild.pollSeconds) }}
{{- end }}

{{/*
Secret files. A credential is one Kubernetes Secret, mounted read-only at the directory of its file variable; the
file name is the Secret's key. Takes (dict "files" (list (dict "env" "DATABASE_URL_FILE" "path" <path> "secret" <name>) ...)).
*/}}
{{- define "tr.secretEnv" -}}
{{- range .files }}
- name: {{ .env }}
  value: {{ .path | quote }}
{{- end }}
{{- end }}

{{- define "tr.secretVolumeMounts" -}}
{{- range .files }}
- name: secret-{{ .env | lower | replace "_" "-" }}
  mountPath: {{ dir .path }}
  readOnly: true
{{- end }}
{{- end }}

{{- define "tr.secretVolumes" -}}
{{- range .files }}
- name: secret-{{ .env | lower | replace "_" "-" }}
  secret:
    secretName: {{ required (printf "the Secret name behind %s is required" .env) .secret }}
    defaultMode: 0440
    items:
      - key: {{ base .path }}
        path: {{ base .path }}
{{- end }}
{{- end }}

{{/*
The secret file of one credential. Takes (dict "root" $ "name" <credential>); returns a map as YAML.
*/}}
{{- define "tr.file" -}}
{{- $v := .root.Values -}}
{{- if eq .name "database" -}}
env: DATABASE_URL_FILE
path: {{ $v.database.urlFile }}
secret: {{ $v.secrets.database.secretName }}
{{- else if eq .name "workerDatabase" -}}
env: WORKER_DATABASE_URL_FILE
path: {{ $v.database.workerUrlFile }}
secret: {{ $v.secrets.workerDatabase.secretName }}
{{- else if eq .name "migrationDatabase" -}}
env: MIGRATION_DATABASE_URL_FILE
path: {{ $v.database.migrationUrlFile }}
secret: {{ $v.secrets.migrationDatabase.secretName }}
{{- else -}}
{{- fail (printf "unknown credential %q" .name) -}}
{{- end -}}
{{- end }}

{{/*
Pod and container security contexts shared by every workload.
*/}}
{{- define "tr.podSecurityContext" -}}
runAsNonRoot: true
runAsUser: 65532
runAsGroup: 65532
fsGroup: 65532
seccompProfile:
  type: RuntimeDefault
{{- end }}

{{- define "tr.containerSecurityContext" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities:
  drop:
    - ALL
{{- end }}

{{/*
Zone topology spread. Takes (dict "root" $ "selector" "<yaml>").
*/}}
{{- define "tr.topologySpread" -}}
{{- if .root.Values.topologySpread.topologyKey }}
topologySpreadConstraints:
  - maxSkew: {{ .root.Values.topologySpread.maxSkew }}
    topologyKey: {{ .root.Values.topologySpread.topologyKey }}
    whenUnsatisfiable: DoNotSchedule
    labelSelector:
      matchLabels:
        {{- .selector | nindent 8 }}
{{- end }}
{{- end }}

{{/*
Pod template body shared by the API and the worker Deployments: the probes of LLD §8.1 item 1 on the application port
(the mesh sidecar rewrites them), the security context and the scheduling values. Takes (dict "root" $ "container" <name>
"selector" "<yaml>" "command" <binary> "env" "<yaml>" "files" <list> "resources" <values>).
*/}}
{{- define "tr.deploymentPod" -}}
{{- $root := .root -}}
metadata:
  labels:
    {{- include "tr.commonLabels" $root | nindent 4 }}
    {{- .selector | nindent 4 }}
spec:
  serviceAccountName: {{ $root.Values.serviceAccounts.api.name }}
  terminationGracePeriodSeconds: {{ include "tr.terminationGrace" $root }}
  {{- with $root.Values.imagePullSecrets }}
  imagePullSecrets:
    {{- toYaml . | nindent 4 }}
  {{- end }}
  securityContext:
    {{- include "tr.podSecurityContext" $root | nindent 4 }}
  {{- include "tr.topologySpread" (dict "root" $root "selector" .selector) | nindent 2 }}
  containers:
    - name: {{ .container }}
      image: {{ include "tr.image" $root | quote }}
      imagePullPolicy: {{ $root.Values.image.pullPolicy }}
      command: [{{ .command | quote }}]
      ports:
        - name: http
          containerPort: {{ $root.Values.port }}
          protocol: TCP
        - name: metrics
          containerPort: {{ $root.Values.metricsPort }}
          protocol: TCP
      securityContext:
        {{- include "tr.containerSecurityContext" $root | nindent 8 }}
      env:
        {{- include "tr.env" $root | nindent 8 }}
        {{- .env | nindent 8 }}
        {{- include "tr.secretEnv" (dict "files" .files) | nindent 8 }}
      startupProbe:
        httpGet: { path: /healthz, port: http }
        periodSeconds: 2
        failureThreshold: 30
        timeoutSeconds: 1
      livenessProbe:
        httpGet: { path: /healthz, port: http }
        periodSeconds: 10
        failureThreshold: 3
        timeoutSeconds: 1
      readinessProbe:
        httpGet: { path: /readyz, port: http }
        periodSeconds: 5
        failureThreshold: 2
        timeoutSeconds: 2
      resources:
        {{- toYaml .resources | nindent 8 }}
      volumeMounts:
        - name: tmp
          mountPath: /tmp
        {{- include "tr.secretVolumeMounts" (dict "files" .files) | nindent 8 }}
  volumes:
    - name: tmp
      emptyDir: {}
    {{- include "tr.secretVolumes" (dict "files" .files) | nindent 4 }}
  {{- with $root.Values.nodeSelector }}
  nodeSelector:
    {{- toYaml . | nindent 4 }}
  {{- end }}
  {{- with $root.Values.tolerations }}
  tolerations:
    {{- toYaml . | nindent 4 }}
  {{- end }}
{{- end }}
