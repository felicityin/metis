// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {EpochIMT} from "./EpochIMT.sol";
import {StateProof} from "./StateProof.sol";
import {GenericDelivery} from "../bridge/GenericDelivery.sol";

/// @notice Verifies historical Outbox root and count openings under an authenticated source storage root.
library OutboxStorage {
    // Field offsets within the source-domain tree namespace.
    uint256 internal constant CURRENT_ROOT_SLOT = 2;
    uint256 internal constant SEALED_ROOTS_SLOT = 35;

    /// @dev Storage openings for packed tree capacity and count, and for the current or sealed epoch root.
    struct Proof {
        bytes[] count;
        bytes[] root;
    }

    /// @dev Match the claimed root to the historical Outbox count and either its current or sealed root slot.
    /// @dev The caller validates the identity's source and epoch geometry. Once the historical count exceeds the
    ///      claimed count, only a full epoch's sealed root can open the claim.
    /// @param storageRoot Authenticated Outbox storage root.
    /// @param r Validated source root identity.
    /// @param p Storage trie openings for the tree.
    // Capacity and count occupy consecutive 64-bit fields of the packed tree header.
    // forge-lint: disable-next-item(unsafe-typecast)
    function verify(bytes32 storageRoot, GenericDelivery.RootIdentity calldata r, Proof calldata p) internal pure {
        bytes32 base = EpochIMT.treeSlot(r.sourceDomain);
        (, uint256 packed) = StateProof.storageSlot(storageRoot, base, p.count);
        uint64 count = uint64(packed >> 64);
        require(uint64(packed) == r.epochCapacity && count >= r.rootGlobalCount, StateProof.InvalidProof());
        bytes32 slot = bytes32(uint256(base) + CURRENT_ROOT_SLOT);
        if (count != r.rootGlobalCount) {
            require(r.epochCount == r.epochCapacity, StateProof.InvalidProof());
            slot = keccak256(abi.encode(r.epoch, uint256(base) + SEALED_ROOTS_SLOT));
        }
        (, uint256 root) = StateProof.storageSlot(storageRoot, slot, p.root);
        require(bytes32(root) == r.root, StateProof.InvalidProof());
    }
}
