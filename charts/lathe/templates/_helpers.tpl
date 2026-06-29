{{/*
Expand the name of the chart.
*/}}
{{- define "lathe.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
A fully-qualified app name (<release>-<chart>, or fullnameOverride).
*/}}
{{- define "lathe.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{- define "lathe.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "lathe.labels" -}}
helm.sh/chart: {{ include "lathe.chart" . }}
{{ include "lathe.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "lathe.selectorLabels" -}}
app.kubernetes.io/name: {{ include "lathe.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "lathe.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "lathe.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{- define "lathe.image" -}}
{{- $tag := .Values.image.tag | default .Chart.AppVersion -}}
{{- printf "%s:%s" .Values.image.repository $tag -}}
{{- end }}

{{/*
The git-sync symlink name. git-sync exposes the current worktree at
<root>/<link>; we fix it so LATHE_TUTORIALS_DIR is deterministic.
*/}}
{{- define "lathe.gitSyncLink" -}}current{{- end }}

{{/*
Whether the server should trust config.userHeader on inbound requests ("true"
or "false"). Explicit config.trustUserHeader wins; otherwise it's trusted only
when a trusted layer sets it (nginx basic auth with forwardUser=true). Untrusted
means the chart sets LATHE_USER_HEADER="" so the server ignores the header and a
client cannot spoof another user's progress.
*/}}
{{- define "lathe.trustUserHeader" -}}
{{- $t := toString .Values.config.trustUserHeader -}}
{{- if eq $t "true" -}}
true
{{- else if eq $t "false" -}}
false
{{- else if and .Values.ingress.enabled (eq .Values.ingress.auth.type "basic") .Values.ingress.auth.basic.forwardUser -}}
true
{{- else -}}
false
{{- end -}}
{{- end }}

{{/*
LATHE_TUTORIALS_DIR — where the server reads tutorials.
  - git-sync:  <mountPath>/<link>[/<gitSync.subPath>]
  - otherwise: <mountPath>[/<tutorials.subPath>]
*/}}
{{- define "lathe.tutorialsDir" -}}
{{- $t := .Values.tutorials -}}
{{- $base := trimSuffix "/" $t.mountPath -}}
{{- if $t.gitSync.enabled -}}
{{- $base = printf "%s/%s" $base (include "lathe.gitSyncLink" .) -}}
{{- with $t.gitSync.subPath }}{{ printf "%s/%s" $base (trimPrefix "/" .) }}{{ else }}{{ $base }}{{ end -}}
{{- else -}}
{{- with $t.subPath }}{{ printf "%s/%s" $base (trimPrefix "/" .) }}{{ else }}{{ $base }}{{ end -}}
{{- end -}}
{{- end }}

{{/*
Volume source for the tutorials volume, by storage.type.
*/}}
{{- define "lathe.tutorials.volumeSource" -}}
{{- $s := .Values.tutorials.storage -}}
{{- if eq $s.type "existingClaim" }}
persistentVolumeClaim:
  claimName: {{ required "tutorials.storage.existingClaim is required when type=existingClaim" $s.existingClaim }}
{{- else if eq $s.type "pvc" }}
persistentVolumeClaim:
  claimName: {{ include "lathe.fullname" . }}-tutorials
{{- else if eq $s.type "emptyDir" }}
emptyDir: {}
{{- else }}
{{- fail (printf "tutorials.storage.type must be one of emptyDir|pvc|existingClaim, got %q" $s.type) }}
{{- end }}
{{- end }}

{{/*
Volume source for the progress volume, by storage.type.
*/}}
{{- define "lathe.progress.volumeSource" -}}
{{- $s := .Values.progress.storage -}}
{{- if eq $s.type "existingClaim" }}
persistentVolumeClaim:
  claimName: {{ required "progress.storage.existingClaim is required when type=existingClaim" $s.existingClaim }}
{{- else if eq $s.type "pvc" }}
persistentVolumeClaim:
  claimName: {{ include "lathe.fullname" . }}-progress
{{- else if eq $s.type "emptyDir" }}
emptyDir: {}
{{- else }}
{{- fail (printf "progress.storage.type must be one of emptyDir|pvc|existingClaim, got %q" $s.type) }}
{{- end }}
{{- end }}

{{/*
git-sync environment, shared by the init (one-time) and sidecar containers.
*/}}
{{- define "lathe.gitSyncEnv" -}}
{{- $g := .Values.tutorials.gitSync -}}
- name: GITSYNC_REPO
  value: {{ required "tutorials.gitSync.repo is required when gitSync is enabled" $g.repo | quote }}
{{- with $g.ref }}
- name: GITSYNC_REF
  value: {{ . | quote }}
{{- end }}
- name: GITSYNC_ROOT
  value: {{ .Values.tutorials.mountPath | quote }}
- name: GITSYNC_LINK
  value: {{ include "lathe.gitSyncLink" . | quote }}
- name: GITSYNC_PERIOD
  value: {{ $g.period | quote }}
- name: GITSYNC_DEPTH
  value: {{ $g.depth | quote }}
{{- $c := $g.credentials -}}
{{- if $c.existingSecret }}
- name: GITSYNC_USERNAME
  valueFrom:
    secretKeyRef:
      name: {{ $c.existingSecret }}
      key: {{ $c.usernameKey }}
- name: GITSYNC_PASSWORD
  valueFrom:
    secretKeyRef:
      name: {{ $c.existingSecret }}
      key: {{ $c.passwordKey }}
{{- else if $c.username }}
- name: GITSYNC_USERNAME
  valueFrom:
    secretKeyRef:
      name: {{ include "lathe.fullname" . }}-git
      key: username
- name: GITSYNC_PASSWORD
  valueFrom:
    secretKeyRef:
      name: {{ include "lathe.fullname" . }}-git
      key: password
{{- end }}
{{- if $c.ssh.enabled }}
- name: GITSYNC_SSH
  value: "true"
- name: GITSYNC_SSH_KEY_FILE
  value: /etc/git-secret/ssh
- name: GITSYNC_SSH_KNOWN_HOSTS
  value: {{ $c.ssh.knownHosts | quote }}
{{- if $c.ssh.knownHosts }}
- name: GITSYNC_SSH_KNOWN_HOSTS_FILE
  value: /etc/git-secret/known_hosts
{{- end }}
{{- end }}
{{- end }}

{{/*
Volume mounts for a git-sync container.
*/}}
{{- define "lathe.gitSyncVolumeMounts" -}}
- name: tutorials
  mountPath: {{ .Values.tutorials.mountPath }}
{{- if .Values.tutorials.gitSync.credentials.ssh.enabled }}
- name: git-ssh
  mountPath: /etc/git-secret
  readOnly: true
{{- end }}
{{- end }}
