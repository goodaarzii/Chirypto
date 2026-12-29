#!/usr/bin/env bash
set -euo pipefail

repository_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
validator="$repository_root/scripts/validate-release-tag.sh"

for release_tag in 'v0.0.0' 'v1.2.3' 'v10.20.300'; do
  bash "$validator" "$release_tag"
done

for release_tag in '' '1.2.3' 'v1.2' 'v1.2.3-rc.1' 'v1.2.3+build.1' \
  'v01.2.3' 'v1.02.3' 'v1.2.03' 'v1.2.3-extra'; do
  if bash "$validator" "$release_tag" >/dev/null 2>&1; then
    echo "Validator accepted an invalid release tag: $release_tag" >&2
    exit 1
  fi
done

if bash "$validator" >/dev/null 2>&1; then
  echo 'Validator accepted a missing release tag.' >&2
  exit 1
fi

if bash "$validator" 'v1.2.3' 'extra' >/dev/null 2>&1; then
  echo 'Validator accepted extra arguments.' >&2
  exit 1
fi

echo 'Release tag validation accepted stable tags and rejected invalid fixtures.'