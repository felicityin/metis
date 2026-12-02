#!/usr/bin/env bash
set -euo pipefail

go test -count=1 ./rpc -run '^TestArchivedWitnessRPC$'
go test -count=1 ./rpc -run '^TestArchivedSystemIntervals$/origin'
bash tools/replay/minbond.sh
bash tools/replay/queue.sh
go test -count=1 ./node -run '^Test(FullBlockSystemWork|FullBlockStateInterval|MixedIntervalReadOnlyWitness|BlockEndWitness|WitnessRPCRetention)$'
cargo test --release --locked -p metis-execution-stf
