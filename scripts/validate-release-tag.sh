#!/usr/bin/env bash
set -euo pipefail

if [[ $# -ne 1 ]]; then
  echo "Usage: $0 RELEASE_TAG" >&2
  exit 2
fi

release_tag=$1
if [[ ! "$release_tag" =~ ^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]]; then
  echo 'Release tags must use stable vMAJOR.MINOR.PATCH form.' >&2
  exit 1
fi