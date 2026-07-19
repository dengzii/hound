#!/usr/bin/env bash
set -euo pipefail

qdrant_url="${QDRANT_URL:-http://127.0.0.1:6333}"
collection="${QDRANT_COLLECTION:-wikipedia}"
threshold="${QDRANT_INDEXING_THRESHOLD:-10000}"

if [[ ! "$collection" =~ ^[A-Za-z0-9._-]+$ ]]; then
  echo "QDRANT_COLLECTION contains unsupported characters: $collection" >&2
  exit 2
fi
if [[ ! "$threshold" =~ ^[1-9][0-9]*$ ]]; then
  echo "QDRANT_INDEXING_THRESHOLD must be a positive integer: $threshold" >&2
  exit 2
fi

curl_args=(
  --fail
  --silent
  --show-error
  --request PATCH
  --header "Accept: application/json"
  --header "Content-Type: application/json"
)
if [[ -n "${QDRANT_API_KEY:-}" ]]; then
  curl_args+=(--header "api-key: ${QDRANT_API_KEY}")
fi

payload=$(printf '{"optimizers_config":{"indexing_threshold":%s}}' "$threshold")
curl "${curl_args[@]}" \
  --data "$payload" \
  "${qdrant_url%/}/collections/${collection}"
printf '\nrestored collection=%s indexing_threshold=%s\n' "$collection" "$threshold"
