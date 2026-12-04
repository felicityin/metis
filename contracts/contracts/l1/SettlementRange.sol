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

/// @dev Public inputs passed to the verifier for contiguous registered batches extending the current anchor.
///      `batch` and `replay` commit to the ordered Batches with `chainDigest`; for a single Batch they are its ID
///      and replay commitment. The proof checks every blob against the versioned hashes its BatchID commits to.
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
