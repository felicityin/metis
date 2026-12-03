// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {RLP} from "@openzeppelin/contracts/utils/RLP.sol";
import {Test} from "forge-std/Test.sol";
import {Hashes} from "@openzeppelin/contracts/utils/cryptography/Hashes.sol";
import {EpochIMT} from "../contracts/shared/proofs/EpochIMT.sol";
import {StateProof} from "../contracts/shared/proofs/StateProof.sol";
import {GasEnvelope} from "../contracts/shared/GasEnvelope.sol";

/// @dev Exposes internal proof, epoch tree and gas-envelope operations to the tests.
contract ProofHarness {
    using EpochIMT for EpochIMT.Tree;
    EpochIMT.Tree internal tree;

    /// @dev Open an account or its absence under the supplied root.
    function account(bytes32 root, address who, bytes[] calldata nodes)
        external
        pure
        returns (bool, StateProof.Account memory)
    {
        return StateProof.account(root, who, nodes);
    }

    /// @dev Open a storage word or its absence under the supplied root.
    function storageSlot(bytes32 root, bytes32 slot, bytes[] calldata nodes) external pure returns (bool, uint256) {
        return StateProof.storageSlot(root, slot, nodes);
    }

    /// @dev Verify an individual position in an epoch root.
    function leaf(bytes32 root, uint64 count, uint64 index, bytes32 value, bytes32[] calldata siblings) external pure {
        EpochIMT.verifyLeaf(root, count, index, value, siblings);
    }

    /// @dev Verify consecutive positions using the supplied boundary hashes.
    function range(bytes32 root, uint64 count, uint64 start, bytes32[] calldata leaves, bytes32[] calldata aux)
        external
        pure
    {
        EpochIMT.verifyRange(root, count, start, leaves, aux);
    }

    /// @dev Initialize the fixture tree for the selected capacity.
    function init(uint64 capacity) external {
        tree.initialize(capacity, 0);
    }

    /// @dev Append a leaf and expose the resulting current root.
    function append(bytes32 leafHash) external returns (bytes32) {
        tree.append(leafHash);
        return tree.root;
    }

    /// @dev Expose the current root and cumulative leaf count.
    function checkpoint() external view returns (bytes32, uint64) {
        return (tree.root, tree.globalCount);
    }

    /// @dev Read a prior epoch's sealed root.
    function sealedRoot(uint64 epoch) external view returns (bytes32) {
        return tree.sealedRoots[epoch];
    }

    /// @dev Run a zero-value target call with the fixture's gas budget and reserve.
    function exact(address target, bytes calldata input, uint64 gasLimit, uint64 reserve) external returns (bool) {
        return GasEnvelope.callExact(target, input, gasLimit, reserve);
    }

    /// @dev Invoke a fixture Caller and decode its typed boolean result.
    function dispatch(address caller, bytes calldata action, uint64 callerGas, uint64 reserve) external returns (bool) {
        return GasEnvelope.callCaller(caller, action, callerGas, reserve);
    }
}

// The frontier for 2^32 - 1 identical zero leaves can be constructed without
// issuing billions of transactions. Every occupied subtree is a zero subtree.
/// @dev Seeds the full-depth tree just before its final possible leaf in an epoch.
contract FullEpochBoundary is ProofHarness {
    /// @dev Populate the frontier and count for the final leaf at depth 32.
    function prepare() external {
        EpochIMT.initialize(tree, uint64(1) << 32, 0);
        tree.globalCount = (uint64(1) << 32) - 1;
        bytes32 node;
        for (uint256 level; level < 32; ++level) {
            tree.frontier[level] = node;
            node = Hashes.efficientKeccak256(node, node);
        }
    }
}

