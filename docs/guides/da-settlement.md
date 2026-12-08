# Replay DA and Settlement

## Building, Publishing, and Recovering

Build the tools, then run the Builder against the administrative API of a running node to read joint commits. A Publisher in a separate process can claim a particular Batch and index. The variables identify the node admin endpoint, deployment route, approved Genesis directory, Prepared service, EL, Settlement address, and publication key file.

```sh
go build -o build/metis-da ./cmd/metis-da
build/metis-da follow --node "$NODE_ADMIN" --route "$ROUTE" --network "$SOURCE" --archive build/prepared
build/metis-da publish "$BATCH_ID" --index 0 --prepared "$PREPARED" --el "$EL" --contract "$SETTLEMENT" --key "$KEY_FILE" --journal build/publications
node tools/da/derive.mjs "$ROUTE" "$SOURCE" build/recovered
```

After the publication process exits, run `build/metis-da publication-status "$BATCH_ID" --journal build/publications --network "$ETH_GENESIS_HASH" --contract "$SETTLEMENT"` to read the broadcast and receipt history offline by publisher and index. `LastCheckedAt` records the most recent check.

`GET /batches?after=0` lists frozen jobs. `GET /batches/{id}` and `GET /batches/{id}/blobs/{index}` return the Manifest and ordered Blob data. For offline builds, use `prepare --datadir ... --through ...`, then expose reads through a separate `serve --archive ...` process. The recovery route contains `execution`, `beacon`, `address`, `genesisHash`, `settlementProfile`, and `fromBlock`. Configure `archives` to retrieve missing Blobs. The recovery command also accepts an optional authenticated history directory and `--watch`.

The deployment obtains its source height table with `go run ./cmd/metis-node genesis source-profiles --network "$SOURCE"`. A network with one Profile has one row beginning at H1. A scheduled activation starts a new batch. The Publisher journal retains every signed transaction for a BatchID and offset. Rerun the same publication command after an uncertain response. The Publisher checks the canonical receipts and matching registry events before deciding whether to replay, replace or allocate another nonce.

On restart, `follow` checks the configured network and settlement instance against the archive before opening the listener. During a source or route outage it keeps serving frozen batches. A collecting batch with at least one record seals at its original deadline. An empty batch waits for its first record. Before continuing a new batch, the Builder checks the Accepted parent against the installed source again. A conflicting record or route identity stops collection.

## Run DA in Docker

