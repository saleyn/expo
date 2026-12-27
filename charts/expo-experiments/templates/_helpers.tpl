{{/*
expo.shortName returns the short name of an entry. It is the name key, or the
branch-derived name the CLI uses: feature/ is dropped, letters become lowercase,
and each run of other characters that a name cannot hold becomes -. The chart
adds experiment-syn- or experiment-dyn- from the mode, so a prefixed name is an
error, as it is in expo lint and expo apply.
*/}}
{{- define "expo.shortName" -}}
{{- $name := .name | default (regexReplaceAll "[^a-z0-9-]+" (trimPrefix "feature/" (.branch | default "") | lower) "-" | trimAll "-") -}}
{{- if not $name -}}
{{- fail "every experiment needs a name, or a branch with a letter or digit" -}}
{{- end -}}
{{- if or (hasPrefix "experiment-dyn-" $name) (hasPrefix "experiment-syn-" $name) -}}
{{- fail (printf "name %q must not include the experiment-dyn- or experiment-syn- prefix; the chart adds it from mode" $name) -}}
{{- end -}}
{{- if not (regexMatch "^[a-z0-9]([a-z0-9-]*[a-z0-9])?$" $name) -}}
{{- fail (printf "name %q must hold only lowercase letters, digits and -, and start and end with a letter or digit" $name) -}}
{{- end -}}
{{- $name -}}
{{- end -}}

{{/*
expo.mode returns the mode of an entry: its own mode, else globals.mode, else
dynamic, the same default as expo apply. Anything but synced or dynamic is an error.
*/}}
{{- define "expo.mode" -}}
{{- $mode := .entry.mode | default .globals.mode | default "dynamic" -}}
{{- if not (or (eq $mode "synced") (eq $mode "dynamic")) -}}
{{- fail (printf "mode must be synced or dynamic, got %q" $mode) -}}
{{- end -}}
{{- $mode -}}
{{- end -}}

{{/*
expo.enabled returns "true" or "false". enabled defaults to true.
*/}}
{{- define "expo.enabled" -}}
{{- if hasKey . "enabled" -}}
{{- ternary "true" "false" (eq (toString .enabled) "true") -}}
{{- else -}}
true
{{- end -}}
{{- end -}}

{{/*
expo.image returns the container image: the entry's image, or the registry
with the branch as the tag, as the docs describe. Each character that a tag cannot
hold becomes -, a leading - or . is dropped, and a tag has at most 128 characters.
*/}}
{{- define "expo.image" -}}
{{- if .entry.image -}}
{{- .entry.image -}}
{{- else -}}
{{- if not .globals.registry -}}
{{- fail (printf "experiment %q needs an image or globals.registry" .name) -}}
{{- end -}}
{{- printf "%s:%s" .globals.registry (regexReplaceAll "^[.-]+" (regexReplaceAll "[^A-Za-z0-9_.-]" .entry.branch "-") "" | trunc 128) -}}
{{- end -}}
{{- end -}}

{{/*
expo.replicas returns the entry's replicas, else globals.defaultReplicas, else 1.
The sprig default function takes 0 for unset, so the keys are tested instead:
replicas: 0 is a valid way to keep an experiment without pods.
*/}}
{{- define "expo.replicas" -}}
{{- if not (kindIs "invalid" .entry.replicas) -}}
{{- .entry.replicas -}}
{{- else if not (kindIs "invalid" .globals.defaultReplicas) -}}
{{- .globals.defaultReplicas -}}
{{- else -}}
1
{{- end -}}
{{- end -}}
