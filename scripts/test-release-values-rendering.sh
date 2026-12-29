#!/usr/bin/env bash
set -euo pipefail

repository_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
renderer="$repository_root/scripts/render-release-values.sh"
test_directory="$(mktemp -d)"
trap 'rm -rf "$test_directory"' EXIT

record_directory="$test_directory/records"
mkdir -p "$record_directory"
release_version='v1.2.3'
repository='goodaarzii/chirypto'
commit='0123456789abcdef0123456789abcdef01234567'
image_names=(api marketdata realtime alertworker migrator nats-bootstrap)

index=1
for name in "${image_names[@]}"; do
  chart_name=$name
  if [[ "$name" == 'nats-bootstrap' ]]; then
    chart_name='natsBootstrap'
  fi
  digest="sha256:$(printf '%064x' "$index")"
  jq -n \
    --arg image "ghcr.io/${repository}/${name}" \
    --arg name "$name" \
    --arg chart_name "$chart_name" \
    --arg digest "$digest" \
    --arg candidate "candidate-${release_version}-${commit}" \
    --arg version "$release_version" \
    --arg commit "$commit" \
    '{image: $image, name: $name, chartName: $chart_name, digest: $digest, candidate: $candidate, version: $version, commit: $commit}' \
    > "$record_directory/release-${name}.json"
  index=$((index + 1))
done

output="$test_directory/release-values.yaml"
bash "$renderer" "$record_directory" "$release_version" "$repository" "$commit" "$output"
grep -Fqx "  tag: \"$release_version\"" "$output"
grep -Fqx '  pullPolicy: IfNotPresent' "$output"

index=1
for name in "${image_names[@]}"; do
  chart_name=$name
  if [[ "$name" == 'nats-bootstrap' ]]; then
    chart_name='natsBootstrap'
  fi
  digest="sha256:$(printf '%064x' "$index")"
  grep -Fqx "    $chart_name: \"$digest\"" "$output"
  grep -Fqx "  $chart_name: \"ghcr.io/${repository}/${name}\"" "$output"
  index=$((index + 1))
done

if [[ $(grep -Ec '^    [[:alnum:]]+: "sha256:[0-9a-f]{64}"$' "$output") -ne 6 ]]; then
  echo 'Rendered values do not contain exactly six digest pins.' >&2
  exit 1
fi
if [[ $(grep -Ec '^  [[:alnum:]]+: "ghcr\.io/' "$output") -ne 6 ]]; then
  echo 'Rendered values do not contain exactly six image references.' >&2
  exit 1
fi

mv "$record_directory/release-migrator.json" "$test_directory/release-migrator.json"
invalid_output="$test_directory/incomplete-release-values.yaml"
if bash "$renderer" "$record_directory" "$release_version" "$repository" "$commit" "$invalid_output" >/dev/null 2>&1; then
  echo 'Renderer accepted an incomplete release record set.' >&2
  exit 1
fi
if [[ -e "$invalid_output" ]]; then
  echo 'Renderer created output for an incomplete release record set.' >&2
  exit 1
fi

echo 'Release values rendering pinned all six expected images and rejected an incomplete record set.'