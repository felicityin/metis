#!/usr/bin/env bash
# Continue the finished Generic chain from its signed tip; keep both source roots and every NORMAL record.
set -euo pipefail
work=$(cd "${1:?Generic work directory required}" && pwd)
archive="$work/eviction-observations"
out="$work/eviction"
mkdir -p "$archive" "$out"
for file in "$work"/observations/*.history.json; do
  cp -n "$file" "$archive/"
done
capture(){
  go run ./cmd/metis-l1-sync --source "$work/source" --archive "$archive" --references "$work/sources.json" --count "$1"
}
if [[ ! -f "$out/first.json" ]]; then
  node tools/bridge/eviction-send.mjs "$work" "$out/first.json"
fi
first=$(jq -er .number "$out/first.json")
for ((anchor=1;;anchor++)); do
  file=$(printf '%s/%06d.history.json' "$archive" "$anchor")
  if [[ ! -f "$file" ]]; then capture "$anchor"; fi
  height=$(jq -er .Evidence.header.number "$file")
  if ((height >= first)); then break; fi
done
if [[ ! -f "$out/second.json" ]]; then
  node tools/bridge/eviction-send.mjs "$work" "$out/second.json"
fi
# The two source roots sit a full 16-projection ring apart from their respective evictions.
capture "$((anchor+31))"
METIS_BRIDGE_RUN="$work" METIS_ORIGIN_EVICTION=online go test -count=1 ./rpc -run '^TestArchivedOriginEviction$' -v
