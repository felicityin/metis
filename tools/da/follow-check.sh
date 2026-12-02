#!/usr/bin/env bash
# Build overlapping H1-H3 from an independently running Archive and publish it.
set -euo pipefail
work=$1
run=$(mktemp -d "$work/follow.XXXXXX")
go build -o "$run/metis-node" ./cmd/metis-node
admin=$(node --input-type=module -e 'import {createServer} from "node:net";const s=createServer();s.listen(0,"127.0.0.1",()=>{console.log(s.address().port);s.close()})')
peer=$("$run/metis-node" init --role archive --dir "$run/node" --network "$work/source" --listen /ip4/127.0.0.1/udp/0/quic-v1 --admin-port "$admin")
go run ./cmd/metis-replay --datadir "$run/node" --network "$work/source" --history "$work/history" --count 3 > "$run/head"
"$run/metis-node" run --dir "$run/node" > "$run/node.log" 2>&1 &
node_pid=$!
builder=
cleanup(){
  if [[ -n "$builder" ]]; then kill "$builder" 2>/dev/null || true; wait "$builder" || true; fi
  kill "$node_pid" 2>/dev/null || true; wait "$node_pid" || true
}
trap cleanup EXIT
origin="http://127.0.0.1:$admin/node/$peer"
until curl -fs "$origin/ready" >/dev/null; do kill -0 "$node_pid"; sleep 0.1; done
"$METIS_DA_BIN" follow --node "$origin" --route "$work/route.json" --network "$work/source" --archive "$run/tasks" --duration 1s --listen 127.0.0.1:0 > "$run/listen" &
builder=$!
until [[ -s "$run/listen" ]]; do kill -0 "$builder"; sleep 0.1; done
api="http://$(cat "$run/listen")"
deadline=$((SECONDS+60))
until id=$(curl -fs "$api/batches" | jq -er '.IDs[0]'); do
  kill -0 "$builder"; ((SECONDS < deadline)); sleep 0.2
done
curl -fs "$api/batches/$id" | jq -e --slurpfile head "$run/head" '.Manifest.startHeight==1 and .Manifest.endHeight==3 and .Manifest.lastBlockId==$head[0].BlockID' >/dev/null
"$METIS_DA_BIN" publish "$id" --prepared "$api" --el "$(jq -r .el0 "$work/sources.json")" --contract "$(jq -r .address "$work/route.json")" --journal "$work/journal" --key "$work/relay.key"
