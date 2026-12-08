// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;
import {Test} from "forge-std/Test.sol";
import {
    TransparentUpgradeableProxy,
    ITransparentUpgradeableProxy
} from "@openzeppelin/contracts/proxy/transparent/TransparentUpgradeableProxy.sol";
import {ProxyAdmin} from "@openzeppelin/contracts/proxy/transparent/ProxyAdmin.sol";
import {ERC1967Utils} from "@openzeppelin/contracts/proxy/ERC1967/ERC1967Utils.sol";
import {L1Settlement} from "../contracts/l1/L1Settlement.sol";
import {BatchManifest, batchId} from "../contracts/l1/BatchManifest.sol";

import {HistoryRegistry} from "../contracts/l1/HistoryRegistry.sol";
import {MockProofVerifier} from "../contracts/dev/l1/MockProofVerifier.sol";
import {IZKMVerifier} from "@zkm-contracts/IZKMVerifier.sol";
import {OutboxCheckpoint, SettlementProofValues} from "../contracts/l1/SettlementRange.sol";
import {RollupConfig, rollupConfigHash, GENESIS_PROOF_CONFIG} from "../contracts/l1/SettlementRange.sol";
import {
    SettlementPublicValues,
    SettlementClaim,
    StateAnchor,
    AcceptedRecord,
    ProofConfig
} from "../contracts/l1/SettlementRange.sol";
import {DevelopmentProofFixtures} from "../contracts/dev/l1/DevelopmentProofFixtures.sol";
import {acceptedID, chainDigest, BATCHES_TAG, REPLAYS_TAG} from "../contracts/l1/SettlementRange.sol";
import {L1AcceptedFinalityVerifier} from "../contracts/l1/L1AcceptedFinalityVerifier.sol";

/// @dev Wrapper for checking the immediate publisher and actual blob transaction context.
contract PublicationForwarder {
    /// @dev Forward initial one-blob publication through the wrapper.
    function forward(L1Settlement registry, bytes32 id, bytes calldata manifest) external {
        registry.publishDA(id, 0, 1, manifest);
    }
}