Set `METIS_IMAGE_TAG` to the published tag, and set `SOURCE` and `ROUTE` to the absolute paths of the approved network directory and Settlement route file. To follow a [node container](full-and-archive.md#run-a-node-in-docker), share its network namespace so the Builder can reach the loopback admin API. Set `NODE_ADMIN` to the node's loopback admin URL as seen inside that namespace.

```sh
image="ghcr.io/metisl2/metis/metis-da:$METIS_IMAGE_TAG"
docker pull "$image"
docker volume create metis-da-data
docker run -d --name metis-da --network container:metis-node --stop-timeout 20 \
  --mount type=volume,src=metis-da-data,dst=/data \
  --mount "type=bind,src=$SOURCE,dst=/network,readonly" \
  --mount "type=bind,src=$ROUTE,dst=/route.json,readonly" "$image" \
  follow --node "$NODE_ADMIN" --route /route.json --network /network --archive /data/prepared
```

Run a Publisher with `publish` as its container command. With the Builder configuration above, use `--network container:metis-node` and pass `--prepared http://127.0.0.1:8080` to `publish`. Mount the publication key read-only and put the journal on a persistent volume. For settlement observation or Accepted evidence requests, use `--entrypoint node` and pass `tools/da/derive.mjs` or `tools/da/accepted.mjs` and its arguments after the image name. Use container paths for all mounted inputs and output directories. [Local image builds](../development.md#docker-images)

## Settlement Observation and Strict DA Safe

Read, request, and reuse historical evidence by AcceptedID. Run `node tools/da/accepted.mjs` for the argument order. To derive tags continuously for a running node, run `node tools/da/derive.mjs ROUTE GENESIS_DIR REPLAY_DB HISTORY --watch --evidence EVIDENCE_DIR --index-dir NODE_DIR`. Use a separate replay directory for the derivation process as `REPLAY_DB`. [Settlement Design](../design/da-settlement/finality.md#13-node-synchronization-safe-head-and-finalitytracker) / [Acceptance Evidence](../plans/m5.md#continuous-settlement-and-record-specific-finality)

Call `metis_getSettlementHeads` on the Full node's RPC. Applications read the `number` and `hash` in `executionTags.safe` and `executionTags.finalized` and can compare them with the corresponding `eth_getBlockByNumber` tags. Operators read `officialDARecovery.height`, the highest contiguous recovered consensus height H, and `next`. If `next` identifies H1–H2 with `reason=dataUnavailable` and `blobIndex=0`, retrieve the first Blob from the archive using the returned BatchID. For `publicationIncomplete`, check the official publications within that Safe view. For `validationFailed`, check the original copies and Replay inputs. A response with only the next height means the observer has yet to identify the blocking Batch. After recovery, query the same API to see the advanced cursor and new next height.

The controlled Fulu runs cover real Blob publication, recovery against a separate CL/EL pair, continuous settlement from Fulu to Gloas, and rollback on reorg. [M5 Acceptance Evidence](../plans/m5.md#acceptance-evidence)

## Rolling Out a Proof Configuration

`L1Settlement` accepts a range proof under an approved proof configuration (`proofConfigs`); the Prover names one in `acceptRange`. A configuration holds the aggregation program key, the range and DA program key commitments and the rollup configuration hash. Any of them changing — a rebuilt program, a new Ziren version, a Hub upgrade height, a scheduled Outbox successor, a new L1 authority — needs a new configuration. So does an upgrade of `L1Settlement` that moves `batchBlobCount` or `publications`: the aggregation program reads both in the settlement's storage at fixed slots (`BATCH_BLOB_COUNT_SLOT`, `PUBLICATIONS_SLOT`) and has to be rebuilt with the new ones.

Approving a configuration selects which programs can authorize a settlement, so it is not an Owner function. Only the protected upgrade path approves or retires one: the upgrade owner has the proxy's `ProxyAdmin` call `upgradeAndCall` with the implementation already in place and the call as data. The implementation, its address and its code do not change. At most two configurations are accepted at a time: the current one (`currentProofConfig`), and the one it replaced (`previousProofConfig`) until its retirement time. [Settlement Design](../design/contracts/settlement.md#53-stateanchor-and-atomic-acceptrange)

1. **Compute the values.** Start the Prover built with the new programs against the new network configuration; it logs `da_vkey`, `range_vkey`, `aggregation_vkey` and `rollup_config_hash` as `programs set up` before it checks the settlement, then stops because the name is not approved. The rollup configuration hash is `rollupConfigHash(RollupConfig)` of `SettlementRange.sol` and must carry this settlement's `outboxDomain`, `successorOutboxDomain` and `outboxActivationE`; the contract does not check that.
2. **Approve the configuration** under a new name, as upgrade owner. Give the L1 timestamp from which the configuration it replaces is rejected; choose it to cover the proofs the old Prover still has to submit. A name cannot be approved twice.

    ```sh
    NAME=$(cast keccak "metis_2026_12_ziren_2_2")
    RETIRES_AT=$(($(date +%s) + 7 * 86400))
    # ERC-1967 implementation and admin slots of the settlement proxy.
    IMPLEMENTATION=$(cast parse-bytes32-address "$(cast storage "$SETTLEMENT" \
      0x360894a13ba1a3210667c828492db98dca3e2076cc3735a920a3ca505d382bbc)")
    PROXY_ADMIN=$(cast parse-bytes32-address "$(cast storage "$SETTLEMENT" \
      0xb53127684a568b3173ae13b9f8a6016e243e63b6e8ee1178d6a717850b5d6103)")
    CALL=$(cast calldata "approveProofConfig(bytes32,(bytes32,bytes32,bytes32,bytes32),uint64)" \
      "$NAME" "($AGGREGATION_VKEY,$RANGE_VKEY_COMMITMENT,$DA_VKEY_COMMITMENT,$ROLLUP_CONFIG_HASH)" "$RETIRES_AT")
    cast send "$PROXY_ADMIN" "upgradeAndCall(address,address,bytes)" "$SETTLEMENT" "$IMPLEMENTATION" "$CALL"
    cast call "$SETTLEMENT" "currentProofConfig()(bytes32)"                                          # $NAME
    cast call "$SETTLEMENT" "proofConfigs(bytes32)(bytes32,bytes32,bytes32,bytes32)" "$NAME"
    cast call "$SETTLEMENT" "proofConfigRetiresAt(bytes32)(uint64)" "$OLD_NAME"                      # $RETIRES_AT
    ```

    For an upgrade owner that is not an EOA, execute the `upgradeAndCall` from that account. Behind a timelock it is a scheduled operation with the `ProxyAdmin` as target: compute `RETIRES_AT` from the time it will execute, not from now, and note that a withdrawal with a past time also waits for the delay. If the configuration before the replaced one was still accepted, this retires it at once.
3. **Start a Prover on the new configuration** (`PROOF_CONFIG_NAME=$NAME`). With a real backend it refuses to start unless its own keys and rollup configuration hash equal the approved ones. Both configurations are accepted until the retirement time, so settlement does not pause.
4. **Stop the old Prover** once the new one has settled a range (`RangeAccepted`). From the retirement time on, the old configuration reads as all zero and a proof under it is rejected; nothing has to be deleted. Proofs the old Prover had not submitted by then are made again under the new configuration.

    The configuration approved at initialization is named `keccak256("metis_genesis_proof_config")`.

To withdraw the current or the previous configuration at once, for example for a faulty program, call `retireProofConfig(bytes32,uint64)` the same way with a time that has passed. Settlement stops until a Prover runs on an accepted configuration. The same call moves a retirement time that is still ahead. `ProofConfigApproved` and `ProofConfigRetired` events record the history. Only approved Provers (`setProver`) can submit under any configuration; the Owner manages them and the DA publishers, but no configuration.
