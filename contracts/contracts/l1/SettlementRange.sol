// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

/// @dev Execution Outbox commitment. When absent, the identity, root and count are zero.
struct OutboxCheckpoint {
    bool present;
    bytes32 identity;
    bytes32 root;
    uint64 count;
}

/// @dev Couples a consensus state with its execution state and Outbox checkpoint.
struct StateAnchor {
    uint64 consensusHeight;
    bytes32 consensusBlockID;
    bytes32 consensusStateRoot;
    uint64 executionHeight;
    bytes32 executionBlockHash;
    bytes32 executionStateRoot;
    OutboxCheckpoint outbox;
}

/// @dev Records the post-state of an accepted range under its settlement profile.
struct AcceptedRecord {
    /// @dev The settled Batch's ID, or for several Batches their `chainDigest` under `BATCHES_TAG`.
    bytes32 batchID;
    bytes32 settlementProfileID;
    StateAnchor postAnchor;
}

/// @dev Settlement public values of contiguous registered batches extending the current anchor. `batch` and
///      `replay` commit to the ordered Batches with `chainDigest`; for a single Batch they are its ID and replay
///      commitment. The proof checks every blob against the versioned hashes its BatchID commits to, and that every
///      Batch is registered and published in the settlement's storage. `acceptRange` takes only the
///      `SettlementClaim` part and derives the rest from its own state.
struct SettlementPublicValues {
    bytes32 network;
    bytes32 instance;
    bytes32 profile;
    bytes32 batch;
    bytes32 replay;
    bytes32 historyCheckpointID;
    StateAnchor parent;
    StateAnchor post;
}

/// @dev What a prover claims in `acceptRange`: the settlement public values `L1Settlement` cannot derive from its
///      own state. The network, instance, profile, address and parent anchor are the contract's own.
struct SettlementClaim {
    /// @dev Batch commitment of the ordered Batches: the single BatchID, or their `chainDigest` under `BATCHES_TAG`.
    bytes32 batch;
    /// @dev Replay commitment of the ordered Batches.
    bytes32 replay;
    /// @dev Registered history checkpoint the proof authenticates L1 under.
    bytes32 historyCheckpointID;
    /// @dev Anchor after the last Batch.
    StateAnchor post;
}

/// @dev Approved programs and configuration of a range proof. `L1Settlement` keeps them under names that only its
///      protected upgrade path approves; the prover names the one its proof was made under. They are kept apart from the settlement profile
///      ID because Ziren upgrades, which change the program keys, are more frequent than profile changes.
struct ProofConfig {
    /// @dev Ziren key of the aggregation program, whose proof `acceptRange` verifies.
    bytes32 aggregationVkey;
    /// @dev Commitment to the range program key the aggregation program verifies every state proof against.
    bytes32 rangeVkeyCommitment;
    /// @dev Commitment to the DA program key the aggregation program verifies every DA proof against.
    bytes32 daVkeyCommitment;
    /// @dev Hash of the network configuration the range program replays under. The program takes the configuration
    ///      as input and commits this hash, so pinning it fixes every field:
    ///      `keccak256(abi.encode(keccak256("OPSUCCINCT_METIS_ROLLUP_CONFIG_DRAFT"), instance, chainId,
    ///      executionProfile, hubUpgrade0, hubUpgrade1, executionGenesis, hasOutbox, outboxInitial, hasSuccessor,
    ///      successorActivationE, successorDomain, keccak256(authority)))`, absent values zero.
    ///      - `instance` (bytes32): Metis network instance ID.
    ///      - `chainId` (uint64): execution chain ID.
    ///      - `executionProfile` (bytes32): execution profile ID of the Genesis manifest.
    ///      - `hubUpgrade0`, `hubUpgrade1` (uint64): Hub upgrade heights, zero for none.
    ///      - `executionGenesis` (uint64): execution height of Genesis.
    ///      - `hasOutbox` (bool), `outboxInitial` (bytes32): whether the network has an Outbox, and its initial
    ///        domain (`outboxDomain`).
    ///      - `hasSuccessor` (bool), `successorActivationE` (uint64), `successorDomain` (bytes32): the scheduled
    ///        successor Outbox domain (`outboxActivationE`, `successorOutboxDomain`).
    ///      - `authority` (string): exact JSON text of the L1 light-client authority that authenticates the L1
    ///        source and History.
    ///      The tag is a draft: the protocol defines no rollup configuration hash yet. Computed by
    ///      `rollupConfigHash(RollupConfig)`.
    bytes32 rollupConfigHash;
}

/// @dev Name of the proof configuration set when the settlement is initialized.
bytes32 constant GENESIS_PROOF_CONFIG = keccak256("metis_genesis_proof_config");

