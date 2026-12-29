#!/usr/bin/env bash
set -euo pipefail

if [[ $# -ne 5 ]]; then
  echo "Usage: $0 RECORD_DIRECTORY RELEASE_VERSION REPOSITORY COMMIT OUTPUT" >&2
  exit 2
fi

record_directory=$1
release_version=$2
repository=${3,,}
commit=$4
output=$5
script_directory="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

bash "$script_directory/validate-release-tag.sh" "$release_version"
if [[ ! "$repository" =~ ^[a-z0-9_.-]+/[a-z0-9_.-]+$ ]]; then
  echo 'Repository must use owner/repository form.' >&2
  exit 1
fi
if [[ ! "$commit" =~ ^[0-9a-f]{40}$ ]]; then
  echo 'Commit must be a full lowercase Git SHA.' >&2
  exit 1
fi
if [[ ! -d "$record_directory" ]]; then
  echo "Release record directory does not exist: $record_directory" >&2
  exit 1
fi

image_names=(api marketdata realtime alertworker migrator nats-bootstrap)
for name in "${image_names[@]}"; do
  chart_name=$name
  if [[ "$name" == 'nats-bootstrap' ]]; then
    chart_name='natsBootstrap'
  fi
  record="$record_directory/release-${name}.json"
  expected_image="ghcr.io/${repository}/${name}"
  expected_candidate="candidate-${release_version}-${commit}"
  bash "$script_directory/validate-release-record.sh" \
    "$record" "$name" "$expected_image" "$chart_name" \
    "$expected_candidate" "$release_version" "$commit"
done

{
  printf 'image:\n  tag: "%s"\n  pullPolicy: IfNotPresent\n  digests:\n' "$release_version"
  for name in "${image_names[@]}"; do
    record="$record_directory/release-${name}.json"
    chart_name=$(jq -er '.chartName' "$record")
    digest=$(jq -er '.digest' "$record")
    printf '    %s: "%s"\n' "$chart_name" "$digest"
  done
  printf 'images:\n'
  for name in "${image_names[@]}"; do
    record="$record_directory/release-${name}.json"
    chart_name=$(jq -er '.chartName' "$record")
    image_ref=$(jq -er '.image' "$record")
    printf '  %s: "%s"\n' "$chart_name" "$image_ref"
  done
} > "$output"