/// @dev Checks ordered tree openings, rollover, historical trie proofs and exact-gas call behavior.
contract ProofFeasibilityTest is Test {
    ProofHarness private harness = new ProofHarness();

    function testOrderedTreeAndRollover() external {
        harness.init(300);
        (bytes32 empty,) = harness.checkpoint();
        assertEq(empty, hex"27ae5ba08d7291c96c8cbddcc148bf48a6d68c7974b94356f53754ef6171d757");
        bytes32 root;
        for (uint256 n = 1; n <= 300; ++n) {
            root = harness.append(bytes32(n));
            if (n == 255) assertEq(root, hex"2d347304053d7aff6d3ce1f0a3b0e0995288375b1fc5fe4a7d4792dd309090c7");
            if (n == 256) assertEq(root, hex"6912a8b63123ee05c3c06b3d2bdc03e52f27196a5de273f46e035c214572ad85");
            if (n == 257) assertEq(root, hex"4a39afd34616e73f475f7bb4fc004a771fc506de49f12e04be8912c4b49fe61d");
        }
        assertEq(root, hex"097c51707efcf1e5294a5f33ca8b0b4926a4c740953bab603951ab6b8730c035");
        assertEq(harness.sealedRoot(0), bytes32(0));
        assertEq(
            harness.append(bytes32(uint256(1))), hex"21db8421fb719c4d28af3cda6aeee3388f75e2cc467bfc7b950d32a425f7d355"
        );
        assertEq(harness.sealedRoot(0), root);
    }

    function testFullDepthAndUnitEpochs() external {
        FullEpochBoundary boundary = new FullEpochBoundary();
        boundary.prepare();
        (bytes32 zeroRoot,) = boundary.checkpoint();
        assertEq(boundary.append(0), zeroRoot);
        assertEq(boundary.sealedRoot(0), bytes32(0));
        bytes32 first = boundary.append(bytes32(uint256(1)));
        assertEq(boundary.sealedRoot(0), zeroRoot);
        harness.init(1);
        assertEq(harness.append(bytes32(uint256(1))), first);
        harness.append(bytes32(uint256(2)));
        assertEq(harness.sealedRoot(0), first);
    }

    function testLastLeafOfFullEpoch() external {
        // A complete epoch of zero leaves except for a final uint256(1).
        bytes32 root = hex"2b9039372c4045ca0acb192c060723178377cb83a6f07d845c612f6423773cab";
        uint64 count = uint64(1) << 32;
        bytes32 value = bytes32(uint256(1));
        bytes32[] memory siblings = new bytes32[](32);
        for (uint256 i = 1; i < 32; ++i) {
            siblings[i] = Hashes.efficientKeccak256(siblings[i - 1], siblings[i - 1]);
        }
        bytes32[] memory leaves = new bytes32[](1);
        leaves[0] = value;
        harness.range(root, count, count - 1, leaves, siblings);
        harness.leaf(root, count, count - 1, value, siblings);
        vm.expectRevert(EpochIMT.InvalidRange.selector);
        harness.leaf(root, count, count - 2, value, siblings);
        vm.expectRevert(EpochIMT.InvalidRange.selector);
        harness.leaf(root, count - 1, count - 1, value, siblings);
        vm.expectRevert(EpochIMT.InvalidRange.selector);
        harness.leaf(root, count + 1, count - 1, value, siblings);
        vm.expectRevert(EpochIMT.InvalidRange.selector);
        harness.leaf(root, count, count - 1, value, new bytes32[](31));
        vm.expectRevert(EpochIMT.InvalidRange.selector);
        harness.leaf(root, count, count - 1, value, new bytes32[](33));
    }

    function testRangeConsumesBoundaryNodesInOrder() external {
        harness.init(7);
        bytes32 root;
        for (uint256 i = 1; i <= 5; ++i) root = harness.append(bytes32(i));
        bytes32[] memory leaves = new bytes32[](3);
        for (uint256 i; i < 3; ++i) leaves[i] = bytes32(i + 2);
        // Opening positions [1,3]: left neighbour at level 0, then the right
        // subtree at level 2 containing the last leaf, then empty right subtrees.
        bytes32[] memory aux = new bytes32[](31);
        aux[0] = bytes32(uint256(1));
        bytes32 empty = Hashes.efficientKeccak256(0, 0);
        aux[1] = Hashes.efficientKeccak256(Hashes.efficientKeccak256(bytes32(uint256(5)), 0), empty);
        empty = Hashes.efficientKeccak256(empty, empty);
        for (uint256 i = 2; i < 31; ++i) {
            empty = Hashes.efficientKeccak256(empty, empty);
            aux[i] = empty;
        }
        assertEq(
            keccak256(abi.encodePacked(aux)), hex"8fd3daf3e5b187a5d6324a28260fdb628dfdcf8559f8a82c0f5e52a491838129"
        );
        harness.range(root, 5, 1, leaves, aux);
        (aux[0], aux[1]) = (aux[1], aux[0]);
        vm.expectRevert(EpochIMT.InvalidRange.selector);
        harness.range(root, 5, 1, leaves, aux);
        vm.expectRevert(EpochIMT.InvalidRange.selector);
        harness.range(root, 5, 3, leaves, aux);
    }

    function testExactDelegatedGasAndOuterFailure() external {
        address delegate = makeAddr("implementation");
        address authority = makeAddr("delegation");
        vm.etch(delegate, hex"5a5f5500"); // Record the first GAS opcode.
        vm.etch(authority, abi.encodePacked(hex"ef0100", delegate));
        vm.cool(authority);
        vm.cool(delegate);
        uint64 budget = 120000;
        assertTrue(harness.exact(authority, "", budget, 3000));
        assertEq(uint256(vm.load(authority, 0)), budget - 2);
        assertTrue(harness.exact(authority, "", budget + 1, 3000));
        assertEq(uint256(vm.load(authority, 0)), budget - 1);
        // This outer budget can cover one cold lookup plus EIP-150, but not two.
        vm.cool(authority);
        vm.cool(delegate);
        (bool outer, bytes memory data) =
            address(harness).call{gas: budget + 7000}(abi.encodeCall(harness.exact, (authority, "", budget, 1000)));
        assertFalse(outer);
        assertEq(bytes4(data), GasEnvelope.InsufficientCallGas.selector);
        assertEq(uint256(vm.load(authority, 0)), budget - 1);
        vm.etch(delegate, hex"5f5ffd");
        assertFalse(harness.exact(authority, "", budget, 3000));
        vm.etch(delegate, hex"5f5f5260205ff3"); // ABI false but successful CALL.
        assertTrue(harness.exact(authority, "", budget, 3000));
    }

    function testTwoLayerGasAndTypedOutcome() external {
        address target = makeAddr("target");
        vm.etch(target, hex"5a5f5500");
        uint64 targetGas = 120000;
        bytes memory action = abi.encodeCall(harness.exact, (target, bytes(""), targetGas, 3000));
        assertTrue(harness.dispatch(address(harness), action, 150000, 5000));
        assertEq(uint256(vm.load(target, 0)), targetGas - 2);
        vm.expectRevert(GasEnvelope.InvalidCallerResult.selector);
        harness.dispatch(address(harness), action, 100000, 5000);
        vm.etch(target, hex"fe"); // Invalid opcode consumes the target budget.
        assertFalse(harness.dispatch(address(harness), action, 150000, 5000));
        vm.etch(target, hex"6101005ff3"); // 256 bytes cannot encode Caller.success.
        vm.expectRevert(GasEnvelope.InvalidCallerResult.selector);
        harness.dispatch(target, "", 150000, 5000);
    }

    function testEmbeddedBranchAndCanonicalPath() external {
        bytes32 slot = bytes32(uint256(4));
        bytes32 key = keccak256(abi.encode(slot));
        bytes[] memory children = new bytes[](17);
        for (uint256 i; i < 17; ++i) children[i] = hex"80";
        uint256 last = uint256(key) & 15;
        children[last] = hex"c22001"; // Empty suffix and included storage value 1.
        children[last ^ 1] = hex"c22002";
        bytes[] memory extension = new bytes[](2);
        extension[0] = RLP.encode(bytes32((uint256(1) << 252) | (uint256(key) >> 4)));
        extension[1] = RLP.encode(children); // Under 32 bytes, nested directly in the extension.
        bytes[] memory proof = new bytes[](1);
        proof[0] = RLP.encode(extension);
        (bool exists, uint256 value) = harness.storageSlot(keccak256(proof[0]), slot, proof);
        assertTrue(exists);
        assertEq(value, 1);
        extension[0] = RLP.encode(bytes(hex"01")); // Invalid low nibble in an even path.
        proof[0] = RLP.encode(extension);
        vm.expectRevert(StateProof.InvalidProof.selector);
        harness.storageSlot(keccak256(proof[0]), slot, proof);
        bytes[] memory empty = new bytes[](0);
        (exists, value) = harness.storageSlot(keccak256(hex"80"), slot, empty);
        assertFalse(exists);
        assertEq(value, 0);
        vm.expectRevert(StateProof.InvalidProof.selector);
        harness.storageSlot(bytes32(uint256(1)), slot, empty);
    }
}
