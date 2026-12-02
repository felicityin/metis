# Bidirectional Bridge and Executor

## Execute M→E Messages from a Static Mirror

The wallet reads the Ethereum RPC endpoint, chain ID, Genesis execution block hash, Dispatcher, Finality, HistoryRegistry, and Settlement addresses, and the network, instance, and Settlement Profile identities from approved deployment configuration. The devnet saves this configuration as `static-wallet.json`. The tree identity is derived from the source domain, Outbox instance, commitment version, and Epoch capacity. For execution spanning instances, the wallet configuration must also include the approved predecessor and successor source domains and the execution height of the cutover.

```sh
node tools/bridge/static-wallet.mjs "$WALLET_ROUTE" "$STATIC_ORIGIN" "$TREE_ID" "$EPOCH" "$SOURCE_NONCE" "${WIDTH:-1}"
```

`STATIC_ORIGIN` points to an HTTP directory that serves `v1/` objects directly. For one range, `rootRef` identifies the historical root and evidence. For multiple ranges, use `rootRefs`. The `transactions` array lists the target address, calldata, and amount in dependency order. If the destination chain has yet to register finality for that Accepted record, first sign `authenticateAcceptedFinality` and wait for a successful receipt. Run the same command again to simulate and sign `execute`. A root that has already been authenticated can be used directly. For consecutive messages in one Epoch, specify WIDTH to build one `executeRange` transaction. For multiple ranges, pass `--ranges ranges.json` in place of the tree, Epoch, and nonce arguments. The JSON array lists each range's `tree`, `epoch`, `nonce`, and `width` in execution order and encodes integers as decimal strings. The user pays Ethereum gas. The SDK verifies the message leaf, root, historical MPT proof, and authentication materials. The Ethereum contracts validate finality, message authorization, and terminal state.

Start the standalone Executor with `go run ./cmd/metis-executor serve --config run/service.json`. Proof publication and E→M worker accounts can run independently or in one deployment. Query runtime status and the durable ledger by direction. [Service Configuration and Recovery](../../cmd/metis-executor/publication.md) / [Transactions and Budgets](../../cmd/metis-executor/transactions.md) / [M7 Acceptance Matrix](../plans/m7.md#acceptance-evidence)

The AWS SDK default credential chain supplies runtime credentials for both KMS worker accounts and S3 publication. It supports temporary credentials from the environment, shared AWS profiles, and deployment roles. To use the current identity, run the command above directly. To use a named profile, run `AWS_PROFILE=executor go run ./cmd/metis-executor serve --config run/service.json`. The transaction key's region comes from `KMSKeyARN`. Object storage uses the region, bucket, and endpoint in the publication configuration.

## Recover an E→M Reserve Incident

Set `ReserveDirectory` to the persistent incident directory shared across working-account rotations on the target deployment. When a native principal release reports insufficient reserve, list the affected mappings and amounts. After replenishing the reserve, supply the exact key printed by the list command.

```sh
go run ./cmd/metis-executor reserve list --config operator.json
go run ./cmd/metis-executor reserve recover "$INCIDENT_KEY" --config operator.json
```

Recovery checks the target chain, dispatcher, installed head, current outcomes, mapping and available principal. A failed check leaves the incident open. After successful recovery the normal scheduler checks the same prerequisites again before authorizing delivery.

## Claim Execution Fees and Refund Principal

`node tools/bridge/prepare-claim.mjs "$METIS_RPC" latest "$RECIPIENT" [AMOUNT_WEI]` reads the registry Owner and claimable amount at the same execution block. It returns the transaction to sign and the block hash. Omit the amount to claim the entire balance. The balance continues to accrue after an execution address is rotated or revoked. Once ownership transfers, the new Owner can claim all pending fees.

`node tools/bridge/prepare-refund.mjs "$ROUTE" e2m "$MESSAGE_ID" "$HEIGHT" "$ACCEPTED_ID"` checks the Metis destination state against the specified Accepted record. For the reverse direction, use `m2e "$MESSAGE_ID" "$ORIGIN_ID"` to check Ethereum destination state. Both forms accept a verified refund index directory as the final argument. When eligible, the wallet returns a transaction that any account can submit. The contract pays the principal to the recipient fixed by the source message.

See the controlled deployment and message and asset reproduction steps in [M6](../plans/m6.md#acceptance-evidence) and [M7](../plans/m7.md#acceptance-evidence).
