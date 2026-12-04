#!/usr/bin/env bash
set -euo pipefail

node integration/devnet/network-isolation.mjs
go test -count=1 ./internal/noderun -run '^TestCrossNetworkHistory$'
