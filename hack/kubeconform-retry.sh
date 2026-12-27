#!/usr/bin/env bash
# hack/kubeconform-retry.sh: Runs kubeconform, retrying when a schema download
# fails. kubeconform fetches each schema from raw.githubusercontent.com, which
# fails now and then, and that failure is not a problem in the manifests. Any
# other failure is reported on the first run.

set -uo pipefail

for attempt in 1 2 3; do
  out="$(kubeconform "$@" 2>&1)"
  rc=$?
  printf '%s\n' "$out"
  [[ $rc -eq 0 ]] && exit 0
  grep -q 'failed downloading schema' <<<"$out" || exit "$rc"
  echo "Schema download failed (attempt $attempt of 3); retrying" >&2
  sleep $((attempt * 10))
done
exit "$rc"
