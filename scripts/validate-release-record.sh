#!/usr/bin/env bash
set -euo pipefail

if [[ $# -ne 7 ]]; then
  echo "Usage: $0 RECORD NAME IMAGE CHART_NAME CANDIDATE VERSION COMMIT" >&2
  exit 2
fi

record=$1
name=$2
image=$3
chart_name=$4
candidate=$5
version=$6
commit=$7

if [[ ! -f "$record" ]]; then
  echo "Release record does not exist: $record" >&2
  exit 1
fi

if ! jq -e --slurp \
  --arg name "$name" \
  --arg image "$image" \
  --arg chart_name "$chart_name" \
  --arg candidate "$candidate" \
  --arg version "$version" \
  --arg commit "$commit" \
  'length == 1 and (.[0] | type == "object" and .name == $name and .image == $image and .chartName == $chart_name and .candidate == $candidate and .version == $version and .commit == $commit and (.digest | type == "string") and (.digest | test("^sha256:[0-9a-f]{64}$")))' \
  "$record" >/dev/null; then
  echo "Release record does not match expected metadata: $record" >&2
  exit 1
fi