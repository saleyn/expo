{{/*
Every template starts from the same list: the experiments list, or the values
file itself when it is a single experiment with a top-level branch.
*/}}
{{- define "expo.entries" -}}
{{- $entries := .Values.experiments | default (list) -}}
{{- if and (not $entries) .Values.branch -}}
{{- $entries = list .Values -}}
{{- end -}}
{{- toJson $entries -}}
{{- end -}}
