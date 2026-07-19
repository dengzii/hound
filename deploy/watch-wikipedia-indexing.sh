#!/usr/bin/env bash
set -euo pipefail

qdrant_url="${QDRANT_URL:-http://127.0.0.1:6333}"
collection="${QDRANT_COLLECTION:-wikipedia}"
interval="${WATCH_INTERVAL:-10}"
once=false

case "${1:-}" in
  "") ;;
  --once) once=true ;;
  *)
    echo "usage: $0 [--once]" >&2
    exit 2
    ;;
esac

if [[ ! "$collection" =~ ^[A-Za-z0-9._-]+$ ]]; then
  echo "QDRANT_COLLECTION contains unsupported characters: $collection" >&2
  exit 2
fi
if [[ ! "$interval" =~ ^[1-9][0-9]*$ ]]; then
  echo "WATCH_INTERVAL must be a positive integer: $interval" >&2
  exit 2
fi
if ! command -v jq >/dev/null 2>&1; then
  echo "jq is required to display Qdrant indexing status" >&2
  exit 127
fi

curl_args=(--fail --silent --show-error --header "Accept: application/json")
if [[ -n "${QDRANT_API_KEY:-}" ]]; then
  curl_args+=(--header "api-key: ${QDRANT_API_KEY}")
fi

while true; do
  if [[ -t 1 ]]; then
    printf '\033[2J\033[H'
  fi
  date -Is
  curl "${curl_args[@]}" "${qdrant_url%/}/collections/${collection}" |
    jq '.result | {
      status,
      optimizer_status,
      points_count,
      indexed_vectors_count,
      index_progress_percent: (if .points_count > 0 then ((.indexed_vectors_count * 10000 / .points_count | floor) / 100) else 100 end),
      indexing_threshold: .config.optimizer_config.indexing_threshold,
      indexing_deferred: (.config.optimizer_config.indexing_threshold == 0),
      segments_count,
      update_queue
    }'

  if [[ "$once" == true ]]; then
    break
  fi
  sleep "$interval"
done