/// @dev Whether every value of a proof configuration is set. An unset name reads as an invalid configuration.
/// @param c Proof configuration.
/// @return Whether all four values are nonzero.
function isValidProofConfig(ProofConfig memory c) pure returns (bool) {
    return c.aggregationVkey != 0 && c.rangeVkeyCommitment != 0 && c.daVkeyCommitment != 0 && c.rollupConfigHash != 0;
}

/// @dev Network configuration the range program replays under, the preimage of `ProofConfig.rollupConfigHash`.
struct RollupConfig {
    /// @dev Metis network instance ID.
    bytes32 instance;
    /// @dev Execution chain ID.
    uint64 chainId;
    /// @dev Execution profile ID of the Genesis manifest.
    bytes32 executionProfile;
    /// @dev Hub upgrade heights, zero for none.
    uint64[2] hubUpgrades;
    /// @dev Execution height of Genesis.
    uint64 executionGenesis;
    /// @dev Whether the network has an Outbox.
    bool hasOutbox;
    /// @dev Initial Outbox domain (`L1Settlement.outboxDomain`). Ignored without an Outbox.
    bytes32 outboxInitial;
    /// @dev Whether a successor Outbox domain is scheduled. Ignored without an Outbox.
    bool hasSuccessor;
    /// @dev Execution height at which the successor takes effect (`outboxActivationE`). Ignored without a successor.
    uint64 successorActivationE;
    /// @dev Successor Outbox domain (`successorOutboxDomain`). Ignored without a successor.
    bytes32 successorDomain;
    /// @dev Exact JSON text of the L1 light-client authority.
    string authority;
}

/// @dev Domain tag of `rollupConfigHash`. Draft: the protocol defines no rollup configuration hash yet.
bytes32 constant ROLLUP_CONFIG_TAG = keccak256("OPSUCCINCT_METIS_ROLLUP_CONFIG_DRAFT");

/// @dev Hash the range program commits for its configuration, and `ProofConfig.rollupConfigHash` pins. Thirteen
///      words; an absent Outbox or successor hashes as zero words. Same as OPSuccinct-zkm `RollupConfig::hash`,
///      with shared vectors.
/// @param c Network configuration.
/// @return Rollup configuration hash.
function rollupConfigHash(RollupConfig memory c) pure returns (bytes32) {
    bool successor = c.hasOutbox && c.hasSuccessor;
    return keccak256(
        abi.encode(
            ROLLUP_CONFIG_TAG,
            c.instance,
            c.chainId,
            c.executionProfile,
            c.hubUpgrades[0],
            c.hubUpgrades[1],
            c.executionGenesis,
            c.hasOutbox,
            c.hasOutbox ? c.outboxInitial : bytes32(0),
            successor,
            successor ? c.successorActivationE : 0,
            successor ? c.successorDomain : bytes32(0),
            keccak256(bytes(c.authority))
        )
    );
}

/// @dev Public values the aggregation program commits: `SettlementPublicValues` with the address of the settlement
///      whose storage it read the Batch registrations and publications from, the profile's rollup configuration and
///      the keys of the programs it verified. The settlement contract fills these in.
struct SettlementProofValues {
    bytes32 network;
    bytes32 instance;
    address settlement;
    bytes32 profile;
    bytes32 batch;
    bytes32 replay;
    bytes32 historyCheckpointID;
    bytes32 rollupConfigHash;
    bytes32 rangeVkeyCommitment;
    bytes32 daVkeyCommitment;
    StateAnchor parent;
    StateAnchor post;
}

/// @dev Fold tags for the per-Batch IDs and replay commitments of one settlement.
bytes32 constant BATCHES_TAG = keccak256("METIS_BATCHES_V1");
bytes32 constant REPLAYS_TAG = keccak256("METIS_REPLAYS_V1");

/// @dev Extend an ordered commitment by the next Batch's value. The first Batch's value is used as-is, so a
///      single-Batch settlement commits to exactly that Batch's value.
/// @param tag Fold tag for the committed field.
/// @param previous Commitment to the preceding Batches.
/// @param next Value of the next Batch.
/// @return Commitment to the Batches through `next`.
function chainDigest(bytes32 tag, bytes32 previous, bytes32 next) pure returns (bytes32) {
    return keccak256(abi.encode(tag, previous, next));
}

/// @dev Bind an accepted record to the network and settlement instance.
/// @param network Metis network instance ID.
/// @param instance Settlement instance ID.
/// @param r Accepted batch, profile and post-state.
/// @return Accepted record identifier.
function acceptedID(bytes32 network, bytes32 instance, AcceptedRecord memory r) pure returns (bytes32) {
    return keccak256(
        abi.encode(keccak256("METIS_ACCEPTED_V1"), network, instance, r.batchID, r.settlementProfileID, r.postAnchor)
    );
}
