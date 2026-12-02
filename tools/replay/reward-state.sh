#!/usr/bin/env bash
set -euo pipefail

proof_file=$(mktemp)
trap 'rm -f "$proof_file"' EXIT
export METIS_REWARD_PROOFS="$proof_file"
go test -count=1 -run '^TestRewardProofs$' ./state
test -s "$proof_file"
cargo test --locked -p metis-protocol --test reward_state
