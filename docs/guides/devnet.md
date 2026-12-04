# Metis Devnet

All node types support [node logs, metrics and traces](node-observability.md).

## Five-Process Core Devnet

`make core-devnet-up` starts the Validator, two Sequencers, and two dedicated Relays. Each process keeps its own identity and database under `build/core-devnet`. First startup reuses authenticated Fulu evidence, generates a local network instance ID, and starts live auctions from that instance's Genesis. Restarts reuse the same network directory. Once the Validator's H reaches 4, export as shown below, using a path that does not already exist. A normal empty candidate bids 1 Gwei, and a candidate with pending transactions bids 2 Gwei. Signing and charging are subject to economic eligibility in the parent state.

```sh
node tools/devnet/network.mjs status
node tools/devnet/network.mjs stop relay-a
node tools/devnet/network.mjs restart sequencer-b
node tools/devnet/network.mjs start relay-a
node tools/devnet/network.mjs export validator --height 4 --output build/auction-export
make core-devnet-down
```

By default, the two Sequencers serve local JSON-RPC on ports 24713 and 24714. Submit the signed EIP-2718 transaction bytes to the receiving node. Fee estimation accepts the sender and encoded transaction, which may have an empty signature. The response includes the pinned parent block, native height, DA fee, gas estimate, and balance budget. Standard JSON receipt responses include the four historical fee fields. The transfer below uses a funded development account on a freshly created default devnet.

```sh
rpc="http://127.0.0.1:$(jq -er .RPC.HTTPPort build/core-devnet/sequencer-b/network.json)"
sender=0x6813Eb9362372EEF6200f3b1dbC3f819671cBA69
nonce=$(cast nonce --rpc-url "$rpc" "$sender")
raw=$(cast mktx 0x0000000000000000000000000000000000001234 --value 17 --gas-limit 500000 --gas-price 3000000000 --priority-gas-price 6 --nonce "$nonce" --chain 761001 --private-key 0000000000000000000000000000000000000000000000000000000000000003)
cast rpc --rpc-url "$rpc" metis_estimateTransactionFees "$sender" "$raw"
tx=$(cast rpc --rpc-url "$rpc" eth_sendRawTransaction "$raw" | jq -r .)
cast receipt --rpc-url "$rpc" "$tx"
```

The devnet script initializes the network directory with `metis-node devnet init`. It starts a single member with `metis-node devnet run --dir` and `--network` specifying the member directory and network materials respectively. Use `export --network DIR` to select the same network materials when exporting. The default is `source` under the devnet root.

To create a separate devnet, pass a new `--dir` at startup. To run it alongside an existing devnet, select an unused port range with `--base-port` on first startup. Use the same directory to check status, export, restart, or stop.

## Validator and Sequencer Signing Keys

Each core member reads `PublicKey` from the `operator.json` in its directory. It is a 33-byte compressed public key with a `0x` prefix. Devnet initialization imports the corresponding Genesis development account into `keystore/`, creates `operator.password`, and records the paths in `KeystoreDirectory` and `PasswordFile`. Relative paths resolve against the member directory. Reinitialization preserves existing configuration, accounts, and passwords. The public Genesis fixture determines the devnet's initial private keys.

For AWS KMS, set only `PublicKey` and `KMSKeyARN` in `operator.json`. Select the secp256k1 signing key corresponding to the authorized OperatorKey. The runtime identity needs `kms:GetPublicKey` and `kms:Sign` for that key. The node reads the region from the ARN and obtains credentials through the AWS SDK default chain. Start a Sequencer with an existing named profile as shown below.

```sh
AWS_PROFILE=sequencer node tools/devnet/network.mjs start sequencer-a
```

To rotate a key, keep the member's `signer/` journal, write the authorized successor's public key and key location to the same configuration file, and restart the member.

## Public Devnet

Build the node from the repository root, then use `--public` to start the core members, two Archives, and a Full node. Use the same mode and directory for status and shutdown.

```sh
make metis-node-build
node tools/devnet/network.mjs start --public --dir build/public-devnet
node tools/devnet/network.mjs status --public --dir build/public-devnet
node tools/devnet/network.mjs stop --public --dir build/public-devnet
```

The generated observer configurations set `History.Mode` to `archive` for `archive` and `archive-b`, and `full` for `full`. To refresh a stopped devnet created with the earlier configuration schema, rerun `metis-node devnet init` with the same root, mode, and port range. Initialization reuses existing identities.

The public devnet starts `archive`, `archive-b`, and `full` by default. Once the Full node installs the target height, run `node tools/devnet/network.mjs prune --public full --from 2 --to 4` to prune historical Witness data in the inclusive range. Use the same `--dir` if you specified a custom directory. The command resumes verification from the last committed progress for each archive. On success, it returns the range, both archive PeerIDs, and the verified Common Head at the end of the range.

## Public RPC

On a public Full node, use `eth_blockNumber`, `eth_getBlockByNumber`, `eth_getBlockByHash`, and `eth_getTransactionByHash` to locate transactions. Use `eth_getBalance` and `eth_call` to read balances and Registry permissions at the same execution block. `txpool_contentFrom` returns the currently executable and queued nonces for a sender.

`eth_getBlockAccessList` returns the persisted EIP-7928 BAL for the requested execution block as a JSON array. `eth_getBlockAccessListRaw` returns the same BAL as hexadecimal RLP. Both accept a block number, hash, tag, or object with `blockNumber` or `blockHash`, as in `cast rpc eth_getBlockAccessListRaw latest`. Hash lookups only read the published canonical chain. Compare the Keccak-256 hash of the RLP with `blockAccessListHash` in the execution header. Requests for `pending`, unpublished blocks, the Genesis block, or a snapshot anchor without the BAL bytes return `null`. A stored empty BAL returns `[]` or `"0xc0"`. When a block-number query on a snapshot node targets an on-chain height before its local execution header window, it returns `execution header unavailable`. [RPC Specification](../design/protocol/node.md#851-rpc-boundary) / [Acceptance Evidence](../plans/m4.md#block-access-list-rpc)

Wallets can use `eth_feeHistory` to query base fees, gas usage ratios, and priority-fee percentiles over an installed execution range. The `safe` and `finalized` tags use authenticated execution heights. The range starts no earlier than this chain's execution Genesis. [Historical Fee Acceptance](../plans/m4.md#historical-fees-for-wallets)

See the check commands and expected results in [M4 Acceptance Evidence](../plans/m4.md#acceptance-evidence).
