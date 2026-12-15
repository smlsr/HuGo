{{- define "hugo.namespace" -}}
{{- .Values.global.namespace | default "hugo" -}}
{{- end -}}

{{- define "hugo.systemNamespace" -}}
{{- .Values.global.systemNamespace | default "hugo-system" -}}
{{- end -}}

{{- define "hugo.env" -}}
{{- .Values.global.env | default "dev" -}}
{{- end -}}

{{- define "hugo.releaseVersion" -}}
{{- .Values.global.releaseVersion | default .Chart.AppVersion -}}
{{- end -}}

{{- define "hugo.imagePullPolicy" -}}
{{- .Values.global.imagePullPolicy | default "IfNotPresent" -}}
{{- end -}}

{{- /* Public site hostname: the one value a domain rename changes (global.siteDomain). */ -}}
{{- define "hugo.siteDomain" -}}
{{- .Values.global.siteDomain | default "hugoai.smldev.net" | trimSuffix "." | lower -}}
{{- end -}}

{{- /* Edge hostname for role app|api|otlp: edge.hosts.<role> when set, else global.siteDomain. */ -}}
{{- define "hugo.edgeHost" -}}
{{- $edge := .root.Values.edge | default dict -}}
{{- $hosts := $edge.hosts | default dict -}}
{{- index $hosts .role | default (include "hugo.siteDomain" .root) -}}
{{- end -}}

{{- define "hugo.baseUrl" -}}
{{- .Values.global.baseUrl | default (printf "https://%s" (include "hugo.edgeHost" (dict "root" . "role" "app"))) -}}
{{- end -}}

{{- define "hugo.apiBaseUrl" -}}
{{- .Values.global.apiBaseUrl | default (printf "https://%s" (include "hugo.edgeHost" (dict "root" . "role" "api"))) -}}
{{- end -}}

{{- define "hugo.commonLabels" -}}
app.kubernetes.io/part-of: hugo
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/version: {{ include "hugo.releaseVersion" . | quote }}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name (.Chart.Version | replace "+" "_") | quote }}
hugo.dev/env: {{ include "hugo.env" . | quote }}
{{- end -}}

{{- define "hugo.selectorLabels" -}}
app.kubernetes.io/name: {{ .name }}
app.kubernetes.io/instance: {{ .root.Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end -}}

{{- define "hugo.assertDigest" -}}
{{- $img := .image | default "" -}}
{{- if not (regexMatch "^[a-zA-Z0-9._-]+(:[0-9]+)?(/[a-zA-Z0-9._-]+)+@sha256:[0-9a-f]{64}$" $img) -}}
{{- fail (printf "container image for %s must be pinned strictly by @sha256:<64 lowercase hex> digest (got %q)" .name $img) -}}
{{- end -}}
{{- end -}}

{{- define "hugo.assertResources" -}}
{{- $res := .resources -}}
{{- if or (not $res) (not $res.requests) (not $res.limits) (not $res.requests.cpu) (not $res.requests.memory) (not $res.limits.cpu) (not $res.limits.memory) -}}
{{- fail (printf "container %s must declare explicit resources.requests.{cpu,memory} and resources.limits.{cpu,memory}" .name) -}}
{{- end -}}
{{- end -}}

{{- define "hugo.assertGoMemLimit" -}}
{{- $limit := .limit | default "" -}}
{{- if not (regexMatch "^[1-9][0-9]*(B|KiB|MiB|GiB|TiB)$" $limit) -}}
{{- fail (printf "container %s must declare a valid Go GOMEMLIMIT with an explicit IEC byte suffix (B|KiB|MiB|GiB|TiB), e.g. 850MiB (got %q)" .name $limit) -}}
{{- end -}}
{{- end -}}

{{- /* Resolve a GCP Secret Manager resource name ("projects/<proj>/secrets/<id>")
     from secrets.secretNames[<key>], or global.gcpProjectId + secrets.secretIds[<key>]. */ -}}
{{- define "hugo.resolveSecretResourceName" -}}
{{- $root := .root -}}
{{- $key := .key -}}
{{- $explicit := .explicit | default "" -}}
{{- if $explicit -}}
{{- $explicit -}}
{{- else -}}
  {{- $secrets := $root.Values.secrets | default dict -}}
  {{- $names := $secrets.secretNames | default dict -}}
  {{- $ids := $secrets.secretIds | default dict -}}
  {{- $proj := $root.Values.global.gcpProjectId | default "" -}}
  {{- if and (hasKey $names $key) (index $names $key) -}}
    {{- index $names $key -}}
  {{- else if and $proj (hasKey $ids $key) (index $ids $key) -}}
    {{- printf "projects/%s/secrets/%s" $proj (index $ids $key) -}}
  {{- end -}}
{{- end -}}
{{- end -}}

