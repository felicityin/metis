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
///      `batch`, `replay` and `openings` commit to the ordered Batches with `chainDigest`; for a single Batch they
///      are its ID, replay commitment and opening digest.
struct SettlementPublicValues {
    bytes32 network;
    bytes32 instance;
    bytes32 profile;
    bytes32 batch;
    bytes32 replay;
    bytes32 openings;
    bytes32 historyCheckpointID;
    StateAnchor parent;
    StateAnchor post;
}

/// @dev KZG point opening for a single Ethereum blob.
struct Opening {
    bytes32 z;
    bytes32 y;
    bytes commitment;
    bytes proof;
}

/// @dev Ordered public commitment to a blob's versioned hash and opening coordinates.
struct OpeningPosition {
    uint32 index;
    bytes32 versionedHash;
    bytes32 z;
    bytes32 y;
}

/// @dev Fold tags for the per-Batch IDs, replay commitments and opening digests of one settlement.
bytes32 constant BATCHES_TAG = keccak256("METIS_BATCHES_V1");
bytes32 constant REPLAYS_TAG = keccak256("METIS_REPLAYS_V1");
bytes32 constant OPENING_SETS_TAG = keccak256("METIS_OPENING_SETS_V1");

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

/// @notice The ordered openings do not match the expected blobs or fail KZG verification.
error InvalidOpening();

/// @dev Verify one point opening per blob through the Ethereum KZG point-evaluation precompile.
/// @param hashes Expected versioned hashes in batch order.
/// @param openings Commitments, coordinates and proofs in the same order.
/// @return Domain-separated commitment to the verified positions and coordinates.
// Each blob needs one successful precompile call. Both variable-length fields are checked to be 48 bytes.
// forge-lint: disable-next-item(calls-loop, encode-packed-collision, require-revert-in-loop)
function verifyOpenings(bytes32[] calldata hashes, Opening[] calldata openings) view returns (bytes32) {
    if (openings.length != hashes.length) revert InvalidOpening();
    OpeningPosition[] memory positions = new OpeningPosition[](hashes.length);
    for (uint32 i; i < hashes.length; ++i) {
        Opening calldata o = openings[i];
        if (o.commitment.length != 48 || o.proof.length != 48) revert InvalidOpening();
        (bool ok, bytes memory output) =
            address(0x0a).staticcall(abi.encodePacked(hashes[i], o.z, o.y, o.commitment, o.proof));
        if (!ok || output.length != 64) revert InvalidOpening();
        (uint256 elements, uint256 modulus) = abi.decode(output, (uint256, uint256));
        if (elements != 4096 || modulus != 0x73eda753299d7d483339d80809a1d80553bda402fffe5bfeffffffff00000001) {
            revert InvalidOpening();
        }
        positions[i] = OpeningPosition(i, hashes[i], o.z, o.y);
    }
    return keccak256(abi.encode(keccak256("METIS_OPENINGS_V1"), positions));
}
