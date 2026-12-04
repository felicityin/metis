// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {SystemAccess} from "../system/SystemAccess.sol";

/// @notice Retains recent L1 execution origins authenticated by consensus.
/// @dev Genesis installs the first projection. The contract relies on the system caller to authenticate later projections.
contract L1Origin is SystemAccess {
    bytes32 private constant ORIGIN_DOMAIN = "METIS_L1_ORIGIN";

    /// @dev Authenticated projection of an Ethereum execution block, including its network and authentication version.
    struct Origin {
        uint64 blockNumber;
        uint64 timestamp;
        bytes32 blockHash;
        bytes32 stateRoot;
        bytes32 ethereumNetworkIdentity;
        bytes32 authenticationVersion;
    }
    /// @notice Maximum number of recorded projections retained, including the latest.
    uint64 public constant CAPACITY = 16;
    /// @notice Sequence of the latest projection. The genesis record has sequence zero.
    uint64 public latestSequence;
    /// @notice Number of occupied slots in the history ring.
    uint64 public recordCount;
    mapping(uint256 => Origin) private records;
    /// @dev Stores slot + 1 so that a zero entry denotes an absent identity.
    mapping(bytes32 => uint256) private indexes;

    /// @notice Store the initial Ethereum origin as history sequence zero.
    /// @param initial Genesis origin projection.
    constructor(Origin memory initial) {
        append(initial);
    }

    /// @notice Derive the historical lookup key from the full projection, including its network and authentication version.
    /// @param o Complete origin projection.
    /// @return Domain-separated lookup identity.
    function identity(Origin memory o) public pure returns (bytes32) {
        return keccak256(
            abi.encode(
                ORIGIN_DOMAIN,
                o.ethereumNetworkIdentity,
                o.authenticationVersion,
                o.blockNumber,
                o.blockHash,
                o.stateRoot,
                o.timestamp
            )
        );
    }

    /// @notice Return the most recently applied L1 projection.
    /// @return Most recently applied origin projection.
    function latest() external view returns (Origin memory) {
        return records[latestSequence % CAPACITY];
    }

    /// @notice Return the most recent retained record for this identity. Reverts if no matching record remains.
    /// @param id Historical origin identity.
    /// @return o Latest retained projection with this identity.
    function getOrigin(bytes32 id) public view returns (Origin memory o) {
        uint256 encoded = indexes[id];
        require(encoded != 0);
        o = records[encoded - 1];
        require(identity(o) == id);
    }

    /// @notice Return the execution state root for a retained origin identity.
    /// @param id Historical origin identity.
    /// @return Ethereum execution state root.
    function getStateRoot(bytes32 id) external view returns (bytes32) {
        return getOrigin(id).stateRoot;
    }

    /// @notice Apply the authenticated parent origin. Repeating the latest identity consumes no history slot.
    /// @param o Authenticated parent origin supplied by the system caller.
    function setOrigin(Origin calldata o) external onlySystem {
        if (identity(o) != identity(records[latestSequence % CAPACITY])) append(o);
    }

    /// @dev Insert the next projection and evict the oldest ring entry when full.
    function append(Origin memory o) private {
        require(o.blockHash != 0 && o.stateRoot != 0 && o.ethereumNetworkIdentity != 0 && o.authenticationVersion != 0);
        if (recordCount != 0) ++latestSequence;
        uint256 slot = latestSequence % CAPACITY;
        if (recordCount == CAPACITY) {
            bytes32 old = identity(records[slot]);
            // A later record can hold the same identity and own its index.
            if (indexes[old] == slot + 1) delete indexes[old];
        } else {
            ++recordCount;
        }
        records[slot] = o;
        indexes[identity(o)] = slot + 1;
    }
}