{{- define "hugo.configMapData" -}}
{{- $env := include "hugo.env" . -}}
{{- $ver := include "hugo.releaseVersion" . -}}
{{- $sysNs := include "hugo.systemNamespace" . -}}
{{- $healthDetail := true -}}
{{- if hasKey .Values.global "healthPublicDetail" -}}
{{- $healthDetail = .Values.global.healthPublicDetail -}}
{{- end -}}
{{- $data := .Values.data | default dict -}}
{{- $secrets := .Values.secrets | default dict -}}
{{- $bifrost := .Values.bifrost | default dict -}}
{{- $pub := .Values.global.public | default dict -}}
{{- $fleet := dict
  "hugo-cloud-hub" "http://hugo-cloud-hub:8080"
  "hugo-cloud-scheduler" "http://hugo-cloud-scheduler:8080"
  "hugo-cloud-worker" "http://hugo-cloud-worker:8080"
  "hugo-web" "http://hugo-web:8080"
  "hugo-bifrost" ($bifrost.url | default "http://hugo-bifrost:8080")
  "hugo-otel-collector" (printf "http://hugo-otel-collector.%s.svc.cluster.local:8080" $sysNs)
-}}
BLOBS_BUCKET: {{ $data.blobsBucket | default "" | quote }}
CLOUD_SQL_CONNECTION_NAME: {{ $data.sqlConnectionName | default "" | quote }}
CLOUD_SQL_DATABASE: {{ $data.sqlDatabaseName | default "hugo" | quote }}
CLOUD_SQL_PRIVATE_IP: {{ $data.sqlPrivateIp | default "" | quote }}
CLOUD_SQL_USER: {{ $data.sqlDatabaseUser | default "hugo" | quote }}
FLEET_ENDPOINTS: {{ toJson $fleet | quote }}
GOOGLE_CLOUD_PROJECT: {{ .Values.global.gcpProjectId | default "" | quote }}
GOOGLE_CLOUD_REGION: {{ .Values.global.region | default "us-central1" | quote }}
HEALTH_PUBLIC_DETAIL: {{ printf "%t" $healthDetail | quote }}
HUGO_API_BASE_URL: {{ include "hugo.apiBaseUrl" . | quote }}
HUGO_BASE_URL: {{ include "hugo.baseUrl" . | quote }}
HUGO_ENV: {{ $env | quote }}
HUGO_PUBLIC_CORS_ORIGINS: {{ $pub.corsOrigins | default (printf "https://hugo.smldev.net %s" (include "hugo.baseUrl" .)) | quote }}
HUGO_PUBLIC_DOWNLOADS_BASE_URL: {{ $pub.downloadsBaseUrl | default "https://downloads.hugoai.smldev.net" | quote }}
HUGO_PUBLIC_PORTAL_URL: {{ $pub.portalUrl | default (include "hugo.baseUrl" .) | quote }}
HUGO_RELEASE_VERSION: {{ $ver | quote }}
HUGO_SECRET_IDS_JSON: {{ toJson ($secrets.secretIds | default dict) | quote }}
HUGO_SECRET_NAMES_JSON: {{ toJson ($secrets.secretNames | default dict) | quote }}
HUGO_TRUSTED_PROXY_CIDRS: {{ .Values.global.trustedProxyCidrs | default "35.191.0.0/16,130.211.0.0/22,127.0.0.1/32,::1/128" | quote }}
INFERENCE_BIFROST_URL: {{ $bifrost.url | default "http://hugo-bifrost:8080" | quote }}
INFERENCE_VK_HEADER: {{ $bifrost.vkHeader | default "x-bf-vk" | quote }}
GOOGLE_GEMINI_BACKEND_MODE: {{ $bifrost.googleBackendMode | default "google_vertex" | quote }}
VERTEX_PROJECT_ID: {{ $bifrost.vertexProjectId | default (.Values.global.gcpProjectId | default "hugo-517401") | quote }}
VERTEX_REGION: {{ $bifrost.vertexRegion | default (.Values.global.region | default "us-central1") | quote }}
BIFROST_CONFIG_RELOAD_MODE: {{ $bifrost.reloadMode | default "reload_or_restart" | quote }}
KMS_KEY_DATA: {{ $data.kmsKeyDataId | default "" | quote }}
KMS_KEY_TOKENS: {{ $data.kmsKeyTokensId | default "" | quote }}
OTEL_CONFIG_RELOAD_MODE: {{ .Values.otel.reloadMode | default "sighup_then_restart" | quote }}
OTEL_EXPORTER_OTLP_ENDPOINT: {{ .Values.global.otlpEndpoint | default (printf "http://hugo-otel-collector.%s.svc.cluster.local:4317" $sysNs) | quote }}
OTEL_EXPORTER_OTLP_INSECURE: "true"
OTEL_EXPORTER_OTLP_PROTOCOL: "grpc"
OTEL_GCP_PROJECT_ID: {{ include "hugo.otelGcpProjectId" . | quote }}
OTEL_HEALTHZ_URL: {{ printf "http://hugo-otel-collector.%s.svc.cluster.local:%d/healthz" $sysNs (int (.Values.otel.ports.health | default 8080)) | quote }}
PLUGINS_BUCKET: {{ $data.pluginsBucket | default "" | quote }}
REDIS_HOST: {{ $data.redisHost | default "" | quote }}
REDIS_PORT: {{ printf "%v" ($data.redisPort | default 6379) | quote }}
RELEASES_BUCKET: {{ $data.releasesBucket | default "" | quote }}
{{- end -}}

