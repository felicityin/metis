#!/usr/bin/env bash
set -euo pipefail

bash tools/replay/archive.sh normal
go test -count=1 ./execution ./consensus ./node ./rpc
cargo test --locked -p metis-protocol --test genesis_state --test payload --test normal
