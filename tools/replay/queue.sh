#!/usr/bin/env bash
set -euo pipefail

go test -count=1 ./rpc -run '^TestArchivedSystemIntervals$/^queue$'
go test -count=1 ./node -run '^TestFullOriginQueueAndMinBond$'
cargo test --locked -p metis-execution-stf maximum_funded_prefix
