#!/usr/bin/env bash
set -euo pipefail

repository_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
validator="$repository_root/scripts/validate-release-record.sh"
test_directory="$(mktemp -d)"
trap 'rm -rf "$test_directory"' EXIT

record="$test_directory/release-nats-bootstrap.json"
jq -n \
  --arg image 'ghcr.io/goodaarzii/chirypto/nats-bootstrap' \
  --arg name 'nats-bootstrap' \
  --arg chart_name 'natsBootstrap' \
  --arg digest 'sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef' \
  --arg candidate 'candidate-v1.2.3-0123456789abcdef0123456789abcdef01234567' \
  --arg version 'v1.2.3' \
  --arg commit '0123456789abcdef0123456789abcdef01234567' \
  '{image: $image, name: $name, chartName: $chart_name, digest: $digest, candidate: $candidate, version: $version, commit: $commit}' \
  > "$record"

bash "$validator" \
  "$record" 'nats-bootstrap' 'ghcr.io/goodaarzii/chirypto/nats-bootstrap' \
  'natsBootstrap' 'candidate-v1.2.3-0123456789abcdef0123456789abcdef01234567' \
  'v1.2.3' '0123456789abcdef0123456789abcdef01234567'

for field in name image chartName candidate version commit digest; do
  invalid_record="$test_directory/invalid-${field}.json"
  jq --arg field "$field" \
    'if $field == "digest" then .[$field] = "sha256:invalid" else .[$field] = "unexpected" end' \
    "$record" > "$invalid_record"
  if bash "$validator" \
    "$invalid_record" 'nats-bootstrap' 'ghcr.io/goodaarzii/chirypto/nats-bootstrap' \
    'natsBootstrap' 'candidate-v1.2.3-0123456789abcdef0123456789abcdef01234567' \
    'v1.2.3' '0123456789abcdef0123456789abcdef01234567' >/dev/null 2>&1; then
    echo "Validator accepted a record with an invalid $field field." >&2
    exit 1
  fi
done

if bash "$validator" \
  "$test_directory/missing.json" 'nats-bootstrap' 'ghcr.io/goodaarzii/chirypto/nats-bootstrap' \
  'natsBootstrap' 'candidate-v1.2.3-0123456789abcdef0123456789abcdef01234567' \
  'v1.2.3' '0123456789abcdef0123456789abcdef01234567' >/dev/null 2>&1; then
  echo 'Validator accepted a missing record.' >&2
  exit 1
fi

malformed_record="$test_directory/malformed.json"
printf '{not-json' > "$malformed_record"
if bash "$validator" \
  "$malformed_record" 'nats-bootstrap' 'ghcr.io/goodaarzii/chirypto/nats-bootstrap' \
  'natsBootstrap' 'candidate-v1.2.3-0123456789abcdef0123456789abcdef01234567' \
  'v1.2.3' '0123456789abcdef0123456789abcdef01234567' >/dev/null 2>&1; then
  echo 'Validator accepted malformed JSON.' >&2
  exit 1
fi

multiple_records="$test_directory/multiple.json"
jq -s '.[0], .[0]' "$record" > "$multiple_records"
if bash "$validator" \
  "$multiple_records" 'nats-bootstrap' 'ghcr.io/goodaarzii/chirypto/nats-bootstrap' \
  'natsBootstrap' 'candidate-v1.2.3-0123456789abcdef0123456789abcdef01234567' \
  'v1.2.3' '0123456789abcdef0123456789abcdef01234567' >/dev/null 2>&1; then
  echo 'Validator accepted multiple JSON records.' >&2
  exit 1
fi

echo 'Release record validation accepted the valid fixture and rejected invalid fixtures.'