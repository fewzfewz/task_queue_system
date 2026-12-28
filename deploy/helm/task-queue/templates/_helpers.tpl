{{- define "task-queue.namespace" -}}
{{- .Values.namespace -}}
{{- end -}}

{{- define "task-queue.image" -}}
{{- $registry := .global.imageRegistry -}}
{{- $tag := .tag -}}
{{- if $registry }}{{ $registry }}/{{ $tag }}{{ else }}{{ $tag }}{{ end -}}
{{- end -}}

{{- define "task-queue.api.image" -}}
{{ include "task-queue.image" (dict "tag" .Values.images.tags.api "global" .Values.global) }}
{{- end -}}

{{- define "task-queue.worker.image" -}}
{{ include "task-queue.image" (dict "tag" .Values.images.tags.worker "global" .Values.global) }}
{{- end -}}

{{- define "task-queue.scheduler.image" -}}
{{ include "task-queue.image" (dict "tag" .Values.images.tags.scheduler "global" .Values.global) }}
{{- end -}}

{{- define "task-queue.redis.image" -}}
{{ include "task-queue.image" (dict "tag" .Values.images.tags.redis "global" .Values.global) }}
{{- end -}}

{{- define "task-queue.datastore-env" -}}
- name: REDIS_HOST
  value: {{ ternary (printf "redis.%s.svc.cluster.local:%v" (include "task-queue.namespace" .) .Values.networking.redisPort) .Values.env.REDIS_HOST .Values.redis.enabled | quote }}
- name: REDIS_DB
  value: {{ .Values.env.REDIS_DB | quote }}
- name: REDIS_TLS
  value: {{ .Values.redis.tls.enabled | quote }}
{{- if .Values.redis.tls.serverName }}
- name: REDIS_TLS_SERVER_NAME
  value: {{ .Values.redis.tls.serverName | quote }}
{{- end }}
{{- if .Values.redis.sentinelAddrs }}
- name: REDIS_SENTINEL_ADDRS
  value: {{ .Values.redis.sentinelAddrs | quote }}
- name: REDIS_SENTINEL_MASTER
  value: {{ .Values.redis.sentinelMaster | quote }}
{{- if .Values.redis.sentinelAuth.enabled }}
- name: REDIS_SENTINEL_PASSWORD
  valueFrom:
    secretKeyRef:
      name: {{ .Values.secrets.existingSecret }}
      key: redis-sentinel-password
{{- end }}
{{- end }}
{{- if .Values.redis.auth.enabled }}
- name: REDIS_PASSWORD
  valueFrom:
    secretKeyRef:
      name: {{ .Values.secrets.existingSecret }}
      key: redis-password
{{- end }}
- name: STORE_BACKEND
  value: {{ .Values.env.STORE_BACKEND | quote }}
{{- if ne .Values.env.STORE_BACKEND "redis" }}
- name: POSTGRES_CONN_STR
  valueFrom:
    secretKeyRef:
      name: {{ .Values.secrets.existingSecret }}
      key: conn-str
{{- end }}
{{- end -}}
