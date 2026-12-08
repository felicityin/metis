// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {SignedTransaction} from "./SignedTransaction.sol";
import {TransparentUpgradeableProxy} from "@openzeppelin/contracts/proxy/transparent/TransparentUpgradeableProxy.sol";
import {L1Settlement} from "../contracts/l1/L1Settlement.sol";
import {HistoryRegistry} from "../contracts/l1/HistoryRegistry.sol";
import {DevelopmentProofFixtures} from "../contracts/dev/l1/DevelopmentProofFixtures.sol";
import {
    StateAnchor,
    OutboxCheckpoint,
    ProofConfig,
    SettlementPublicValues,
    SettlementClaim,
    GENESIS_PROOF_CONFIG
} from "../contracts/l1/SettlementRange.sol";

/// @dev Checks settlement gas limits under Osaka and Amsterdam, including Outbox domain cutover. The transaction
///      carries the claim and the proof only, so neither its size nor its gas depends on how many Batches or blobs
///      it settles: the proof authenticates their registrations and publications. Each settlement
///      runs as a real transaction whose gas limit leaves room for every calldata byte to be nonzero: both forks
///      charge at most 12 extra intrinsic gas per byte that becomes nonzero, so success under
///      `TX_GAS_CAP - 12 * calldata.length` proves the worst encoding fits `TX_GAS_CAP`.
contract SettlementGasEnvelopeTest is SignedTransaction {
    bytes32 private constant NETWORK = keccak256("network");
    bytes32 private constant INSTANCE = keccak256("instance");
    bytes32 private constant PROFILE = keccak256("profile");
    bytes32 private constant INITIAL = keccak256("initial");
    bytes32 private constant NEXT = keccak256("next");
    bytes32 private constant EPOCH = keccak256("epoch");
    uint256 private constant PROVER_KEY = 1;
    /// @dev `acceptRange` calldata with a 32-byte development proof: the selector, the configuration name, the
    ///      13-word claim, and the proof's offset, length and one word.
    uint256 private constant CALLDATA_BYTES = 4 + 32 * (1 + 13 + 3);
    uint256 private constant TX_GAS_CAP = 1 << 24;
    uint64 private constant ACTIVATION = 20;

    L1Settlement private registry;
    DevelopmentProofFixtures private verifier;

    // A zero domain in a row denotes Disabled. E=0 denotes the fresh Genesis parent.
    /// @dev Fixture state and identities for a fork-specific settlement run.
    struct Path {
        uint64 parentE;
        uint64 postE;
        bytes32 parentDomain;
        bytes32 postDomain;
        bool increment;
    }

    function testMaximumSettlementTransactionOsaka() external {
        vm.expectCall(address(0x0a), bytes(""), 0);
        _run("osaka", true);
        _run("osaka", false);
    }

    function testMaximumSettlementTransactionAmsterdam() external {
        vm.expectCall(address(0x0a), bytes(""), 0);
        _run("amsterdam", true);
        _run("amsterdam", false);
    }

    function _deploy(bool scheduled) private {
        HistoryRegistry history = new HistoryRegistry(NETWORK, INSTANCE, PROFILE, type(uint64).max, 32);
        verifier = new DevelopmentProofFixtures();
        L1Settlement implementation = new L1Settlement(
            history, address(verifier), INITIAL, scheduled ? NEXT : bytes32(0), scheduled ? ACTIVATION : 0
        );
        L1Settlement.SourceProfileRange[] memory profiles = new L1Settlement.SourceProfileRange[](1);
        profiles[0] = L1Settlement.SourceProfileRange(1, PROFILE);
        registry = L1Settlement(
            address(
                new TransparentUpgradeableProxy(
                    address(implementation),
                    address(this),
                    abi.encodeCall(
                        L1Settlement.initialize,
                        (
                            address(this),
                            NETWORK,
                            INSTANCE,
                            PROFILE,
                            profiles,
                            L1Settlement.GenesisAnchor(NETWORK, PROFILE, INSTANCE, PROFILE),
                            ProofConfig(
                                keccak256("aggregation vkey"),
                                keccak256("range vkey"),
                                keccak256("da vkey"),
                                keccak256("rollup config")
                            )
                        )
                    )
                )
            )
        );
        registry.setProver(vm.addr(PROVER_KEY), true);
        vm.store(address(history), keccak256(abi.encode(PROFILE, uint256(0))), bytes32(uint256(1)));
        assertTrue(history.registered(PROFILE));
    }

    function _run(string memory fork, bool scheduled) private {
        vm.setEvmVersion(fork);
        vm.fee(0);
        vm.deal(vm.addr(PROVER_KEY), 1 ether);
        _deploy(scheduled);

        Path[15] memory cases = [
            Path(0, 0, 0, 0, false),
            Path(0, 1, 0, 0, false),
            Path(0, 1, 0, INITIAL, false),
            Path(0, 20, 0, NEXT, false),
            Path(5, 5, 0, 0, false),
            Path(5, 6, 0, 0, false),
            Path(5, 6, 0, INITIAL, false),
            Path(5, 20, 0, NEXT, false),
            Path(5, 5, INITIAL, INITIAL, false),
            Path(5, 6, INITIAL, INITIAL, false),
            Path(5, 6, INITIAL, INITIAL, true),
            Path(5, 20, INITIAL, NEXT, false),
            Path(20, 20, NEXT, NEXT, false),
            Path(20, 21, NEXT, NEXT, false),
            Path(20, 21, NEXT, NEXT, true)
        ];
        uint64 peak;
        for (uint256 i; i < cases.length; ++i) {
            if (!scheduled && cases[i].postDomain == NEXT) continue;
            uint256 snapshot = vm.snapshotState();
            uint64 used = this.settle(cases[i]);
            if (used > peak) peak = used;
            assertTrue(vm.revertToState(snapshot));
        }
        emit log_named_uint(scheduled ? "peak frame gas with successor" : "peak frame gas without successor", peak);
    }

    /// @dev Settle on one path in its own call frame, so test memory does not accumulate across cases.
    function settle(Path calldata path) external returns (uint64 used) {
        (bytes memory data, uint64 postH) = _settlement(path);
        used = _execute(data);
        assertEq(registry.latestAcceptedHeight(), postH);
    }

    /// @dev Pin a proof of a settlement of 16 heights above the parent of `path` and return the acceptRange
    ///      calldata and the post height. Its Batches are the proof's matter: the contract takes their commitment.
    function _settlement(Path memory path) private returns (bytes memory data, uint64 postH) {
        uint64 parentH = _seedParent(path);
        SettlementPublicValues memory values;
        (values.network, values.instance, values.profile) = (NETWORK, INSTANCE, PROFILE);
        (values.batch, values.replay) = (keccak256("batches"), keccak256("replays"));
        (values.historyCheckpointID, values.parent) = (PROFILE, registry.currentAnchor());
        values.post = _post(path, parentH + 16 + path.postE - path.parentE);
        postH = values.post.consensusHeight;
        bytes memory proof = abi.encode(keccak256(abi.encode(values)));
        SettlementClaim memory claim =
            SettlementClaim(values.batch, values.replay, values.historyCheckpointID, values.post);
        verifier.pin(registry.proofPublicValues(GENESIS_PROOF_CONFIG, claim), proof);
        data = abi.encodeCall(L1Settlement.acceptRange, (GENESIS_PROOF_CONFIG, claim, proof));
        assertEq(data.length, CALLDATA_BYTES);
    }

    /// @dev Seed the accepted parent of `path` and return its consensus height. The real proxy must read and
    ///      verify the complete anchor.
    function _seedParent(Path memory path) private returns (uint64 parentH) {
        parentH = path.parentE == 0 ? 0 : path.parentE + 3;
        if (parentH == 0) return 0;
        vm.store(address(registry), bytes32(uint256(4)), bytes32(uint256(parentH)));
        uint256 base = uint256(keccak256(abi.encode(parentH, uint256(13))));
        bytes32[12] memory record = [
            NETWORK,
            PROFILE,
            bytes32(uint256(parentH)),
            NETWORK,
            PROFILE,
            bytes32(uint256(path.parentE)),
            INSTANCE,
            PROFILE,
            bytes32(uint256(path.parentDomain == 0 ? 0 : 1)),
            path.parentDomain,
            path.parentDomain == 0 ? bytes32(0) : EPOCH,
            bytes32(uint256(path.parentDomain == 0 ? 0 : 3))
        ];
        for (uint256 i; i < 12; ++i) vm.store(address(registry), bytes32(base + i), record[i]);
    }

    /// @dev The post-anchor of `path` at consensus height `postH`.
    function _post(Path memory path, uint64 postH) private view returns (StateAnchor memory post) {
        post = registry.currentAnchor();
        post.consensusHeight = postH;
        post.consensusBlockID = keccak256("next block");
        post.consensusStateRoot = keccak256("next CL");
        post.executionHeight = path.postE;
        if (path.postE != path.parentE) {
            post.executionBlockHash = keccak256("next EL");
            post.executionStateRoot = keccak256("next state");
        }
        if (path.postDomain != 0) post.outbox = OutboxCheckpoint(true, path.postDomain, EPOCH, path.increment ? 4 : 3);
    }

    function _execute(bytes memory data) private returns (uint64) {
        executeSigned(PROVER_KEY, address(registry), data, TX_GAS_CAP - 12 * data.length);
        return vm.lastFrameGas().gasTotalUsed;
    }
}