{{- /* Renders Bifrost config.json; injects shared Postgres config_store matching
     maximhq/bifrost v2.9.0 postgresconn.Config when configStore.type == "postgres". */ -}}
{{- define "hugo.bifrostConfig" -}}
{{- $bf := .Values.workloads.bifrost -}}
{{- $baseRaw := (.Files.Get "core/bifrost-config.json" | trim) -}}
{{- if $bf.configJson -}}
{{- $baseRaw = ($bf.configJson | trim) -}}
{{- end -}}
{{- $cs := $bf.configStore | default dict -}}
{{- $csType := $cs.type | default "sqlite" -}}
{{- if eq $csType "postgres" -}}
  {{- $cfg := $baseRaw | fromJson -}}
  {{- $data := .Values.data | default dict -}}
  {{- $host := $cs.host | default ($data.sqlPrivateIp | default "") -}}
  {{- $port := printf "%v" ($cs.port | default "5432") -}}
  {{- $user := $cs.user | default ($data.sqlDatabaseUser | default "hugo") -}}
  {{- $dbName := $cs.dbName | default ($data.sqlDatabaseName | default "hugo") -}}
  {{- $sslMode := $cs.sslMode | default "require" -}}
  {{- $_ := set $cfg "config_store" (dict
    "enabled" true
    "type" "postgres"
    "config" (dict
      "host" $host
      "port" $port
      "user" $user
      "password" "env.BIFROST_DB_PASSWORD"
      "db_name" $dbName
      "ssl_mode" $sslMode
    )
  ) -}}
  {{- toPrettyJson $cfg -}}
{{- else -}}
  {{- $baseRaw -}}
{{- end -}}
{{- end -}}

{{- /* Emits the same non-secret config pairs as explicit container env entries
     for pre-install/pre-upgrade hook Jobs that run before ConfigMap/hugo-config
     is created or updated. */ -}}
{{- define "hugo.configEnvList" -}}
{{- $cfg := include "hugo.configMapData" . | fromYaml -}}
{{- range $k := keys $cfg | sortAlpha }}
- name: {{ $k }}
  value: {{ index $cfg $k | quote }}
{{- end -}}
{{- end -}}

{{- /* Resolves OTel GCP project ID with precedence:
     otel.gcpProjectId -> global.gcpProjectId -> hugo-517401 (CR-014). */ -}}
{{- define "hugo.otelGcpProjectId" -}}
{{- coalesce .Values.otel.gcpProjectId .Values.global.gcpProjectId "hugo-517401" -}}
{{- end -}}
