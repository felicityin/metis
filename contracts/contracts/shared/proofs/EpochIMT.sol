// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {Hashes} from "@openzeppelin/contracts/utils/cryptography/Hashes.sol";

/// @notice Fixed-depth ordered incremental Merkle tree with rollover and historical roots per source domain.
library EpochIMT {
    uint256 internal constant DEPTH = 32;
    /// @notice The tree capacity or append state is invalid.
    error InvalidEpoch();
    /// @notice The requested positions, proof nodes or resulting root are invalid.
    error InvalidRange();

    /// @dev Current epoch root and frontier, cumulative position and sealed roots.
    struct Tree {
        uint64 capacity;
        uint64 globalCount;
        bytes32 emptyLeaf;
        bytes32 root;
        bytes32[32] frontier;
        mapping(uint64 epoch => bytes32) sealedRoots;
    }

    /// @dev Derive the namespaced storage position for a source-domain tree.
    function treeSlot(bytes32 domain) internal pure returns (bytes32) {
        return keccak256(abi.encode(keccak256("METIS_OUTBOX_TREE_V1"), domain));
    }

    /// @dev Resolve the source-domain tree in the calling contract's storage.
    function treeAt(bytes32 domain) internal pure returns (Tree storage tree) {
        bytes32 slot = treeSlot(domain);
        assembly ("memory-safe") { tree.slot := slot }
    }

    /// @dev Initialize a fresh tree and derive its depth-32 empty root.
    function initialize(Tree storage tree, uint64 capacity, bytes32 emptyLeaf) internal {
        require(tree.capacity == 0 && capacity != 0 && capacity <= 1 << DEPTH, InvalidEpoch());
        tree.capacity = capacity;
        tree.emptyLeaf = emptyLeaf;
        bytes32 node = emptyLeaf;
        for (uint256 i; i < DEPTH; ++i) node = Hashes.efficientKeccak256(node, node);
        tree.root = node;
    }

    /// @dev Append at the next position and seal a full epoch when the next epoch begins.
    function append(Tree storage tree, bytes32 leaf) internal {
        uint64 capacity = tree.capacity;
        uint64 count = tree.globalCount;
        require(capacity != 0 && count < type(uint64).max, InvalidEpoch());
        uint64 index = count % capacity;
        if (index == 0 && count != 0) tree.sealedRoots[count / capacity - 1] = tree.root;
        bytes32 empty = tree.emptyLeaf;
        bytes32 node = leaf;
        bool saved = false;
        for (uint256 level; level < DEPTH; ++level) {
            if (index & 1 == 0) {
                if (!saved) {
                    tree.frontier[level] = node;
                    saved = true;
                }
                node = Hashes.efficientKeccak256(node, empty);
            } else {
                node = Hashes.efficientKeccak256(tree.frontier[level], node);
            }
            index >>= 1;
            empty = Hashes.efficientKeccak256(empty, empty);
        }
        tree.root = node;
        tree.globalCount = count + 1;
    }

    /// @dev Verify one occupied epoch position against the supplied root.
    function verifyLeaf(bytes32 root, uint64 epochCount, uint64 index, bytes32 leaf, bytes32[] calldata siblings)
        internal
        pure
    {
        require(epochCount <= 1 << DEPTH && index < epochCount && siblings.length == DEPTH, InvalidRange());
        for (uint256 level; level < DEPTH; ++level) {
            bytes32 sibling = siblings[level];
            leaf = index & 1 == 0 ? Hashes.efficientKeccak256(leaf, sibling) : Hashes.efficientKeccak256(sibling, leaf);
            index >>= 1;
        }
        require(leaf == root, InvalidRange());
    }

    /// @dev Leaves are already bound to their authenticated envelope domain and positions.
    /// @dev Folds the input leaves in place, consuming left then right boundaries at each level.
    /// @param root Authenticated root of the opened epoch.
    /// @param epochCount Number of occupied positions in this root.
    /// @param start Zero-based offset of the first leaf within the epoch.
    /// @param leaves Consecutive nonempty range of leaf hashes in position order.
    /// @param aux Boundary sibling hashes in consumption order.
    // A missing or trailing sibling invalidates the whole range proof.
    // forge-lint: disable-next-item(require-revert-in-loop)
    function verifyRange(bytes32 root, uint64 epochCount, uint64 start, bytes32[] memory leaves, bytes32[] calldata aux)
        internal
        pure
    {
        uint256 width = leaves.length;
        require(
            epochCount <= 1 << DEPTH && start < epochCount && width != 0 && width <= epochCount - start
                && aux.length <= 2 * DEPTH,
            InvalidRange()
        );
        uint256 consumed = 0;
        for (uint256 level; level < DEPTH; ++level) {
            uint256 src = 0;
            uint256 dst = 0;
            if (start & 1 != 0) {
                require(consumed < aux.length, InvalidRange());
                leaves[dst++] = Hashes.efficientKeccak256(aux[consumed++], leaves[src++]);
            }
            while (src + 1 < width) {
                leaves[dst++] = Hashes.efficientKeccak256(leaves[src], leaves[src + 1]);
                src += 2;
            }
            if (src < width) {
                require(consumed < aux.length, InvalidRange());
                leaves[dst++] = Hashes.efficientKeccak256(leaves[src], aux[consumed++]);
            }
            width = dst;
            start >>= 1;
        }
        require(consumed == aux.length && width == 1 && leaves[0] == root, InvalidRange());
    }
}
