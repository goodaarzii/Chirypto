#!/usr/bin/env bash
set -euo pipefail

mapfile -d '' go_files < <(git ls-files -z -- '*.go')
failed=0
for file in "${go_files[@]}"; do
  source="$(git show ":$file")"
  if ! formatted="$(printf '%s' "$source" | gofmt)"; then
    printf 'gofmt failed while parsing %s.\n' "$file" >&2
    failed=1
  elif [[ "$formatted" != "$source" ]]; then
    printf 'Go formatting check failed for %s.\n' "$file" >&2
    failed=1
  fi
done
exit "$failed"