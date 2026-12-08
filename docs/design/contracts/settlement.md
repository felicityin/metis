# Settlement, Historical Authentication, and Verifiers

[System Contract Specification V1.1.2](README.md) / [Design Audit Index](../README.md)

Review batches, historical facts, verification programs, and public inputs at their contract entry points.

Implementation entry: [contracts/contracts/l1/L1Settlement.sol](../../../contracts/contracts/l1/L1Settlement.sol) / [contracts/contracts/l1/HistoryRegistry.sol](../../../contracts/contracts/l1/HistoryRegistry.sol) / [contracts/contracts/l1/IProofVerifier.sol](../../../contracts/contracts/l1/IProofVerifier.sol). Development evidence: [M5 Continuous Settlement and Specific Record Finality](../../plans/m5.md#continuous-settlement-and-record-specific-finality) / [M5 Single Settlement and Resource Boundaries](../../plans/m5.md#single-transaction-settlement-and-resource-bounds).

<a id="sc-5"></a>
## 5. L1 Settlement and DA Publication

### 5.1 L1Settlement (P0) Unique Physical Authority

A single Transparent Proxy instance handles official DA registration, acceptance of one or more complete contiguous Batches per call, and immutable Accepted history. Ownership transfers in two steps. The Owner manages two independent address sets through `setDAPublisher(address,bool)` and `setProver(address,bool)`. Each call checks Owner authorization directly, emits its own event, and forbids authorizing the zero address. `publishDA` and `acceptRange` directly verify the actual `msg.sender`, and the authorized wrapper is itself the authorized principal; for ordinary computation/verification Proof, anyone can perform it, but only an authorized Prover can call the official `acceptRange` entry point. L2 roles, historical authentication submitters, and Executors do not automatically possess membership in either set. Revocation does not delete existing legal Publication/Accepted. An ordinary Owner cannot change the verification program, Accepted Cursor, root, or historical routing.

```solidity
mapping(address => bool) authorizedDAPublishers;
mapping(address => bool) authorizedProvers;
mapping(bytes32 => uint32) registeredBatchBlobCounts; // positive count = registered
mapping(bytes32 => bool) registeredPublications;
uint64 latestAcceptedHeight;
mapping(uint64 => AcceptedRecord) acceptedRecords;
// fixed GenesisAnchor / NetworkInstanceID / SettlementInstanceID and bound dependencies
```

No blob slots, variable Batch completion status, DA height cursor, PendingAccepted, independent latest anchor copy or FinalizedHeight. GenesisAnchor H=0, E=actual G; there is no fictional Genesis Accepted. Historical records are stored based on the actual accepted Range end H, one per Batch, and the existence of records is verified by valid slot/non-empty status. Query `genesisAnchor()`, `latestAcceptedHeight()`, `latestAcceptedAnchor()` (derivative GenesisAnchor with H=0), `getAcceptedRecord(endHeight)`, `getAcceptedID(endHeight)`. Unknown/intermediate height/Genesis is explicitly rejected in the Accepted query. No support is provided for the duplicate mapping between AcceptedID and Record. SC06–08, T14/T16/T17F.

### 5.2 Manifest, Publication, and Real BLOBHASH

Manifest field, 31-byte Blob Packing, Replay Commitment and Hash domain follow DA/ZK §4–7; Solidity logic fields are as follows:

```solidity
struct BatchManifest {
    bytes32 networkInstanceId;
    bytes32 settlementProfileId;
    bytes32 sourceProtocolProfileId;
    uint32 daCodecVersion;
    uint64 startHeight;
    uint64 endHeight;
    bytes32 parentBlockID;
    bytes32 lastBlockID;
    bytes32 replayCommitment;
    uint64 encodedLength;
    bytes32[] blobVersionedHashes;
}
```

`BatchID = Keccak256(abi.encode(DOMAIN_BATCH, BatchManifest))`. Non-empty continuous H, start≥1, actual full length, canonical Blob count and order, approved Profile and resource constraints; no reference to future Publication/Proof/Accepted, full canonical ABI is strictly decoded and reencoded. The actual full Blob, compression, and Record/Replay correctness are verified by DA Guest/complete Proof, not by unverified publisher. `PublicationID = Keccak256(abi.encode(DOMAIN_PUBLICATION, SettlementInstanceID, BatchID, BlobOffset, OrderedBlobVersionedHashes))`.

```solidity
function publishDA(bytes32 batchID, uint32 blobOffset, uint32 blobCount,
                   bytes calldata manifest) external;
event BatchRegistered(bytes32 indexed batchID, bytes manifest);
event DAPublished(bytes32 indexed batchID, bytes32 indexed publicationID,
                  uint32 blobOffset, bytes32[] versionedHashes);
```

```text
publishDA:
    require authorizedDAPublishers[msg.sender]
    require positive blobCount and bounded offset/count
    first registration: require full canonical Manifest, computed BatchID matches;
        record actual total blob count, emit complete BatchRegistered
    later: manifest may be absent; if supplied require exact committed Manifest
    read actual BLOBHASH(i), i=0..blobCount-1, require each nonzero
    require BLOBHASH(blobCount)==0 and checked offset+count within total count
    compute PublicationID from actual ordered hashes and register true (idempotent)
    emit DAPublished on each successful actual publication, including replayed content
```

The first section does not need to start from position 0; disorder, retransmission, and Publisher competition are allowed. The subsequent actual Blob may not match the corresponding position in the Manifest, but only the actual carrier facts are recorded; it does not count as valid coverage. The original events of the first registered Manifest support wrapper calls, and actual transactions/Receipts must be verified with actual Storage. Incorrect or competing releases do not occupy the Accepted height; there are no timeout cancellations, partial acceptance, or per Blob success markers. SC06, DZ01/02/03/09.

### 5.3 StateAnchor and Atomic acceptRange

```solidity
struct StateAnchor {
    uint64 consensusHeight;
    bytes32 consensusBlockID;
    bytes32 consensusStateRoot;
    uint64 executionHeight;
    bytes32 executionBlockHash;
    bytes32 executionStateRoot;
    OutboxCheckpoint outboxCheckpoint; // explicit absent/present + authenticated identity/root/count
}
struct AcceptedRecord {
    bytes32 batchID;
    bytes32 settlementProfileID;
    StateAnchor postAnchor;
}
```

OutboxCheckpoint is explicitly absent, and the assumption that it is not enabled based on zero root is incorrect; the actual Outbox identity in history is bound to the approval source Profile and checkpoint, and the current Outbox cannot be used alone. AcceptedID is derived from a complete record according to DA/ZK §11.1:

```text
Keccak256(abi.encode(DOMAIN_ACCEPTED, NetworkInstanceID, SettlementInstanceID,
                     batchID, settlementProfileID, postAnchor))
```

SettlementPublicValues binds network/settlement instance/Profile, BatchID, ReplayCommitment, historyCheckpointID, and the complete parentAnchor/postAnchor (DA/ZK §9.2). For k > 1 Batches, `batch` and `replay` are left folds `d_1 = x_1`, `d_j = Keccak256(abi.encode(Keccak256(tag), d_{j-1}, x_j))` over the per-Batch BatchID and ReplayCommitment, with tags `METIS_BATCHES_V1` and `METIS_REPLAYS_V1`; for one Batch they are that Batch's own values, so its AcceptedID is unchanged. AcceptedRecord.batchID stores the folded `batch`. It does not bind to future submitters or list versions. `acceptRange(configName, claim, proof)` shares execution protection, and the record becomes immutable only after all verifications are completed.

```text
acceptRange:
    require authorizedProvers[msg.sender], approved enabled historical route
    require fixed HistoryRegistry has exact authenticated claim.historyCheckpointID
    config = proofConfigs[configName]; require approved and not retired (all four values nonzero)
    proofValues = this settlement's network/instance/address/profile, claim.batch (folded BatchID), claim.replay,
                  claim.historyCheckpointID, config's rollupConfigHash, rangeVkeyCommitment, daVkeyCommitment,
                  parentAnchor = currentAcceptedOrGenesisAnchor() (all fields), claim.postAnchor
    verify Ziren proof of config's aggregationVkey over exact canonical proofValues
    store AcceptedRecord(folded batch, ...) at postAnchor.H; advance latestAcceptedHeight atomically
    emit RangeAccepted(parentAnchor.H + 1,postAnchor.H,AcceptedID,folded batch,authenticated anchors)
```

L1Settlement keeps the approved proof configurations by name (`proofConfigs`). Each holds `aggregationVkey` (the aggregation program), `rangeVkeyCommitment` and `daVkeyCommitment` (the state and DA programs the aggregation program verifies its sub-proofs against) and `rollupConfigHash`, all nonzero. Approving one selects which aggregation, range and DA programs can authorize a settlement, including the DA program that enforces the blob KZG checks, so the business Owner has no function that adds, changes or retires one; it keeps only publisher and prover permissions. `approveProofConfig` and `retireProofConfig` accept only the proxy admin as caller, which reaches the implementation solely through `upgradeToAndCall`: the upgrade owner calls `ProxyAdmin.upgradeAndCall` with the implementation already in place and the call as data. That is the protected upgrade path of §7.2, used without replacing the implementation: Ziren is upgraded more often than the settlement changes, and L2 authenticates the settlement's implementation by address and code hash, so a configuration must not be part of the code. `initialize` approves the first under `GENESIS_PROOF_CONFIG`. A later approval makes the new configuration the current one (`currentProofConfig`) and gives the one it replaces (`previousProofConfig`) a retirement time, an L1 timestamp from which submissions under it are rejected, so that proofs in flight still settle; a configuration older than that is retired at once, so at most two are accepted at a time. A name is never approved twice, and a retired configuration older than the previous one cannot be brought back. `retireProofConfig` sets or moves the retirement time of the current or the previous one; a time that has passed withdraws it at once. `proofConfigs(name)` reads the configuration accepted under a name now, all zero for one never approved or retired. The Ziren verifier address stays an immutable of the implementation. The Prover submits only a claim, the PublicValues the contract cannot know: the folded BatchID, ReplayCommitment, historyCheckpointID and postAnchor. The contract fills in the rest from its own state — network, settlement instance, its own address, Profile and its current anchor as parentAnchor — so no submitted value is compared with them: a Proof made for another settlement or parent commits other bytes and fails verification. The transaction carries no Manifest and no publication list, so its size does not depend on the Batches or Blobs it settles. The Prover passes `configName` to `acceptRange` and supplies none of the values. The aggregation program commits `SettlementProofValues`, which is `SettlementPublicValues` with the settlement's address after `instance` and the last three values after `historyCheckpointID`. `acceptRange` builds those bytes itself (`proofPublicValues`) from its own state, the claim and the named configuration and calls `verifyProof(config.aggregationVkey, proofValues, proof)`, so a proof made under another rollup configuration, or by an aggregation program that verified another range or DA program, commits other bytes and is rejected; a name that is not set is rejected. Since the DA program checks every Blob's KZG binding, `daVkeyCommitment` is what fixes that check for a configuration. `rollupConfigHash` is computed by `rollupConfigHash(RollupConfig)` (`SettlementRange.sol`) and must carry this settlement's Outbox schedule, which the Proof, not the contract, checks the Outbox identity against.

The contract checks the Prover's permission, the proof configuration and the checkpoint registration. The aggregated Proof, bound to the Manifests through the folded BatchID, certifies the rest; the contract does not repeat it:

```text
certified by the Proof (DA/ZK §9.2):
    every BatchID is registered in this settlement with its Manifest's Blob count > 0
    recorded PublicationIDs cover every Blob position of each Manifest in order, without gap or overlap
    manifests[0].startHeight == parentAnchor.H + 1 and manifests[0].parentBlockID == parentAnchor.BlockID
    manifests[j].startHeight == manifests[j-1].endHeight + 1 and manifests[j].parentBlockID == manifests[j-1].lastBlockID
    every manifest has manifests[0].sourceProtocolProfileId
    manifests[k-1].endHeight == postAnchor.H and manifests[k-1].lastBlockID == postAnchor.BlockID
    PublicValues.replay == fold of the ReplayCommitments
    H/E bounds: postAnchor.E >= parentAnchor.E and postAnchor.E - parentAnchor.E <= postAnchor.H - parentAnchor.H;
        an unchanged E keeps the execution block, state and Outbox
    Outbox: identity is the configured domain at postAnchor.E; an absent Outbox is zero; a present Outbox stays
        present and, within one identity, its count does not decrease and its root changes only with the count
```

The coverage must be precisely partitioned in order across all Blob locations specified in the Manifest, with no gaps or overlaps, recalculating the PublicationID segment by segment; the same hash is valid at different actual locations. The Proof also certifies registration and publication: the aggregation program reads `batchBlobCount[BatchID]` and `publications[PublicationID]` in this settlement's storage (`BATCH_BLOB_COUNT_SLOT`, `PUBLICATIONS_SLOT`), by an account proof and storage proofs under the execution state root of the history checkpoint's L1 block, and commits the settlement's address, which the contract fills in as `address(this)`. `publishDA` never clears either mapping, so what holds in that finalized state holds at acceptance. An upgrade can move the two mappings, but the aggregation program holds their slots: it then needs the new ones and a new proof configuration. The contract does not read or open Blob contents: the BatchID commits to the full Manifest including `blobVersionedHashes`, and the DA Guest checks every Blob against those hashes (`sha256(commitment)` with version byte `0x01` equals the versioned hash, and the KZG opening at the challenge `z` verifies, batched into one pairing check per Batch with the trusted-setup G2 point as a Guest constant). Registration with the exact Blob count plus exact coverage by registered publications (real BLOBHASH at publishDA) ties the proof to the L1 Blobs through the BatchID. The Proof requires all Batches of one call to share one `sourceProtocolProfileId`, so a settlement does not cross a source Profile transition. The contract sets no cap on the Batches of one call, and the transaction does not grow with them; the Prover groups Batches by proving cost and settlement delay. For Guest authentication, the `z` value is derived via Keccak-256 wide Hash-to-Field from the Fiat–Shamir transcript binding the complete Blob Keccak-256 digest, BatchID/location/network instance, etc., through evaluation on the same Blob and Replay decoding, and does not accept Prover-selected challenges or independent digests as substitutes for data equivalence. Precise HashToField, KZG transcript, proof parameters, and security proofs are frozen by DA/ZK.

The Verifier uses controlled `STATICCALL` / equivalent read-only verification to strictly check the actual returns; unknown/disabled routes, exceptions, incorrect PublicValues, and failures are all rejected. A full acceptRange rollback occurs, with no partial acceptance or manual approval; only complete continuous Batches can be accepted; interior Batch ends of a multi-Batch range get no AcceptedRecord. Pure consensus Batches can be legally advanced to H while E does not increase; precise conversion and Outbox inheritance are based on a complete proof authentication. Multiple Prover competitors only allow the success of a verifiable parent anchor and cursor validators, and cannot capture the suffix of an old Batch. The Accepted transaction itself does not need to be finalized/DA-safe; unfinalized L1 Reorg can revert actual records, and the already authenticated Metis history cannot be rewritten based on this. Rejection occurs if the necessary History checkpoint/route/proof is missing; only the exclusive materials for Executor are missing, which does not block other legal paths. SC07, T15/T16; DZ03/07/09/12/13, V16–V20/V73.
<a id="sc-6"></a>
## 6. Ethereum Historical Authentication and Accepted Finality

### 6.1 L1HistoryRegistry (P0)

Independent Transparent Proxy, permissionless business authentication entry – no need for a business Owner; independent rights for protocol upgrade. Based on the Ethereum EIP-4788 parent Beacon Block Root, directly executes the bounded Solidity SSZ Proof verification and permanently registers the true finalized checkpoint; the EIP-4788 ring buffer is not a permanent root storage, nor does it provide direct Finality authentication.

```solidity
struct HistoryCheckpoint {
    uint64 epoch;
    uint64 slot;
    bytes32 beaconBlockRoot;
    bytes32 beaconStateRoot;
    bytes32 historyProfileID;
}
mapping(bytes32 => HistoryCheckpoint) checkpoints;
// explicit presence encoding frozen with layout
function registerFinalizedCheckpoint(uint64 timestamp, bytes calldata evidence)
    external returns (bytes32 checkpointID);
function getCheckpoint(bytes32 checkpointID) external view returns (HistoryCheckpoint memory);
function isRegistered(bytes32 checkpointID) external view returns (bool);
```

```text
registerFinalizedCheckpoint:
    query EIP4788 using actual execution timestamp; strict success and root identity
    authenticate actual Beacon Block/Header and state_root against returned root
    authenticate finalized_checkpoint(epoch, checkpoint_root) in that state
    authenticate actual finalized Beacon Header/Block against checkpoint_root
    derive actual slot, state_root, historical fork/profile and complete identity
    enforce supported network, precise historical SSZ schema and canonical proof paths
    checkpointID = Keccak256(abi.encode(DOMAIN_HISTORY_CHECKPOINT, EthereumNetworkIdentity,
                              RegistryInstanceID, epoch, slot, BeaconBlockRoot,
                              BeaconStateRoot, HistoryProfileID))  // DA/ZK §10.3
    persist immutable checkpoint (idempotent), emit registration
```

Submitters are free to specify the generalized index, unverified Forks, forged slots/epoch/root, unknown historical Schema, or erroneous/expired EIP-4788 queries; the skipped slot allows the checkpoint epoch boundary to differ from the actual block slot, and authentication follows historical rules. There is no setRoot, no administrator-identified latest root, no registration or self-reporting of finalizedHeight by each Anchor/Execution Header. The new Profile and SSZ path are upgraded along with the protected implementation, and historical records remain queryable and non-repetitive.

History Guest uses this checkpoint actual field to calculate the checkpointID independently. Through historical `block_roots` / `historical_roots` / `historical_summaries` and other verification paths, the complete Batch History Facts Set (parent Anchor, all applicable; UPDATE includes unpublished penalty blocks candidates and actual consumption facts) is authenticated. It requires authentication of the real execution Header, fees, and Beacon/Execution relationships (including the real payload of future ePBS), and does not consider the builder commitment as execution completion. The aggregated proof binds the actual checkpointID, and the L1Settlement query records it accurately. The CL real-time source is still verified by independent Ethereum CL/EL entities, not synchronized by a HistoryRegistry replacement node; the auxiliary fact History Witness can be replaced, while the signed Anchor/real common calldata remains unchanged. History Proof does not verify the actual UTC or the latest signing moment.

T17F provides authentication and query interfaces; T21 operates independently for registration, actual Ethereum working accounts, ETH budgets, power-based reconciliation, Reorg/window/downgrade recovery, and preimage archive. It does not require the proof-only Executor to hold an L1 private key, and does not actively submit authentication for each RootRef. Expired queries must be recovered from historically accessible paths that are still verifiable, and it is not guaranteed that updating checkpoints will cover all old history. SC08; DZ08/11/13, EX07, V19/V20/V76.

### 6.2 L1AcceptedFinalityVerifier (P0)

Independent Transparent Proxy: It relies on the accepted history, uses an independent and immutable Finality Proof Verifier, and can be submitted by anyone without the DA Publisher/Prover permissions. There is no duplication of AcceptedRecord/StateAnchor/proofs, nor is there a separate latest FinalizedHeight.

```solidity
mapping(bytes32 => bool) finalizedAccepted;
function authenticateAcceptedFinality(bytes32 acceptedID,
    bytes32 historyCheckpointID, bytes calldata proof) external;
function isAcceptedFinalized(bytes32 acceptedID) external view returns (bool);
```

The initial authentication requires an accurately registered checkpoint; Accepted Finality Guest recalculates the ID based on the actual checkpoint identity to verify the genuine finalized Ethereum Execution StateRoot, including the actual L1Settlement historical accounts, addresses/instances, proxy runtime, actual historical implementation addresses and account CodeHash, applicable Layout, and non-empty immutable AcceptedRecords corresponding to the endHeight slot (H>0, with the slot matching postAnchor.H), thereby recomputing a complete AcceptedID. After approving an independent Verifier to authenticate the precise binding of public values to the network, contracts/instances, checkpoints, and acceptedID, a permanently immutable record of `true` is created, and the authentication event is made public. The routing of proofs is subject to inspection based on the approved historical Profile and the standardized identity of the actual proofs/public values; arbitrary Verifiers called by the requester are not accepted; specific ABIs are defined in Appendix E. First, the complete identity and genuine, still valid cache are checked; if a match is found, a potentially idempotent response is returned, without requiring the initial Verifier routing to remain active or repeated proofing; only in the case of no match is the current approved evidence routing verified. Historical facts are not altered. Setting Finalized, the current accepted flag, Receipt, RPC tags, the latest height, or fixed wait times are not allowed as substitutes for genuine authentication. The same new acceptRange cannot self-verify its Finality.

When consuming L1 services, read the actual `getAcceptedRecord(endHeight)` and recalculate the complete AcceptedID, check `isAcceptedFinalized`, and use the **same** EVMStateRoot/OutboxCheckpoint authenticated with the real record; do not concatenate the authenticated ID with any self-reported anchor. L2 uses the historical L1Settlement MPT under the applied real finalized L1Origin StateRoot to authenticate specific Accepteds (including actual proxy implementation and layout); there is no need to copy the L1 Finality cache. After a transaction is successfully incorporated into the current canonical chain, it can rely on its real Storage without waiting for that transaction to be finalized; recheck after L1 Reorg. The publication of off-chain RootRef requires independent verification of specific Accepted-finalized status and finalized checkpoint registration (Executor §5.3, DA/ZK §12.1). Authentication does not grant current mutable business permissions/funds or membership; caches, originals, and historical paths are protected by upgrades. SC08/11/15, DZ09/13, EX05/07.
<a id="sc-7"></a>
## 7. Versioned ZK Verifier

### 7.1 Immutable Unified Verification Interface

```solidity
interface IProofVerifier {
    function verify(bytes calldata publicValues, bytes calldata proof)
        external view returns (bool);
}
```

StateProofVerifier[v] verifies the complete aggregation State/DA/History Proof; FinalityProofVerifier[v] verifies the independent specific Accepted Finality Proof. In each actual deployment, the ProgramID/VK, proof system, public values bytes, and canonical backend journal/hash, as well as the real Runtime CodeHash and all security-related verification dependencies, are locked in. The adapter itself and the underlying actual proofing code/route cannot be upgraded arbitrarily, and no external verifier that can be changed arbitrarily is called. The verification entry point is fail closed; the return type/length and success semantics are strict. Controlled external addresses, arbitrary calldata forwarding, or empty verification are not allowed. SP1 + REVM is a selected prototype direction. The actual Groth16 wrapper, version, trusted setup, program/construction hash, real proving cost, and security are frozen according to DA/ZK §9 and §15. It cannot be activated until proven.

### 7.2 Routing, History, and Permissions

The core implementation code of Settlement/HistoryRegistry/AcceptedFinalityVerifier defines the approved version and the available historical range, linking the precise network/instance, source STF, Codec, History/Settlement Profile, the program, and the real Verifier address/CodeHash. Protected L1 Transparent Proxy upgrades enable the addition of approved routes or emergency deactivation paths for vulnerabilities; it does not provide ordinary Owner `setVerifier`, optional VK, or writable dynamic route Registry. The protected upgrade retains the identity/historical evidence of the old program, the real Accepted, and irreversible authentication records, without reinterpreting historical Proof with new semantics; unknown/incorrect versions/deactivated paths reject new verification. The handling of historical safety incidents and approved facts falls under protocol safety events, and cannot be modified by ordinary Owner to alter existing Accepted or granted rights. The emergency deactivation response depends on the external upgrade Owner, and no automatic response is claimed. DA Batch is split at the actual source STF Profile boundary; an inactive program does not affect unrelated legal L2 operations. SC07/08/16, DZ07–09/13; main specification §7.6.
