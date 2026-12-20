#!/usr/bin/env bash
#
# Verifies that every Go source file declares a copyright header.
# A header is a "Copyright <year>" line within the first 15 lines of the file.
# Usage: hack/check-copyright.sh [root-dir]

set -euo pipefail

root="${1:-.}"
status=0

while IFS= read -r -d '' file; do
  if ! head -n 15 "$file" | grep -Eq 'Copyright (\(c\) )?[0-9]{4}'; then
    echo "Missing copyright header: $file"
    status=1
  fi
done < <(find "$root" -name '*.go' -not -path '*/vendor/*' -print0)

if [ "$status" -eq 0 ]; then
  echo "All Go files have a copyright header"
fi

exit "$status"
