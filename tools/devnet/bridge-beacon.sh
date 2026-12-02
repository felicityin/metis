#!/usr/bin/env bash
# Preserve Prysm's actual Gloas tip and revalidate its signed envelope on both execution clients.
set -euo pipefail
action=$1
work=$2
record="$work/beacon-resume.json"
if [[ $action == capture ]]; then
  project=${COMPOSE_PROJECT_NAME:?}
  validator="$project-validator-1"
  if [[ $(docker inspect -f '{{.State.Running}}' "$validator") != true ]]; then
    [[ -s "$record" ]] && exit 0
    echo 'Cannot capture an agreed Ethereum head from stopped validators' >&2; exit 1
  fi
  bn0=$(jq -er .bn0 "$work/sources.json")
  bn1=$(jq -er .bn1 "$work/sources.json")
  # Let any just-published blobs enter the chain before looking for an empty tip.
  for ((attempt=0;attempt<12;attempt++)); do
    docker stop "$validator" >/dev/null
    for ((i=0;i<45;i++)); do
      root=$(curl -fsS "$bn0/eth/v1/beacon/headers/head" | jq -er 'select(.execution_optimistic==false).data.root') || { sleep 1; continue; }
      other=$(curl -fsS "$bn1/eth/v1/beacon/headers/head" | jq -er 'select(.execution_optimistic==false).data.root') || { sleep 1; continue; }
      if [[ $root == "$other" ]]; then
        if curl -fsS "$bn0/eth/v2/beacon/blocks/$root" | jq -e '.version=="gloas" and .data.message.body.signed_execution_payload_bid.message.blob_kzg_commitments==[]' >/dev/null; then
          if curl -fsS "$bn0/eth/v1/beacon/execution_payload_envelopes/$root" |
            jq -e --arg root "$root" 'select(.data.message.beacon_block_root==$root) | {root:$root,envelope:{signed_execution_payload_envelope:.data,kzg_proofs:[],blobs:[]}}' > "$record.tmp"; then
            mv "$record.tmp" "$record"; exit 0
          fi
        fi
        break
      fi
      sleep 1
    done
    docker start "$validator" >/dev/null
    sleep 4
  done
  echo 'Timed out waiting for both reference chains to agree on an executed Gloas head' >&2; exit 1
fi
[[ $action == restore ]]
bn=$3
root=$(jq -er .root "$record")
for ((i=0;i<120;i++)); do
  header=$(curl -fsS --max-time 4 "$bn/eth/v1/beacon/headers/head") || { sleep 1; continue; }
  if [[ $(jq -r .data.root <<<"$header") == "$root" ]]; then
    if jq -e '.execution_optimistic==false' <<<"$header" >/dev/null; then exit 0; fi
    jq -c .envelope "$record" | curl -fsS --max-time 10 -H 'Content-Type: application/json' -H 'Eth-Consensus-Version: gloas' -H 'Eth-Blob-Data-Included: true' --data-binary @- "$bn/eth/v1/beacon/execution_payload_envelopes" >/dev/null || true
  fi
  sleep 1
done
echo "Prysm did not revalidate the saved Ethereum head $root" >&2; exit 1
