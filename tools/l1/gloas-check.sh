#!/usr/bin/env bash
# Each run observes the upgrade on a new network, from a Fulu checkpoint.
set -euo pipefail
cd "$(dirname "$0")/../.."
mkdir -p build
run=$(mktemp -d build/gloas-run.XXXXXX)
export COMPOSE_PROJECT_NAME="metisl2-gloas-$(echo "${run##*.}" | tr '[:upper:]' '[:lower:]')"
trap 'docker compose -p "$COMPOSE_PROJECT_NAME" -f tools/l1/compose.yaml down --volumes' EXIT
bash tools/l1/up.sh gloas "$run/l1"
bash tools/l1/capture.sh "$run/l1"
bash tools/l1/source-history.sh "$run/l1" "$run/history" gloas
sources="$run/l1/sources.json"
node tools/genesis/capture.mjs "$run/l1/source/authority.json" \
  "$(jq -er .bn0 "$sources")" "$(jq -er .el0 "$sources")" \
  "$(jq -er .bn1 "$sources")" "$(jq -er .el1 "$sources")" "$run/gloas-evidence.json"
