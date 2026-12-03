# Standalone Full and Archive Nodes

## Initialization and Synchronization

Run `make metis-node-build`. Distribute `build/metis-node`, the matching `contracts/out/`, and the approved network directory to each deployment directory. At initialization, use `--network` to select the network and `--artifacts` to specify the contract artifacts. The node saves the network directory and checks the Genesis materials and local databases on restart.

Initialize each of the two Archive nodes in its own data directory. Set `LISTEN` to the local QUIC listen multiaddr and `ANNOUNCE` to a QUIC multiaddr that other nodes can dial. Set `SEED` to a public node address on the same network, including `/p2p/<PeerID>`. Pass `--seed` more than once to provide multiple addresses. To join an existing loopback devnet, first start a public node on the Gateway's host, using the Gateway's loopback address as its seed. Give other machines the public node's reachable advertised address.

```sh
build/metis-node init --role archive --dir data/archive --network "$SOURCE" \
  --listen "$LISTEN" --announce "$ANNOUNCE" --seed "$SEED"
build/metis-node run --dir data/archive
```

You can also put the initialization options in JSON. For example, save the following as `archive.json`, replace the Genesis path and listen address, and run `build/metis-node init --config archive.json`.

```json
{
  "Dir": "data/archive",
  "Role": "archive",
  "Network": "data/approved-genesis",
  "Listen": "/ip4/127.0.0.1/udp/24900/quic-v1"
}
```

Fields supplied by defaults or the CLI are optional. Explicit CLI flags override JSON. Each of `--seed` and `--archive` replaces the entire corresponding list. JSON accepts `Seeds`, `Archives`, `AdminPort`, and a nested `History` object. Unknown fields and type errors are rejected. Lists and optional history windows accept `null` for unset values. Relative paths resolve against the command's working directory. Initialization writes `network.json` into the data directory, and subsequent startup and maintenance commands read it.

Add both Archive PeerIDs from initialization to the Full configuration. The DHT resolves each identity to its actual address. The admin endpoint binds to loopback. Set a separate `--admin-port` for each node running on the same host. Use a second terminal to query status or prune.

```sh
build/metis-node init --role full --dir data/full --network "$SOURCE" \
  --listen "$LISTEN" --announce "$ANNOUNCE" --seed "$SEED" \
  --archive "$ARCHIVE_A" --archive "$ARCHIVE_B"
build/metis-node run --dir data/full
```

```sh
build/metis-node status --dir data/full
build/metis-node prune --dir data/full --from 2 --to 4
```

See [Node logs, metrics and traces](node-observability.md) for the metric dictionary, startup flags and diagnostic queries.

The local `GET /status` endpoint returns the role, PeerID, installed `Head`, and sync status. `L1Source` reports the published and applied source roots, Beacon slot, execution block number, and timestamp. `GET /metrics` reports H/S/E, source time, sync status, background stream and byte budgets, and cumulative rejections. `Head.H` and `Head.E` are the last successfully installed native and execution heights. `checking_source` indicates that source checks are in progress. `syncing` means local replay has advanced, and `waiting_header` means a responding source supplied no height that can be installed next. For `waiting_source`, check seed nodes, advertised addresses, and reachability. For `blocked_history`, check `Source` and `Reason` and inspect the signed record and Witness at the next height on that source. `safety_halt` indicates that consensus recorded an authenticated conflict. `Source` identifies the history source tried during synchronization. The last Common Head is still available after restart, with an empty source. Pruning requires exactly two independent archives. Once both replays succeed, the command returns the range and the Common Head at its end.

## Run a Node in Docker

Set `METIS_IMAGE_TAG` to the published tag and `SOURCE` to the absolute path of the approved network directory. This example publishes QUIC on UDP port 24900. Set `ANNOUNCE` to the reachable QUIC multiaddr and `SEED` to a public peer on the same network.

```sh
image="ghcr.io/metisl2/metis/metis-node:$METIS_IMAGE_TAG"
docker pull "$image"
docker volume create metis-node-data
docker run --rm --mount type=volume,src=metis-node-data,dst=/data \
  --mount "type=bind,src=$SOURCE,dst=/network,readonly" "$image" \
  init --role archive --dir /data/node --network /network \
  --listen /ip4/0.0.0.0/udp/24900/quic-v1 --announce "$ANNOUNCE" --seed "$SEED"
docker run -d --name metis-node --mount type=volume,src=metis-node-data,dst=/data \
  --mount "type=bind,src=$SOURCE,dst=/network,readonly" \
  --publish 24900:24900/udp "$image" run --dir /data/node
docker exec metis-node metis-node status --dir /data/node
```

Use [Docker Images](../development.md#docker-images) to build a local image and substitute its tag above.

## Start a Full Node from a Finalized Snapshot

Stop the exporting Archive node. Transfer the snapshot after the new Full node completes `init` and before its first `run`. On both sides, use the locally approved Settlement route, the independently verified HistoryRegistry registration ID, and the selected AcceptedID.

```sh
build/metis-node snapshot --dir data/archive export checkpoint.json \
  --route "$ROUTE" --checkpoint-id "$CHECKPOINT_ID" --accepted-id "$ACCEPTED_ID" \
  --registration "$REGISTRATION" --evidence "$ACCEPTED_EVIDENCE"
build/metis-node snapshot --dir data/full import checkpoint.json \
  --route "$ROUTE" --checkpoint-id "$CHECKPOINT_ID" --accepted-id "$ACCEPTED_ID"
build/metis-node run --dir data/full
```

The Full node accepts records starting at the height after the anchor. If installation is interrupted, restart with the same directory. Query an Archive node for history before the anchor. [M5.3.10 Acceptance Evidence](../plans/m5.md#dual-root-snapshot-and-post-anchor-replay)

## History Retention

Nodes store execution state in a Path MPT. Rebuild old-format data directories from authenticated history. A Full node can also import an authenticated dual-root snapshot into a new directory.

By default, a Full node retains Witness data for the latest 1,024 consensus heights, and state and proofs for the latest 2,048 consensus heights and 1,024 execution heights. FilterMaps indexes roughly 65,536 execution blocks, and transaction hashes are indexed for the entire history by default. Nodes retain raw execution data locally. Log queries outside index coverage scan receipts. Archive and signing nodes retain everything by default.

Use `metis-node init --history.mode full|archive` to select a retention policy. The Full network role defaults to `full` and can use `archive` to keep all local Witness and state data. The Archive network role and signing nodes use `archive`. Recover pruned data from authenticated history.

At initialization, set `--history.witness`, `--history.cl-state`, `--history.state`, `--history.logs`, `--history.logs.disable`, and `--history.transactions` as needed. For an existing node, edit `History` in `network.json` and restart. Set the mode in `History.Mode`. The corresponding configuration fields are `Witness`, `CLState`, `State`, `Logs`, `DisableLogs`, and `Transactions`. A zero Witness window disables automatic pruning. Set both state windows to zero to retain all state. A zero log or transaction index window indexes all local history for that index.

Before a Full node can reclaim old dual-root state, set `--history.settlement-route` to the approved settlement route and `--history.finality-evidence` to the directory where the settlement observer stores registration and Accepted evidence. The observer publishes `settlement-heads.json` into the node directory with the registered checkpoint identity and strict DA Safe progress. Pin two independent archives with `--archive`. When any of these inputs are missing, sync continues and reclamation waits for the gate. Run `metis-node status --dir data/full` to see actual coverage and the reason for waiting. [Retention and Reclamation Rules](../../node/state_rotation.go)

After deploying to independent hosts, record the on-site results in [Cross-Host Recovery Acceptance](../release.md#cross-host-recovery).