/// @dev Checks publication coverage, range acceptance, Outbox cutover and specific Accepted finality.
contract L1SettlementTest is Test {
    L1Settlement registry;
    uint64 constant TWO_BLOB_MIN_BYTES = 4096 * 31 + 1;
    /// @dev acceptRange calldata for one maximum (133-blob) Batch, each blob its own publication.
    uint256 constant CALLDATA_ONE_MAXIMUM_BATCH = 9636;
    bytes32 constant NETWORK = keccak256("network");
    bytes32 constant INSTANCE = keccak256("instance");
    bytes32 constant PROFILE = keccak256("profile");
    address publisher = address(0x1234);

    function setUp() public {
        deploySettlement(0, 0, 0);
    }

    /// @dev Program keys and rollup configuration the test settlements are initialized with.
    function proofConfig() private pure returns (ProofConfig memory) {
        return ProofConfig(
            keccak256("aggregation vkey"), keccak256("range vkey"), keccak256("da vkey"), keccak256("rollup config")
        );
    }

    /// @dev The part of the public values a prover submits.
    function claim(SettlementPublicValues memory v) private pure returns (SettlementClaim memory) {
        return SettlementClaim(v.replay, v.historyCheckpointID, v.post);
    }

    /// @dev The bytes a proof of `v` commits under a configuration, as the aggregation program builds them.
    function committed(SettlementPublicValues memory v, ProofConfig memory config) private pure returns (bytes memory) {
        return abi.encode(
            SettlementProofValues(
                v.network,
                v.instance,
                v.profile,
                v.batch,
                v.replay,
                v.historyCheckpointID,
                config.rollupConfigHash,
                config.rangeVkeyCommitment,
                config.daVkeyCommitment,
                v.parent,
                v.post
            )
        );
    }

    function committed(SettlementPublicValues memory v) private pure returns (bytes memory) {
        return committed(v, proofConfig());
    }

    function deploySettlement(bytes32 outboxDomain, bytes32 successor, uint64 activationE) private {
        L1Settlement.SourceProfileRange[] memory profiles = new L1Settlement.SourceProfileRange[](1);
        profiles[0] = L1Settlement.SourceProfileRange(1, PROFILE);
        registry = L1Settlement(
            address(
                new TransparentUpgradeableProxy(
                    address(
                        new L1Settlement(
                            new HistoryRegistry(NETWORK, INSTANCE, PROFILE, type(uint64).max, 32),
                            address(new DevelopmentProofFixtures()),
                            outboxDomain,
                            successor,
                            activationE
                        )
                    ),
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
                            proofConfig()
                        )
                    )
                )
            )
        );
        registry.setDAPublisher(publisher, true);
    }

    function testMaximumCanonicalDevelopmentCalldata() public pure {
        // 16 MiB at 31 payload bytes per field element.
        uint32 blobs = 133;
        BatchManifest memory manifest;
        manifest.blobVersionedHashes = new bytes32[](blobs);
        uint32[] memory lengths = new uint32[](blobs);
        for (uint32 i; i < blobs; ++i) {
            lengths[i] = 1;
        }
        SettlementPublicValues memory values;
        (BatchManifest[] memory ms, uint32[][] memory ls) = single(manifest, lengths);
        bytes memory callData =
            abi.encodeCall(L1Settlement.acceptRange, (GENESIS_PROOF_CONFIG, ms, ls, claim(values), new bytes(32)));
        assertEq(callData.length, CALLDATA_ONE_MAXIMUM_BATCH);
    }

    function testFirstActiveSettlementWritesOnlyAcceptedRecordAndHead() public {
        bytes32 domain = keccak256("active outbox");
        deploySettlement(domain, 0, 0);
        registry.setProver(address(this), true);
        vm.mockCall(
            address(registry.historyRegistry()),
            abi.encodeWithSignature("registered(bytes32)", PROFILE),
            abi.encode(true)
        );
        Range memory r = rangeFixture();
        r.v.post.executionHeight = 1;
        r.v.post.executionBlockHash = keccak256("new execution");
        r.v.post.executionStateRoot = keccak256("new state");
        r.v.post.outbox.present = true;
        r.v.post.outbox.identity = domain;
        r.v.post.outbox.root = keccak256("epoch");
        r.v.post.outbox.count = 1;
        DevelopmentProofFixtures(registry.rangeVerifier()).pin(committed(r.v), hex"aa");

        // The first nonempty Accepted can allocate every field and the previously empty head.
        vm.record();
        accept(r, hex"aa");
        (, bytes32[] memory writes) = vm.accesses(address(registry));
        bytes32 base = keccak256(abi.encode(uint64(1), uint256(13)));
        uint256 seen;
        for (uint256 i; i < writes.length; ++i) {
            bytes32 slot = writes[i];
            uint256 index = slot == bytes32(uint256(4)) ? 12 : uint256(slot) - uint256(base);
            assertLt(index, 13);
            assertTrue(vm.load(address(registry), slot) != 0);
            seen |= 1 << index;
        }
        assertEq(seen, (1 << 13) - 1);
    }

    function testNonemptyOutboxAndCLOnlyInheritance() public {
        bytes32 domain = keccak256("bridge domain");
        deploySettlement(domain, 0, 0);
        registry.setProver(address(this), true);
        vm.mockCall(
            address(registry.historyRegistry()),
            abi.encodeWithSignature("registered(bytes32)", PROFILE),
            abi.encode(true)
        );
        Range memory r = rangeFixture();
        r.v.post.executionHeight++;
        r.v.post.executionBlockHash = keccak256("execution block");
        r.v.post.executionStateRoot = keccak256("execution state");
        r.v.post.outbox.present = true;
        r.v.post.outbox.identity = domain;
        r.v.post.outbox.root = keccak256("epoch root");
        r.v.post.outbox.count = 1;
        DevelopmentProofFixtures fixture = DevelopmentProofFixtures(registry.rangeVerifier());
        // The proof, not the contract, binds the Outbox identity and its count and root across heights.
        fixture.pin(committed(r.v), hex"aa");
        accept(r, hex"aa");
        (, bytes32 first) = registry.readAcceptedRecord(1);
        r = rangeFixture();
        fixture.pin(committed(r.v), hex"aa");
        accept(r, hex"aa");
        (AcceptedRecord memory inherited, bytes32 second) = registry.readAcceptedRecord(2);
        assertEq(inherited.postAnchor.outbox.root, keccak256("epoch root"));
        assertEq(inherited.postAnchor.outbox.count, 1);
        assertNotEq(first, second);
    }

    function testOutboxCutoverUsesExecutionHeightAndKeepsHistoricalRecord() public {
        bytes32 oldDomain = keccak256("initial outbox");
        bytes32 nextDomain = keccak256("successor outbox");
        bytes32 oldRoot = keccak256("old partially filled epoch");
        bytes32 newRoot = keccak256("successor empty epoch");
        deploySettlement(oldDomain, nextDomain, 2);
        registry.setProver(address(this), true);
        vm.mockCall(
            address(registry.historyRegistry()),
            abi.encodeWithSignature("registered(bytes32)", PROFILE),
            abi.encode(true)
        );
        DevelopmentProofFixtures fixture = DevelopmentProofFixtures(registry.rangeVerifier());

        // The proof, not the contract, selects the Outbox identity by execution height.
        // H1/E1 opens the old outbox.
        Range memory r = rangeFixture();
        r.v.post.executionHeight = 1;
        r.v.post.executionBlockHash = keccak256("E1");
        r.v.post.executionStateRoot = keccak256("state E1");
        r.v.post.outbox.present = true;
        r.v.post.outbox.identity = oldDomain;
        r.v.post.outbox.count = 3;
        r.v.post.outbox.root = oldRoot;
        fixture.pin(committed(r.v), hex"aa");
        accept(r, hex"aa");
        (, bytes32 historicalID) = registry.readAcceptedRecord(1);

        // H2/E1 inherits the primary despite H reaching the numeric boundary.
        r = rangeFixture();
        fixture.pin(committed(r.v), hex"aa");
        accept(r, hex"aa");

        // H3/E2 resets the count under the new identity.
        r = rangeFixture();
        r.v.post.executionHeight = 2;
        r.v.post.executionBlockHash = keccak256("E2");
        r.v.post.executionStateRoot = keccak256("state E2");
        r.v.post.outbox.identity = nextDomain;
        r.v.post.outbox.count = 0;
        r.v.post.outbox.root = newRoot;
        fixture.pin(committed(r.v), hex"aa");
        accept(r, hex"aa");

        (AcceptedRecord memory old, bytes32 oldID) = registry.readAcceptedRecord(1);
        assertEq(oldID, historicalID);
        assertEq(old.postAnchor.outbox.root, oldRoot);
        assertEq(old.postAnchor.outbox.count, 3);
        assertEq(old.postAnchor.outbox.identity, oldDomain);
        (AcceptedRecord memory next, bytes32 nextID) = registry.readAcceptedRecord(3);
        assertNotEq(oldID, nextID);
        assertEq(next.postAnchor.outbox.identity, nextDomain);
        assertEq(next.postAnchor.outbox.root, newRoot);
        assertEq(next.postAnchor.outbox.count, 0);
    }

    function testWrapperAuthorizationAndActualCarrierIdentity() public {
        bytes32[] memory expected = new bytes32[](1);
        expected[0] = bytes32(uint256(1) << 248);
        BatchManifest memory m = BatchManifest(NETWORK, PROFILE, PROFILE, 1, 1, 1, 0, 0, 0, 42, expected);
        bytes32 id = batchId(m);
        bytes32[] memory actual = new bytes32[](1);
        actual[0] = bytes32(uint256(expected[0]) + 1);
        vm.blobhashes(actual);

        PublicationForwarder forwarder = new PublicationForwarder();
        vm.prank(publisher);
        vm.expectRevert(L1Settlement.Unauthorized.selector);
        forwarder.forward(registry, id, abi.encode(m));
        assertEq(registry.batchBlobCount(id), 0);

        registry.setDAPublisher(address(forwarder), true);
        forwarder.forward(registry, id, abi.encode(m));
        bytes32 domain = keccak256("METIS_PUBLICATION_V1");
        assertTrue(registry.publications(keccak256(abi.encode(domain, INSTANCE, id, uint32(0), actual))));
        assertFalse(registry.publications(keccak256(abi.encode(domain, INSTANCE, id, uint32(0), expected))));
    }

    function testOutOfOrderAndRevocation() public {
        bytes32[] memory hashes = new bytes32[](2);
        hashes[0] = bytes32(uint256(1) << 248);
        hashes[1] = bytes32(uint256(hashes[0]) + 1);
        BatchManifest memory m = BatchManifest(NETWORK, PROFILE, PROFILE, 1, 1, 2, 0, 0, 0, TWO_BLOB_MIN_BYTES, hashes);
        bytes32 id = batchId(m);
        bytes32[] memory part = new bytes32[](1);
        part[0] = hashes[1];
        vm.blobhashes(part);
        vm.startPrank(publisher);
        vm.expectRevert(L1Settlement.InvalidManifest.selector);
        registry.publishDA(id, 1, 1, bytes.concat(abi.encode(m), hex"00"));
        vm.expectRevert(L1Settlement.InvalidPublication.selector);
        registry.publishDA(id, 0, 2, abi.encode(m));
        assertEq(registry.batchBlobCount(id), 0);
        registry.publishDA(id, 1, 1, abi.encode(m));
        registry.publishDA(id, 1, 1, "");
        bytes32 publication = keccak256(abi.encode(keccak256("METIS_PUBLICATION_V1"), INSTANCE, id, uint32(1), part));
        assertTrue(registry.publications(publication));
        vm.stopPrank();
        registry.setDAPublisher(publisher, false);
        vm.prank(publisher);
        vm.expectRevert(L1Settlement.Unauthorized.selector);
        registry.publishDA(id, 0, 1, "");
        assertTrue(registry.publications(publication));
    }

    function testPublishedFuluRangeVector() public view {
        string memory json = vm.readFile("../spec/testvectors/da/accepted-range.json");
        BatchManifest memory manifest = abi.decode(vm.parseJsonBytes(json, ".manifest"), (BatchManifest));
        SettlementPublicValues memory v = abi.decode(vm.parseJsonBytes(json, ".publicValues"), (SettlementPublicValues));
        assertEq(batchId(manifest), v.batch);
        assertEq(v.batch, vm.parseJsonBytes32(json, ".batchID"));
        // Settlement no longer evaluates blobs; the range proof does. The vector's opening still verifies under
        // the point-evaluation precompile against the versioned hash the BatchID commits to.
        (bool ok, bytes memory output) = address(0x0a)
            .staticcall(
                abi.encodePacked(
                    manifest.blobVersionedHashes[0],
                    vm.parseJsonBytes32(json, ".opening.Z"),
                    vm.parseJsonBytes32(json, ".opening.Y"),
                    vm.parseJsonBytes(json, ".opening.Commitment"),
                    vm.parseJsonBytes(json, ".opening.Proof")
                )
            );
        assertTrue(ok);
        assertEq(output.length, 64);
        assertEq(
            acceptedID(v.network, v.instance, AcceptedRecord(v.batch, v.profile, v.post)),
            vm.parseJsonBytes32(json, ".acceptedID")
        );
    }

    /// @dev Inputs for a development settlement range and its proof.
    struct Range {
        BatchManifest m;
        uint32[] lengths;
        SettlementPublicValues v;
    }

    function testDeferredProfileHistory() public {
        string memory json = vm.readFile("../spec/testvectors/da/deferred-profiles.json");
        Range[] memory ranges = new Range[](3);
        L1Settlement.SourceProfileRange[] memory schedule = new L1Settlement.SourceProfileRange[](3);
        for (uint256 i; i < ranges.length; ++i) {
            string memory prefix = string.concat(".Ranges[", vm.toString(i), "]");
            ranges[i].m = abi.decode(vm.parseJsonBytes(json, string.concat(prefix, ".Manifest")), (BatchManifest));
            string memory profile = string.concat(".Profiles[", vm.toString(i), "]");
            schedule[i] = L1Settlement.SourceProfileRange(
                uint64(vm.parseUint(vm.parseJsonString(json, string.concat(profile, ".start")))),
                vm.parseJsonBytes32(json, string.concat(profile, ".profile"))
            );
            Range memory r = ranges[i];
            r.lengths = new uint32[](1);
            r.lengths[0] = 1;
            r.v.network = r.m.networkInstanceId;
            r.v.instance = INSTANCE;
            r.v.profile = PROFILE;
            r.v.batch = batchId(r.m);
            r.v.replay = r.m.replayCommitment;
            r.v.historyCheckpointID = PROFILE;
            r.v.post.consensusHeight = uint64(vm.parseJsonUint(json, string.concat(prefix, ".Post.H")));
            r.v.post.consensusBlockID = vm.parseJsonBytes32(json, string.concat(prefix, ".Post.BlockID"));
            r.v.post.consensusStateRoot = vm.parseJsonBytes32(json, string.concat(prefix, ".Post.ConsensusRoot"));
            r.v.post.executionHeight = uint64(vm.parseJsonUint(json, string.concat(prefix, ".Post.E")));
            r.v.post.executionBlockHash = vm.parseJsonBytes32(json, string.concat(prefix, ".Post.ExecutionHash"));
            r.v.post.executionStateRoot = vm.parseJsonBytes32(json, string.concat(prefix, ".Post.ExecutionRoot"));
        }
        L1Settlement.GenesisAnchor memory g = L1Settlement.GenesisAnchor(
            vm.parseJsonBytes32(json, ".Genesis.GenesisBlockID"),
            vm.parseJsonBytes32(json, ".Genesis.ConsensusStateRoot"),
            vm.parseJsonBytes32(json, ".Genesis.ExecutionBlockHash"),
            vm.parseJsonBytes32(json, ".Genesis.ExecutionStateRoot")
        );
        HistoryRegistry history = registry.historyRegistry();
        DevelopmentProofFixtures fixture = DevelopmentProofFixtures(registry.rangeVerifier());
        registry = L1Settlement(
            address(
                new TransparentUpgradeableProxy(
                    address(new L1Settlement(history, address(fixture), 0, 0, 0)),
                    address(this),
                    abi.encodeCall(
                        L1Settlement.initialize,
                        (address(this), ranges[0].m.networkInstanceId, INSTANCE, PROFILE, schedule, g, proofConfig())
                    )
                )
            )
        );
        registry.setDAPublisher(address(this), true);
        registry.setProver(address(this), true);
        vm.mockCall(address(history), abi.encodeCall(history.registered, (PROFILE)), abi.encode(true));
        for (uint256 i; i < ranges.length; ++i) {
            Range memory r = ranges[i];
            vm.blobhashes(r.m.blobVersionedHashes);
            if (i == 0) {
                r.m.endHeight = 2;
                vm.expectRevert(L1Settlement.InvalidManifest.selector);
                registry.publishDA(batchId(r.m), 0, 1, abi.encode(r.m));
                r.m.endHeight = 1;
                r.m.sourceProtocolProfileId = schedule[1].profile;
                vm.expectRevert(L1Settlement.InvalidManifest.selector);
                registry.publishDA(batchId(r.m), 0, 1, abi.encode(r.m));
                r.m.sourceProtocolProfileId = schedule[0].profile;
            }
            registry.publishDA(r.v.batch, 0, 1, abi.encode(r.m));
            r.v.parent = i == 0 ? registry.currentAnchor() : ranges[i - 1].v.post;
            fixture.pin(committed(r.v), hex"01");
        }
        Range memory later = ranges[2];
        vm.expectRevert(L1Settlement.InvalidRange.selector);
        accept(later, hex"01");
        accept(ranges[0], hex"01");
        // The proof, not the contract, keeps Batches under different source profiles out of one settlement.
        for (uint256 i = 1; i < ranges.length; ++i) {
            Range memory r = ranges[i];
            accept(r, hex"01");
            assertEq(abi.encode(registry.currentAnchor()), abi.encode(r.v.post));
        }
        assertEq(registry.latestAcceptedHeight(), 5);
    }

    function rangeFixture() private returns (Range memory r) {
        StateAnchor memory parent = registry.currentAnchor();
        // The zero polynomial's commitment and its evaluation proof are G1 infinity.
        bytes memory infinity = new bytes(48);
        infinity[0] = 0xc0;
        bytes32[] memory hashes = new bytes32[](1);
        hashes[0] = bytes32((uint256(sha256(infinity)) & type(uint248).max) | (uint256(1) << 248));
        r.m = BatchManifest(
            NETWORK,
            PROFILE,
            PROFILE,
            1,
            parent.consensusHeight + 1,
            parent.consensusHeight + 1,
            parent.consensusBlockID,
            keccak256(abi.encode(parent)),
            INSTANCE,
            32,
            hashes
        );
        r.lengths = new uint32[](1);
        r.lengths[0] = 1;
        r.v.network = NETWORK;
        r.v.instance = INSTANCE;
        r.v.profile = PROFILE;
        r.v.batch = batchId(r.m);
        r.v.replay = INSTANCE;
        r.v.historyCheckpointID = PROFILE;
        r.v.parent = parent;
        r.v.post = registry.currentAnchor();
        r.v.post.consensusHeight++;
        r.v.post.consensusBlockID = r.m.lastBlockId;
        vm.blobhashes(hashes);
        vm.prank(publisher);
        registry.publishDA(r.v.batch, 0, 1, abi.encode(r.m));
    }

    /// @dev Wrap one batch's inputs as a single-batch settlement.
    function single(BatchManifest memory m, uint32[] memory lengths)
        private
        pure
        returns (BatchManifest[] memory ms, uint32[][] memory ls)
    {
        ms = new BatchManifest[](1);
        ls = new uint32[][](1);
        (ms[0], ls[0]) = (m, lengths);
    }

    /// @dev Submit a single-batch range.
    function accept(Range memory r, bytes memory proof) private {
        (BatchManifest[] memory ms, uint32[][] memory ls) = single(r.m, r.lengths);
        registry.acceptRange(GENESIS_PROOF_CONFIG, ms, ls, claim(r.v), proof);
    }

    function reject(Range memory r, bytes4 reason) private {
        uint64 beforeH = registry.latestAcceptedHeight();
        vm.expectRevert(reason);
        accept(r, hex"aa");
        assertEq(registry.latestAcceptedHeight(), beforeH);
        vm.expectRevert(L1Settlement.InvalidRange.selector);
        registry.readAcceptedRecord(r.m.endHeight);
    }

    function testRangeRejectsReorderedPublication() public {
        Range memory r = rangeFixture();
        bytes32 first = r.m.blobVersionedHashes[0];
        bytes32 second = first ^ bytes32(uint256(1));
        r.m.blobVersionedHashes = new bytes32[](2);
        r.m.blobVersionedHashes[0] = first;
        r.m.blobVersionedHashes[1] = second;
        r.m.encodedLength = TWO_BLOB_MIN_BYTES;
        r.v.batch = batchId(r.m);
        bytes32[] memory reversed = new bytes32[](2);
        reversed[0] = second;
        reversed[1] = first;
        vm.blobhashes(reversed);
        vm.prank(publisher);
        registry.publishDA(r.v.batch, 0, 2, abi.encode(r.m));
        registry.setProver(address(this), true);
        r.lengths[0] = 2;
        reject(r, L1Settlement.InvalidPublication.selector);
    }

    function testPublicationPartitionUsesRegisteredOffsets() public {
        Range memory r = rangeFixture();
        bytes32 first = r.m.blobVersionedHashes[0];
        r.m.blobVersionedHashes = new bytes32[](2);
        r.m.blobVersionedHashes[0] = first;
        r.m.blobVersionedHashes[1] = first;
        r.m.encodedLength = TWO_BLOB_MIN_BYTES;
        r.v.batch = batchId(r.m);
        vm.blobhashes(r.m.blobVersionedHashes);
        vm.prank(publisher);
        registry.publishDA(r.v.batch, 0, 2, abi.encode(r.m));
        registry.setProver(address(this), true);
        vm.mockCall(
            address(registry.historyRegistry()),
            abi.encodeWithSignature("registered(bytes32)", PROFILE),
            abi.encode(true)
        );
        DevelopmentProofFixtures(registry.rangeVerifier()).pin(committed(r.v), hex"aa");
        r.lengths = new uint32[](2);
        r.lengths[0] = 1;
        r.lengths[1] = 1;
        reject(r, L1Settlement.InvalidPublication.selector);
        r.lengths = new uint32[](1);
        r.lengths[0] = 2;
        accept(r, hex"aa");
        assertEq(registry.latestAcceptedHeight(), 1);
    }

    function testRangeAtomicityAndSpecificFinality() public {
        Range memory r = rangeFixture();
        reject(r, L1Settlement.Unauthorized.selector);
        registry.setProver(address(this), true);
        DevelopmentProofFixtures fixture = DevelopmentProofFixtures(registry.rangeVerifier());
        fixture.pin(committed(r.v), hex"aa");
        // An approved output still requires the exact on-chain checkpoint.
        reject(r, L1Settlement.InvalidRange.selector);
        vm.mockCall(
            address(registry.historyRegistry()),
            abi.encodeWithSignature("registered(bytes32)", PROFILE),
            abi.encode(true)
        );
        // The parent and the settlement identity are the contract's own, not submitted: proofs made for others
        // are covered by testRangeProofBindsProgramKeysAndRollupConfig.
        r.m.endHeight++;
        reject(r, L1Settlement.InvalidRange.selector);
        r.m.endHeight--;
        r.lengths[0] = 0;
        reject(r, L1Settlement.InvalidPublication.selector);
        r.lengths[0] = 1;
        vm.expectRevert(L1Settlement.InvalidRange.selector);
        accept(r, hex"ab");
        assertEq(registry.latestAcceptedHeight(), 0);
        vm.expectRevert(L1Settlement.InvalidRange.selector);
        registry.readAcceptedRecord(1);
        accept(r, hex"aa");
        (, bytes32 first) = registry.readAcceptedRecord(1);
        registry.setProver(address(123), true);
        vm.prank(address(123));
        vm.expectRevert(L1Settlement.InvalidRange.selector);
        accept(r, hex"aa");
        r = rangeFixture();
        DevelopmentProofFixtures(registry.rangeVerifier()).pin(committed(r.v), hex"aa");
        accept(r, hex"aa");
        (, bytes32 again) = registry.readAcceptedRecord(1);
        (, bytes32 second) = registry.readAcceptedRecord(2);
        assertEq(first, again);
        assertNotEq(first, second);
        MockProofVerifier verifier =
            new MockProofVerifier(abi.encode(NETWORK, address(registry), INSTANCE, PROFILE, PROFILE, first), hex"bb");
        L1AcceptedFinalityVerifier cache = new L1AcceptedFinalityVerifier(registry, verifier);
        vm.expectRevert(L1AcceptedFinalityVerifier.InvalidEvidence.selector);
        cache.authenticateAcceptedFinality(second, PROFILE, hex"bb");
        assertFalse(cache.isAcceptedFinalized(second));
        cache.authenticateAcceptedFinality(first, PROFILE, hex"bb");
        cache.authenticateAcceptedFinality(first, PROFILE, hex"bb");
        assertTrue(cache.isAcceptedFinalized(first));
    }

    /// @dev Register the one-blob batch at the height after `prev`, linked to `parentId`.
    function nextBatch(Range memory prev, bytes32 parentId) private returns (Range memory r) {
        uint64 h = prev.m.endHeight + 1;
        r.m = BatchManifest(
            NETWORK,
            PROFILE,
            PROFILE,
            1,
            h,
            h,
            parentId,
            keccak256(abi.encode(prev.m.lastBlockId, h)),
            keccak256(abi.encode(prev.m.replayCommitment)),
            32,
            prev.m.blobVersionedHashes
        );
        r.lengths = prev.lengths;
        r.v.batch = batchId(r.m);
        r.v.replay = r.m.replayCommitment;
        vm.blobhashes(r.m.blobVersionedHashes);
        vm.prank(publisher);
        registry.publishDA(r.v.batch, 0, 1, abi.encode(r.m));
    }

    /// @dev Inputs for settling `rs` in order.
    function batches(Range[] memory rs) private pure returns (BatchManifest[] memory ms, uint32[][] memory ls) {
        ms = new BatchManifest[](rs.length);
        ls = new uint32[][](rs.length);
        for (uint256 i; i < rs.length; ++i) {
            (ms[i], ls[i]) = (rs[i].m, rs[i].lengths);
        }
    }

    function rejectBatches(Range[] memory rs, SettlementPublicValues memory v, bytes memory proof, bytes4 reason)
        private
    {
        (BatchManifest[] memory ms, uint32[][] memory ls) = batches(rs);
        vm.expectRevert(reason);
        registry.acceptRange(GENESIS_PROOF_CONFIG, ms, ls, claim(v), proof);
    }

    function testMultiBatchRange() public {
        registry.setProver(address(this), true);
        vm.mockCall(
            address(registry.historyRegistry()),
            abi.encodeWithSignature("registered(bytes32)", PROFILE),
            abi.encode(true)
        );
        DevelopmentProofFixtures fixture = DevelopmentProofFixtures(registry.rangeVerifier());
        Range[] memory rs = new Range[](3);
        rs[0] = rangeFixture();
        rs[1] = nextBatch(rs[0], rs[0].m.lastBlockId);
        rs[2] = nextBatch(rs[1], rs[1].m.lastBlockId);

        // The public values fold the batches in order and end at the last batch.
        SettlementPublicValues memory v = rs[0].v;
        bytes32 first = v.batch;
        v.batch = chainDigest(BATCHES_TAG, chainDigest(BATCHES_TAG, first, rs[1].v.batch), rs[2].v.batch);
        v.replay = chainDigest(
            REPLAYS_TAG, chainDigest(REPLAYS_TAG, rs[0].m.replayCommitment, rs[1].v.replay), rs[2].v.replay
        );
        v.post.consensusHeight = 3;
        v.post.consensusBlockID = rs[2].m.lastBlockId;
        // A proof of only the first batch's values does not settle all three: the contract folds the batches it
        // is given.
        SettlementPublicValues memory firstOnly = abi.decode(abi.encode(v), (SettlementPublicValues));
        firstOnly.batch = first;
        fixture.pin(committed(firstOnly), hex"aa");
        rejectBatches(rs, v, hex"aa", L1Settlement.InvalidRange.selector);
        fixture.pin(committed(v), hex"aa");

        // Out of order, with a gap, or empty.
        Range[] memory bad = new Range[](3);
        (bad[0], bad[1], bad[2]) = (rs[0], rs[2], rs[1]);
        rejectBatches(bad, v, hex"aa", L1Settlement.InvalidRange.selector);
        bad = new Range[](2);
        (bad[0], bad[1]) = (rs[0], rs[2]);
        rejectBatches(bad, v, hex"aa", L1Settlement.InvalidRange.selector);
        rejectBatches(new Range[](0), v, hex"aa", L1Settlement.InvalidRange.selector);
        // Mismatched per-batch inputs.
        (BatchManifest[] memory ms, uint32[][] memory ls) = batches(rs);
        vm.expectRevert(L1Settlement.InvalidRange.selector);
        registry.acceptRange(GENESIS_PROOF_CONFIG, ms, new uint32[][](2), claim(v), hex"aa");
        vm.expectRevert(L1Settlement.InvalidRange.selector);
        registry.acceptRange(GENESIS_PROOF_CONFIG, ms, new uint32[][](4), claim(v), hex"aa");
        // A registered batch at the right height that does not extend the preceding batch's last block.
        bad = new Range[](3);
        (bad[0], bad[1], bad[2]) = (rs[0], nextBatch(rs[0], keccak256("fork")), rs[2]);
        rejectBatches(bad, v, hex"aa", L1Settlement.InvalidRange.selector);
        // A batch without publication coverage.
        rs[1].lengths = new uint32[](1);
        rejectBatches(rs, v, hex"aa", L1Settlement.InvalidPublication.selector);
        rs[1].lengths = rs[0].lengths;
        assertEq(registry.latestAcceptedHeight(), 0);

        AcceptedRecord memory record = AcceptedRecord(v.batch, PROFILE, v.post);
        vm.expectEmit(address(registry));
        emit L1Settlement.RangeAccepted(1, 3, acceptedID(NETWORK, INSTANCE, record), v.batch, v.parent, v.post);
        (ms, ls) = batches(rs);
        registry.acceptRange(GENESIS_PROOF_CONFIG, ms, ls, claim(v), hex"aa");
        assertEq(registry.latestAcceptedHeight(), 3);
        assertEq(abi.encode(registry.currentAnchor()), abi.encode(v.post));
        (AcceptedRecord memory stored, bytes32 id) = registry.readAcceptedRecord(3);
        assertEq(stored.batchID, v.batch);
        assertEq(id, acceptedID(NETWORK, INSTANCE, record));
        // Interior heights have no Accepted record.
        vm.expectRevert(L1Settlement.InvalidRange.selector);
        registry.readAcceptedRecord(1);

        // A single batch keeps its own ID and replay commitment.
        Range memory next = rangeFixture();
        fixture.pin(committed(next.v), hex"aa");
        accept(next, hex"aa");
        (stored,) = registry.readAcceptedRecord(4);
        assertEq(stored.batchID, batchId(next.m));
    }

    /// @dev `SettlementProofValues` encodes as the aggregation program's public values. The vector is pinned in the
    ///      program's own tests (OPSuccinct-zkm `settlement_public_values_abi`).
    function testProofValuesMatchAggregationProgram() public pure {
        SettlementPublicValues memory v;
        (v.network, v.instance, v.profile) = (bytes32(uint256(1)), bytes32(uint256(2)), bytes32(uint256(3)));
        (v.batch, v.replay, v.historyCheckpointID) = (bytes32(uint256(4)), bytes32(uint256(5)), bytes32(uint256(7)));
        v.parent = vectorAnchor(100, 17, 7);
        v.post = vectorAnchor(130, 33, 9);
        bytes memory values = committed(
            v,
            ProofConfig(keccak256("aggregation vkey"), bytes32(uint256(9)), bytes32(uint256(10)), bytes32(uint256(8)))
        );
        assertEq(values.length, 928);
        assertEq(keccak256(values), 0xb92bf63886c17f04912e5ff4a6c396c653d474786c88952c6b178efb67ae5aa1);
    }

    function vectorAnchor(uint64 height, uint256 base, uint64 count) private pure returns (StateAnchor memory a) {
        a.consensusHeight = height;
        a.consensusBlockID = bytes32(base);
        a.consensusStateRoot = bytes32(base + 1);
        a.executionHeight = height - 1;
        a.executionBlockHash = bytes32(base + 2);
        a.executionStateRoot = bytes32(base + 3);
        a.outbox = OutboxCheckpoint(true, bytes32(base + 4), bytes32(base + 5), count);
    }

    /// @dev acceptRange verifies a proof of the named configuration's aggregation program over that configuration's
    ///      rollup configuration and program key commitments; the prover names one but cannot supply its values.
    function testRangeProofBindsProgramKeysAndRollupConfig() public {
        registry.setProver(address(this), true);
        vm.mockCall(
            address(registry.historyRegistry()),
            abi.encodeWithSignature("registered(bytes32)", PROFILE),
            abi.encode(true)
        );
        DevelopmentProofFixtures fixture = DevelopmentProofFixtures(registry.rangeVerifier());
        Range memory r = rangeFixture();
        ProofConfig memory config = proofConfig();
        (bytes32 aggregation, bytes32 range, bytes32 da, bytes32 rollup) = registry.proofConfigs(GENESIS_PROOF_CONFIG);
        assertEq(aggregation, config.aggregationVkey);
        assertEq(range, config.rangeVkeyCommitment);
        assertEq(da, config.daVkeyCommitment);
        assertEq(rollup, config.rollupConfigHash);

        // Proofs that commit the bare public values, another DA or range program, or another rollup configuration.
        fixture.pin(abi.encode(r.v), hex"aa");
        reject(r, L1Settlement.InvalidRange.selector);
        SettlementProofValues memory c = SettlementProofValues(
            r.v.network,
            r.v.instance,
            r.v.profile,
            r.v.batch,
            r.v.replay,
            r.v.historyCheckpointID,
            config.rollupConfigHash,
            config.rangeVkeyCommitment,
            keccak256("other da vkey"),
            r.v.parent,
            r.v.post
        );
        fixture.pin(abi.encode(c), hex"aa");
        reject(r, L1Settlement.InvalidRange.selector);
        c.daVkeyCommitment = config.daVkeyCommitment;
        c.rangeVkeyCommitment = keccak256("other range vkey");
        fixture.pin(abi.encode(c), hex"aa");
        reject(r, L1Settlement.InvalidRange.selector);
        c.rangeVkeyCommitment = config.rangeVkeyCommitment;
        c.rollupConfigHash = keccak256("other rollup config");
        fixture.pin(abi.encode(c), hex"aa");
        reject(r, L1Settlement.InvalidRange.selector);

        // The settlement's own values, verified under the aggregation program key.
        c.rollupConfigHash = config.rollupConfigHash;
        assertEq(abi.encode(c), committed(r.v));
        assertEq(abi.encode(c), registry.proofPublicValues(GENESIS_PROOF_CONFIG, r.v.batch, claim(r.v)));

        // The contract fills in its own network, instance, profile and parent anchor: a proof made for others
        // commits other bytes, whatever the prover submits.
        (c.network, c.instance) = (r.v.instance, r.v.network);
        fixture.pin(abi.encode(c), hex"aa");
        reject(r, L1Settlement.InvalidRange.selector);
        (c.network, c.instance) = (r.v.network, r.v.instance);
        c.profile = keccak256("other profile");
        fixture.pin(abi.encode(c), hex"aa");
        reject(r, L1Settlement.InvalidRange.selector);
        c.profile = r.v.profile;
        // `c.parent` is the same memory as `r.v.parent`; the claim does not carry it.
        bytes32 root = c.parent.consensusStateRoot;
        c.parent.consensusStateRoot = keccak256("other parent");
        fixture.pin(abi.encode(c), hex"aa");
        reject(r, L1Settlement.InvalidRange.selector);
        c.parent.consensusStateRoot = root;
        fixture.pin(abi.encode(c), hex"aa");
        vm.expectCall(
            address(fixture), abi.encodeCall(IZKMVerifier.verifyProof, (config.aggregationVkey, abi.encode(c), hex"aa"))
        );
        accept(r, hex"aa");
        assertEq(registry.latestAcceptedHeight(), 1);
    }

    address private proxyAdmin;
    address private settlementCode;

    function slotAddress(bytes32 slot) private view returns (address) {
        return address(uint160(uint256(vm.load(address(registry), slot))));
    }

    /// @dev Call the settlement on the protected upgrade path: the upgrade owner has the proxy admin upgrade to
    ///      the implementation already in place, with the call as data.
    function onUpgradePath(bytes memory data) private {
        ProxyAdmin(proxyAdmin).upgradeAndCall(ITransparentUpgradeableProxy(address(registry)), settlementCode, data);
    }

    /// @dev Only the protected upgrade path approves and retires named configurations; the Owner cannot. A proof
    ///      is accepted only under an approved one that is not retired, and verified against the values and
    ///      aggregation key of the one the prover names.
    function testUpgradePathManagesNamedProofConfigs() public {
        registry.setProver(address(this), true);
        vm.mockCall(
            address(registry.historyRegistry()),
            abi.encodeWithSignature("registered(bytes32)", PROFILE),
            abi.encode(true)
        );
        DevelopmentProofFixtures fixture = DevelopmentProofFixtures(registry.rangeVerifier());
        bytes32 name = keccak256("v2");
        ProofConfig memory next = ProofConfig(
            keccak256("aggregation vkey 2"), keccak256("range vkey 2"), keccak256("da vkey 2"), keccak256("rollup 2")
        );
        uint64 retiresAt = uint64(block.timestamp + 7 days);
        // ERC-1967 admin and implementation slots of the proxy.
        proxyAdmin = slotAddress(ERC1967Utils.ADMIN_SLOT);
        settlementCode = slotAddress(ERC1967Utils.IMPLEMENTATION_SLOT);
        bytes32 settlementCodeHash = settlementCode.codehash;

        // Not the Owner, which this test is, nor anyone else: only the proxy admin, and it only by an upgrade call.
        assertEq(registry.owner(), address(this));
        vm.expectRevert(L1Settlement.Unauthorized.selector);
        registry.approveProofConfig(name, next, retiresAt);
        vm.expectRevert(L1Settlement.Unauthorized.selector);
        registry.retireProofConfig(GENESIS_PROOF_CONFIG, retiresAt);
        vm.prank(address(0xbad));
        vm.expectRevert(L1Settlement.Unauthorized.selector);
        registry.approveProofConfig(name, next, retiresAt);
        // The upgrade owner is the owner of the proxy admin, not of the settlement.
        bytes memory approve = abi.encodeCall(L1Settlement.approveProofConfig, (name, next, retiresAt));
        vm.prank(address(0xbad));
        vm.expectRevert();
        ProxyAdmin(proxyAdmin).upgradeAndCall(ITransparentUpgradeableProxy(address(registry)), settlementCode, approve);

        // The name nonzero and never approved; every value nonzero; a retirement time for the replaced one.
        vm.expectRevert(L1Settlement.InvalidProofConfig.selector);
        onUpgradePath(abi.encodeCall(L1Settlement.approveProofConfig, (0, next, retiresAt)));
        vm.expectRevert(L1Settlement.InvalidProofConfig.selector);
        onUpgradePath(abi.encodeCall(L1Settlement.approveProofConfig, (GENESIS_PROOF_CONFIG, next, retiresAt)));
        vm.expectRevert(L1Settlement.InvalidProofConfig.selector);
        onUpgradePath(abi.encodeCall(L1Settlement.approveProofConfig, (name, next, 0)));
        for (uint256 i; i < 4; ++i) {
            ProofConfig memory config = proofConfig();
            if (i == 0) config.aggregationVkey = 0;
            if (i == 1) config.rangeVkeyCommitment = 0;
            if (i == 2) config.daVkeyCommitment = 0;
            if (i == 3) config.rollupConfigHash = 0;
            vm.expectRevert(L1Settlement.InvalidProofConfig.selector);
            onUpgradePath(abi.encodeCall(L1Settlement.approveProofConfig, (name, config, retiresAt)));
        }
        // Only the current or the previous configuration is retired, at a nonzero time.
        vm.expectRevert(L1Settlement.InvalidProofConfig.selector);
        onUpgradePath(abi.encodeCall(L1Settlement.retireProofConfig, (name, retiresAt)));
        vm.expectRevert(L1Settlement.InvalidProofConfig.selector);
        onUpgradePath(abi.encodeCall(L1Settlement.retireProofConfig, (0, retiresAt)));
        vm.expectRevert(L1Settlement.InvalidProofConfig.selector);
        onUpgradePath(abi.encodeCall(L1Settlement.retireProofConfig, (GENESIS_PROOF_CONFIG, 0)));

        // A name never approved has no public values and settles nothing.
        assertEq(registry.currentProofConfig(), GENESIS_PROOF_CONFIG);
        assertEq(registry.previousProofConfig(), 0);
        Range memory r = rangeFixture();
        (BatchManifest[] memory ms, uint32[][] memory ls) = single(r.m, r.lengths);
        vm.expectRevert(L1Settlement.InvalidRange.selector);
        registry.proofPublicValues(name, r.v.batch, claim(r.v));
        vm.expectRevert(L1Settlement.InvalidRange.selector);
        registry.acceptRange(name, ms, ls, claim(r.v), hex"aa");

        // Approving the new one gives the one it replaces its retirement time, with the implementation unchanged.
        vm.expectEmit(address(registry));
        emit L1Settlement.ProofConfigRetired(GENESIS_PROOF_CONFIG, retiresAt);
        vm.expectEmit(address(registry));
        emit L1Settlement.ProofConfigApproved(name, next);
        onUpgradePath(approve);
        assertEq(registry.currentProofConfig(), name);
        assertEq(registry.previousProofConfig(), GENESIS_PROOF_CONFIG);
        assertEq(registry.proofConfigRetiresAt(GENESIS_PROOF_CONFIG), retiresAt);
        assertEq(registry.proofConfigRetiresAt(name), 0);
        (bytes32 aggregation, bytes32 range, bytes32 da, bytes32 rollup) = registry.proofConfigs(name);
        assertEq(aggregation, next.aggregationVkey);
        assertEq(range, next.rangeVkeyCommitment);
        assertEq(da, next.daVkeyCommitment);
        assertEq(rollup, next.rollupConfigHash);

        // A proof made under one configuration is not one under the other name.
        fixture.pin(committed(r.v), hex"aa");
        vm.expectRevert(L1Settlement.InvalidRange.selector);
        registry.acceptRange(name, ms, ls, claim(r.v), hex"aa");

        // Until its retirement time the old configuration still settles, under its own aggregation key.
        uint256 snapshot = vm.snapshotState();
        vm.warp(retiresAt - 1);
        vm.expectCall(
            address(fixture),
            abi.encodeCall(IZKMVerifier.verifyProof, (proofConfig().aggregationVkey, committed(r.v), hex"aa"))
        );
        registry.acceptRange(GENESIS_PROOF_CONFIG, ms, ls, claim(r.v), hex"aa");
        assertEq(registry.latestAcceptedHeight(), 1);
        vm.revertToState(snapshot);

        // At most two are accepted: a third approval retires the oldest at once, whatever its time was.
        snapshot = vm.snapshotState();
        bytes32 third = keccak256("v3");
        uint64 later = retiresAt + 30 days;
        vm.expectEmit(address(registry));
        emit L1Settlement.ProofConfigRetired(GENESIS_PROOF_CONFIG, uint64(block.timestamp));
        onUpgradePath(abi.encodeCall(L1Settlement.approveProofConfig, (third, next, later)));
        assertEq(registry.currentProofConfig(), third);
        assertEq(registry.previousProofConfig(), name);
        assertEq(registry.proofConfigRetiresAt(name), later);
        (aggregation,,,) = registry.proofConfigs(GENESIS_PROOF_CONFIG);
        assertEq(aggregation, 0);
        vm.expectRevert(L1Settlement.InvalidRange.selector);
        registry.acceptRange(GENESIS_PROOF_CONFIG, ms, ls, claim(r.v), hex"aa");
        // It cannot be brought back.
        vm.expectRevert(L1Settlement.InvalidProofConfig.selector);
        onUpgradePath(abi.encodeCall(L1Settlement.retireProofConfig, (GENESIS_PROOF_CONFIG, later)));
        vm.revertToState(snapshot);

        // From its retirement time on it reads as all zero and settles nothing, and its name cannot be approved
        // again.
        vm.warp(retiresAt);
        (aggregation,,,) = registry.proofConfigs(GENESIS_PROOF_CONFIG);
        assertEq(aggregation, 0);
        vm.expectRevert(L1Settlement.InvalidRange.selector);
        registry.proofPublicValues(GENESIS_PROOF_CONFIG, r.v.batch, claim(r.v));
        vm.expectRevert(L1Settlement.InvalidRange.selector);
        registry.acceptRange(GENESIS_PROOF_CONFIG, ms, ls, claim(r.v), hex"aa");
        vm.expectRevert(L1Settlement.InvalidProofConfig.selector);
        onUpgradePath(abi.encodeCall(L1Settlement.approveProofConfig, (GENESIS_PROOF_CONFIG, next, retiresAt)));

        // The current one has no retirement time. A time that has passed withdraws it at once.
        vm.warp(block.timestamp + 3650 days);
        fixture.pin(registry.proofPublicValues(name, r.v.batch, claim(r.v)), hex"bb");
        snapshot = vm.snapshotState();
        onUpgradePath(abi.encodeCall(L1Settlement.retireProofConfig, (name, 1)));
        vm.expectRevert(L1Settlement.InvalidRange.selector);
        registry.acceptRange(name, ms, ls, claim(r.v), hex"bb");
        vm.revertToState(snapshot);

        // It is verified under its own aggregation key.
        vm.expectCall(
            address(fixture),
            abi.encodeCall(
                IZKMVerifier.verifyProof,
                (next.aggregationVkey, registry.proofPublicValues(name, r.v.batch, claim(r.v)), hex"bb")
            )
        );
        registry.acceptRange(name, ms, ls, claim(r.v), hex"bb");
        assertEq(registry.latestAcceptedHeight(), 1);
        // None of this changed the implementation.
        assertEq(slotAddress(ERC1967Utils.IMPLEMENTATION_SLOT), settlementCode);
        assertEq(settlementCode.codehash, settlementCodeHash);
    }

    function testInitializeRejectsIncompleteProofConfig() public {
        L1Settlement implementation = new L1Settlement(registry.historyRegistry(), registry.rangeVerifier(), 0, 0, 0);
        L1Settlement.SourceProfileRange[] memory profiles = new L1Settlement.SourceProfileRange[](1);
        profiles[0] = L1Settlement.SourceProfileRange(1, PROFILE);
        L1Settlement.GenesisAnchor memory g = L1Settlement.GenesisAnchor(NETWORK, PROFILE, INSTANCE, PROFILE);
        ProofConfig memory config = proofConfig();
        config.daVkeyCommitment = 0;
        vm.expectRevert(L1Settlement.InvalidProofConfig.selector);
        new TransparentUpgradeableProxy(
            address(implementation),
            address(this),
            abi.encodeCall(L1Settlement.initialize, (address(this), NETWORK, INSTANCE, PROFILE, profiles, g, config))
        );
    }

    /// @dev Also pinned in OPSuccinct-zkm `rollup_config_hash_vectors`; the hashes are of `cast abi-encode` of the
    ///      same words.
    function testRollupConfigHashVectors() public pure {
        RollupConfig memory c = RollupConfig({
            instance: bytes32(uint256(0x1111111111111111111111111111111111111111111111111111111111111111)),
            chainId: 1088,
            executionProfile: bytes32(uint256(0x2222222222222222222222222222222222222222222222222222222222222222)),
            hubUpgrades: [uint64(5), 9],
            executionGenesis: 7,
            hasOutbox: true,
            outboxInitial: bytes32(uint256(0x3333333333333333333333333333333333333333333333333333333333333333)),
            hasSuccessor: true,
            successorActivationE: 20,
            successorDomain: bytes32(uint256(0x4444444444444444444444444444444444444444444444444444444444444444)),
            authority: '{"genesis":"0x01"}'
        });
        bytes32 full = 0x82cbb024060de548f0379ddb1aca91812f7aa0e4ff367dd8228fe8c37511a850;
        assertEq(rollupConfigHash(c), full);

        // No successor: its flag, height and domain hash as zero, whatever the fields hold.
        c.hasSuccessor = false;
        bytes32 noSuccessor = 0x3e818dcc7c536ac0c68ecf30b625cc49c3ca2863b459e06694fee8f4aa0d3364;
        assertEq(rollupConfigHash(c), noSuccessor);
        (c.successorActivationE, c.successorDomain) = (0, 0);
        assertEq(rollupConfigHash(c), noSuccessor);

        // No Outbox and no Hub upgrade.
        c.hubUpgrades = [uint64(0), 0];
        c.hasOutbox = false;
        bytes32 bare = 0xc59f54fcad0df2fe1e86f38f20fc80ae731f93dd7db76238fab1fc53cc07eb52;
        assertEq(rollupConfigHash(c), bare);
        c.hasSuccessor = true;
        assertEq(rollupConfigHash(c), bare);

        // The authority is bound by its exact text.
        c.authority = '{"genesis":"0x01"} ';
        assertNotEq(rollupConfigHash(c), bare);
    }

    function testChainDigestVector() public pure {
        (bytes32 a, bytes32 b) = (keccak256("a"), keccak256("b"));
        // Also pinned in crates/da-blob/src/settlement.rs.
        assertEq(chainDigest(BATCHES_TAG, a, b), 0xb3fcca22893900f3105818da6f3f3bd5d9870650ab79b6370735ea50116663d1);
        assertEq(chainDigest(REPLAYS_TAG, a, b), 0x56ffcc711787e70fa38f1f9209aeda3b140a085b24ffecfd7fc8e4ab1adabc41);
    }
}
