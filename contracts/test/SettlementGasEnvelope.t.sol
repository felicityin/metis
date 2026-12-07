// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {SignedTransaction} from "./SignedTransaction.sol";
import {TransparentUpgradeableProxy} from "@openzeppelin/contracts/proxy/transparent/TransparentUpgradeableProxy.sol";
import {L1Settlement} from "../contracts/l1/L1Settlement.sol";
import {HistoryRegistry} from "../contracts/l1/HistoryRegistry.sol";
import {DevelopmentProofFixtures} from "../contracts/dev/l1/DevelopmentProofFixtures.sol";
import {BatchManifest, batchId, publicationId} from "../contracts/l1/BatchManifest.sol";
import {
    StateAnchor,
    OutboxCheckpoint,
    ProofConfig,
    SettlementPublicValues,
    SettlementClaim,
    chainDigest,
    BATCHES_TAG,
    REPLAYS_TAG,
    GENESIS_PROOF_CONFIG
} from "../contracts/l1/SettlementRange.sol";

/// @dev Checks settlement gas limits under Osaka and Amsterdam, including Outbox domain cutover. Each settlement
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
    /// @dev Blobs of a 16 MiB Batch at 31 payload bytes per field element.
    uint32 private constant MAX_BATCH_BLOBS = 133;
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

    /// @dev Most Batches measured in one settlement. The contract sets no cap: the prover groups Batches so that
    ///      the transaction fits L1.
    uint32 private constant BATCHES = 16;

    /// @dev Settlement shapes `[Batches, blobs per Batch]`: one full Batch, and `BATCHES` full and one-blob
    ///      Batches. Cost grows with both counts. Every blob is its own publication.
    function _shapes() private pure returns (uint32[2][3] memory) {
        return [[uint32(1), MAX_BATCH_BLOBS], [BATCHES, MAX_BATCH_BLOBS], [BATCHES, uint32(1)]];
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
        uint32[2][3] memory shapes = _shapes();
        for (uint256 k; k < shapes.length; ++k) {
            uint64 peak;
            for (uint256 i; i < cases.length; ++i) {
                if (!scheduled && cases[i].postDomain == NEXT) continue;
                uint256 snapshot = vm.snapshotState();
                uint64 used = this.settle(cases[i], shapes[k][0], shapes[k][1]);
                if (used > peak) peak = used;
                assertTrue(vm.revertToState(snapshot));
            }
            emit log_named_uint(string.concat("batches ", vm.toString(shapes[k][0])), shapes[k][1]);
            emit log_named_uint(
                scheduled ? "  peak frame gas with successor" : "  peak frame gas without successor", peak
            );
        }
    }

    /// @dev Settle one shape on one path in its own call frame, so test memory does not accumulate across cases.
    function settle(Path calldata path, uint32 count, uint32 blobs) external returns (uint64 used) {
        (bytes memory data, uint64 postH) = _settlement(path, count, blobs);
        used = _execute(data);
        assertEq(registry.latestAcceptedHeight(), postH);
    }

    /// @dev Seed `count` registered Batches of `blobs` blobs each, one publication per blob, above the parent of
    ///      `path`, pin a proof of their settlement and return the acceptRange calldata and the post height.
    function _settlement(Path memory path, uint32 count, uint32 blobs)
        private
        returns (bytes memory data, uint64 postH)
    {
        uint64 parentH = _seedParent(path);
        SettlementPublicValues memory values;
        (values.network, values.instance, values.profile) = (NETWORK, INSTANCE, PROFILE);
        (values.historyCheckpointID, values.parent) = (PROFILE, registry.currentAnchor());
        values.post = _post(path, parentH + count + path.postE - path.parentE);
        postH = values.post.consensusHeight;
        (BatchManifest[] memory manifests, uint32[][] memory covers) = _chain(values, parentH, count, blobs);
        bytes memory proof = abi.encode(keccak256(abi.encode(values)));
        SettlementClaim memory claim = SettlementClaim(values.replay, values.historyCheckpointID, values.post);
        verifier.pin(registry.proofPublicValues(GENESIS_PROOF_CONFIG, values.batch, claim), proof);
        data = abi.encodeCall(L1Settlement.acceptRange, (GENESIS_PROOF_CONFIG, manifests, covers, claim, proof));
        emit log_named_uint("  calldata bytes", data.length);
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

    /// @dev Register `count` chained Batches from the parent to the post-anchor of `values`, one height each but
    ///      the last, and fold their IDs and replay commitments into `values`.
    function _chain(SettlementPublicValues memory values, uint64 parentH, uint32 count, uint32 blobs)
        private
        returns (BatchManifest[] memory manifests, uint32[][] memory covers)
    {
        (bytes32[] memory hashes, uint32[] memory cover) = _blobs(blobs);
        manifests = new BatchManifest[](count);
        covers = new uint32[][](count);
        bytes32 previous = values.parent.consensusBlockID;
        for (uint32 j; j < count; ++j) {
            uint64 start = parentH + 1 + j;
            bool last = j + 1 == count;
            manifests[j] = _seedBatch(
                start,
                last ? values.post.consensusHeight : start,
                previous,
                last ? values.post.consensusBlockID : keccak256(abi.encode(start)),
                hashes
            );
            covers[j] = cover;
            previous = manifests[j].lastBlockId;
            bytes32 id = batchId(manifests[j]);
            if (j == 0) {
                (values.batch, values.replay) = (id, manifests[j].replayCommitment);
            } else {
                values.batch = chainDigest(BATCHES_TAG, values.batch, id);
                values.replay = chainDigest(REPLAYS_TAG, values.replay, manifests[j].replayCommitment);
            }
        }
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

    /// @dev `blobs` versioned hashes of the zero polynomial, each covered by its own publication.
    function _blobs(uint32 blobs) private pure returns (bytes32[] memory hashes, uint32[] memory cover) {
        bytes memory infinity = new bytes(48);
        infinity[0] = 0xc0;
        bytes32 versioned = bytes32(uint256(uint248(uint256(sha256(infinity)))) | (uint256(1) << 248));
        hashes = new bytes32[](blobs);
        cover = new uint32[](blobs);
        for (uint32 i; i < blobs; ++i) {
            (hashes[i], cover[i]) = (versioned, 1);
        }
    }

    /// @dev Register a Batch over `start..end` by storage, with every blob its own publication.
    function _seedBatch(uint64 start, uint64 end, bytes32 parentId, bytes32 last, bytes32[] memory hashes)
        private
        returns (BatchManifest memory m)
    {
        m = BatchManifest(
            NETWORK,
            PROFILE,
            PROFILE,
            1,
            start,
            end,
            parentId,
            last,
            keccak256(abi.encode("replay", start)),
            uint64(hashes.length - 1) * 4096 * 31 + 1,
            hashes
        );
        bytes32 id = batchId(m);
        // Every singleton lookup has a distinct cold key, including equal hashes at different positions.
        vm.store(address(registry), keccak256(abi.encode(id, uint256(10))), bytes32(hashes.length));
        bytes32[] memory one = new bytes32[](1);
        for (uint32 i; i < hashes.length; ++i) {
            one[0] = hashes[i];
            vm.store(
                address(registry),
                keccak256(abi.encode(publicationId(INSTANCE, id, i, one), uint256(11))),
                bytes32(uint256(1))
            );
        }
    }

    function _execute(bytes memory data) private returns (uint64) {
        executeSigned(PROVER_KEY, address(registry), data, TX_GAS_CAP - 12 * data.length);
        return vm.lastFrameGas().gasTotalUsed;
    }
}
