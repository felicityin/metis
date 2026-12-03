# Genesis and Local Ethereum L1

## Build Fresh Genesis Offline

Restore locked dependencies and run these commands from the repository root. Use a new data directory for initialization. Subsequent verification reads its `genesis/cl`, `genesis/el`, and `genesis/state` directories.

```sh
make contracts-build
go run ./cmd/metis-node genesis authenticate --network spec/genesis
go run ./cmd/metis-node genesis build --network spec/genesis
go run ./cmd/metis-node genesis init --network spec/genesis --datadir build/fresh
go run ./cmd/metis-node genesis verify --network spec/genesis --datadir build/fresh
```

The network directory contains `manifest.json`, `authority.json`, `evidence.json`, and the approved `commitments.json`. The Manifest declares the instance identity, EVM ChainID, registered ExecutionProfileID, roles, and initial funds. The development fixture derives role addresses and signing identities from local development scalars 1–9. Run `genesis build --network DIRECTORY` to rebuild candidate commitments independently. After approval, save them in the directory as `commitments.json`. Use `genesis records` to export CL SSZ preimages, keys, object roots, and membership proofs. [Genesis Build and Startup Specification](../design/protocol/governance.md#551-independent-genesis-and-initial-roles)

To recapture evidence, run a local Fulu/Osaka PoS network with a Beacon node serving the light client API and a reference CL/EL pair that verifies finality and execution independently. Choose an independent trusted checkpoint for the new instance. Record the actual execution Genesis hash, chain configuration, Beacon Genesis, and fork schedule in the source authority file. The capture tool verifies the network of both pairs, checks the same finalized Beacon header’s non-optimistic status and verifies its execution block on the reference nodes, and writes the output file after offline verification succeeds. Each capture may produce a new valid Anchor.

```sh
node tools/genesis/capture.mjs "$NETWORK/authority.json" "$BEACON" "$EXECUTION" \
  "$REFERENCE_BEACON" "$REFERENCE_EXECUTION" "$NETWORK/evidence.json"
go run ./cmd/metis-node genesis authenticate --network "$NETWORK"
```

## Start Local Ethereum L1

Install Docker Compose, Go, Bash, curl, jq, and OpenSSL. Live tests also require Node.js and the contract dependencies installed by `make bootstrap`.

New L1 devnets use Ethereum's `minimal` preset by default. To use the mainnet preset, set `L1_PRESET=mainnet` on the chain creation command, for example `make contracts-build && L1_PRESET=mainnet bash tools/l1/window/run.sh`. On restart, the script reads the preset from the existing Genesis. Each preset uses matching Prysm Beacon and Validator builds. Each test scenario sets its own slot duration, fork epochs, and validator count.

On first startup, `bash tools/l1/up.sh` installs and caches ethgen v0.0.3 by default. It uses `--consensus-param SLOT_DURATION_MS=3000` to generate Fulu/Osaka Genesis data with 3-second slots and keys for 128 development validators. Two geth v1.17.11 execution nodes pair with Prysm Beacon nodes. The `minimal` preset selects the `develop-minimal-844d8b8` Prysm images, and the `mainnet` preset uses Prysm v7.3.2. The Prysm Validator imports the EIP-2335 keys and submits duties to the primary Beacon node over gRPC. The two Beacon nodes peer at fixed addresses and serve the light client API. Node databases and validator slashing protection records are stored in their respective Compose volumes. Wallets and captured evidence are stored in the devnet directory.

```sh
bash tools/l1/up.sh
make contracts-build
bash tools/l1/capture.sh
bash tools/l1/normal-live.sh
docker compose -f tools/l1/compose.yaml down
```

`bash tools/l1/up.sh` writes the loopback API addresses of both pairs to `build/l1/sources.json`. The capture script waits for both pairs to confirm the same executed finalized checkpoint, uses the existing capture tool to verify proofs, and writes the chain's authority, evidence, and Metis Genesis commitments to `build/l1/source/`. `normal-live.sh` then signs, exports, and independently replays 100 NORMAL blocks against the live chain. First finality takes several epochs. To prepare only the source, run `bash tools/l1/up.sh && make contracts-build && bash tools/l1/capture.sh`. [Compose Configuration](../../tools/l1/compose.yaml) / [History Authentication and Capture](../../tools/genesis/capture.mjs)

`docker compose -f tools/l1/compose.yaml down` stops this project's containers and preserves chain data. Run `bash tools/l1/up.sh` later to resume the same chain. To reverify exported records after stopping L1, use the history directory printed by the live test and a new database directory.

```sh
go run ./cmd/metis-replay --network build/l1/source --history "$HISTORY_DIR" --datadir build/live-replay --expected-head "$HISTORY_DIR/head.json"
```

## L1 Source Synchronization and the Public Publication Plan

The Fulu-to-Gloas acceptance evidence covers devnet construction, cross-checking both sources before signing, and offline replay. [M4 Cross-Fork Source Acceptance](../plans/m4.md#gloas-cross-fork-source-publication)

After running `bash tools/l1/up.sh && make contracts-build && bash tools/l1/capture.sh` on the two-node Fulu/Osaka devnet, capture finalized successors to the authenticated parent Anchor continuously. On restart, the synchronizer verifies the existing archive from Genesis before resuming capture. Each update retains the proof needed from the trusted starting point, complete execution headers, and both successor hash chains.

```sh
go run ./cmd/metis-l1-sync --source build/l1/source --references build/l1/sources.json --archive build/l1/history
go run ./cmd/metis-l1-sync --verify --source build/l1/source --archive build/l1/history
```

`bash tools/l1/source-history.sh` uses two successors to drive real auctions and L1Origin user transactions. It publishes the capture directory once Go and Rust replay pass. Pass a nonexistent output path as the second argument to specify the destination. Run `make contracts-build && bash tools/replay/source.sh` offline to reverify the bundled signed history, source replacement, and installation recovery. [M4 Acceptance Evidence](../plans/m4.md#fulu-source-publication-and-parent-projection)
