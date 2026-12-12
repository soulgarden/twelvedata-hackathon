{{- define "hackathon.releaseLabels" -}}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name | quote }}
{{- end }}

{{- define "hackathon.engineSelector" -}}
{{ include "hackathon.releaseLabels" . }}
app.kubernetes.io/component: engine
{{- end }}

{{- define "hackathon.postgresSelector" -}}
{{ include "hackathon.releaseLabels" . }}
app.kubernetes.io/component: postgres
{{- end }}

{{- define "hackathon.engineImage" -}}
{{- with .Values.image -}}
{{- if .digest -}}
{{ printf "%s@%s" .repository .digest }}
{{- else -}}
{{ printf "%s:%s" .repository .tag }}
{{- end -}}
{{- end -}}
{{- end }}

{{- define "hackathon.podDefaults" -}}
automountServiceAccountToken: false
enableServiceLinks: false
{{- with .Values.imagePullSecrets }}
imagePullSecrets:
  {{- toYaml . | nindent 2 }}
{{- end }}
nodeSelector:
  topology.kubernetes.io/zone: example-zone
  kubernetes.io/arch: amd64
affinity:
  podAntiAffinity:
    preferredDuringSchedulingIgnoredDuringExecution:
      - weight: 100
        podAffinityTerm:
          topologyKey: kubernetes.io/hostname
          labelSelector:
            matchLabels:
              {{- include "hackathon.releaseLabels" . | nindent 14 }}
{{- end }}

{{- define "hackathon.containerSecurity" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities:
  drop: ["ALL"]
{{- end }}
