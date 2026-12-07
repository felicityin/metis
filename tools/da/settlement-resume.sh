#!/usr/bin/env bash
# Resume acceptance of Batches that are already settled: alone, inside a multi-Batch settlement, or not at all
# because another Batch was accepted at their height.
set -euo pipefail
work=$1
export METIS_DA_BIN="$PWD/$work/metis-da"
route="$work/route.json"
el=$(jq -er .el0 "$work/sources.json")
prover=$(cast wallet address --mnemonic "test test test test test test test test test test test junk" --mnemonic-index 1)
common=(--archive "$work/archive" --network "$work/source" --datadir "$work/producer")
METIS_GENESIS_SOURCE_DIR="$PWD/$work/source" METIS_MIXED_HISTORY="$PWD/$work/history" go test -count=1 -run '^TestMixedHistory$' ./node
go run ./cmd/metis-replay --network "$work/source" --datadir "$work/producer" --history "$work/history" --count 5 > "$work/head.json"

# A Batch settled alone: resuming sends nothing and reports the same record.
bash tools/da/prepare-range.sh "$work" first 2
node tools/genesis/register-checkpoint.mjs "$work" settlement-gloas --range first
cp "$work/window/settlement-gloas.json" "$work/first.checkpoint.json"
node tools/da/accept-local.mjs "$work" first gloas
cp "$work/first.accepted.json" "$work/first.submitted.json"
nonce=$(cast nonce "$prover" --rpc-url "$el")
node tools/da/accept-local.mjs "$work" first gloas --resume
cmp "$work/first.submitted.json" "$work/first.accepted.json"

# Heights 3..=5 as one Batch each, settled by a single acceptRange call.
until (( $(node tools/da/derive.mjs "$route" "$work/source" --anchor | jq -er '.accepted.H | tonumber') >= 2 )); do sleep 2; done
"$METIS_DA_BIN" prepare "${common[@]}" --route "$route" --through 5 --duration 1ns > "$work/parts.json"
test "$(jq -s length "$work/parts.json")" = 3
for h in 3 4 5; do
  jq -ce --argjson h "$h" 'select(.Manifest.startHeight==$h and .Manifest.endHeight==$h)' "$work/parts.json" > "$work/part-$h.batch.json"
  bash tools/da/prepare-range.sh "$work" "part-$h" 5 --next
  node tools/genesis/register-checkpoint.mjs "$work" settlement-gloas --range "part-$h"
  cp "$work/window/settlement-gloas.json" "$work/part-$h.checkpoint.json"
done
node tools/da/accept-batches-local.mjs "$work" part-3 part-4 part-5 > "$work/parts.accepted.json"
test "$(cast nonce "$prover" --rpc-url "$el")" = "$((nonce+1))"

# Each of them is accepted by that transaction, with the Accepted record at the end of the range.
for h in 3 4 5; do
  node tools/da/accept-local.mjs "$work" "part-$h" gloas --resume
  jq -e --slurpfile settled "$work/parts.accepted.json" '.height==5 and .transactionHash==$settled[0].transactionHash' "$work/part-$h.accepted.json" >/dev/null
done
test "$(jq -sr 'map(.acceptedID)|unique|length' "$work"/part-{3,4,5}.accepted.json)" = 1

# Another Batch ending at height 5: the height is settled, but not by this Batch.
jq '.Prepared.Manifest.lastBlockId = "0x00000000000000000000000000000000000000000000000000000000000000aa"
  | .Prepared.ID = "0x00000000000000000000000000000000000000000000000000000000000000bb"' "$work/part-5.inputs.json" > "$work/other.inputs.json"
cp "$work/part-5.checkpoint.json" "$work/other.checkpoint.json"
if node tools/da/accept-local.mjs "$work" other gloas --resume > "$work/other.log" 2>&1; then exit 1; fi
grep -q 'another Batch was accepted there' "$work/other.log"
test ! -e "$work/other.accepted.json"
test "$(cast nonce "$prover" --rpc-url "$el")" = "$((nonce+1))"
