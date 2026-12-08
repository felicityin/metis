// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {Ownable2StepUpgradeable} from "@openzeppelin/contracts-upgradeable/access/Ownable2StepUpgradeable.sol";
import {ERC1967Utils} from "@openzeppelin/contracts/proxy/ERC1967/ERC1967Utils.sol";
import {BatchManifest, batchId, publicationId} from "./BatchManifest.sol";

import {HistoryRegistry} from "./HistoryRegistry.sol";
import {IZKMVerifier} from "@zkm-contracts/IZKMVerifier.sol";
import {
    AcceptedRecord,
    ProofConfig,
    StateAnchor,
    SettlementProofValues,
    SettlementClaim,
    acceptedID,
    chainDigest,
    isValidProofConfig,
    BATCHES_TAG,
    GENESIS_PROOF_CONFIG
} from "./SettlementRange.sol";

/// @notice Official publication and settlement registry for the development settlement profile.
contract L1Settlement is Ownable2StepUpgradeable {
    uint256 internal constant BLOB_CAPACITY = 4096 * 31;
    uint256 internal constant MAX_BATCH_BYTES = 16 << 20;
    uint32 internal constant CODEC_VERSION = 1;

    /// @dev Consensus and execution commitments for the fresh-genesis profile at H=0 and E=0 with no Outbox.
    struct GenesisAnchor {
        bytes32 consensusBlockID;
        bytes32 consensusStateRoot;
        bytes32 executionBlockHash;
        bytes32 executionStateRoot;
    }

    /// @notice Commitments used until the first range is accepted.
    GenesisAnchor public genesisAnchor;
    /// @notice Consensus height of the latest accepted range endpoint. Zero denotes genesis.
    uint64 public latestAcceptedHeight;
    /// @notice Metis network instance committed to by accepted batches.
    bytes32 public network;
    /// @notice Instance identifier used to scope publications and Accepted records.
    bytes32 public settlementInstance;
    /// @notice Profile governing the settlement statement.
    bytes32 public settlementProfile;

    struct SourceProfileRange {
        uint64 start;
        bytes32 profile;
    }
    /// @notice Genesis-approved source profile schedule, ordered by first consensus height.
    SourceProfileRange[] public sourceProfiles;
    /// @notice Whether an address may register and publish DA blobs.
    mapping(address => bool) public authorizedDAPublishers;
    /// @notice Number of manifest blobs for a registered batch. Zero denotes an unregistered batch.
    mapping(bytes32 => uint32) public batchBlobCount;
    /// @notice Whether the publication identifier was registered from an actual blob transaction.
    mapping(bytes32 => bool) public publications;

    /// @notice Emitted when the owner sets an address's DA publication permission.
    /// @param publisher Address whose DA permission was set.
    /// @param authorized Whether it can publish DA.
    event DAPublisherUpdated(address indexed publisher, bool authorized);
    /// @notice Emitted on initial registration with the canonical ABI-encoded manifest.
    /// @param batchID Identifier of the registered manifest.
    /// @param manifest Canonical ABI-encoded batch descriptor.
    event BatchRegistered(bytes32 indexed batchID, bytes manifest);
    /// @notice Records the blob versioned hashes from an authorized transaction at a declared batch offset.
    /// @param batchID Batch carrying the declared slice.
    /// @param publicationID Identifier committing to the instance, batch, offset and hashes.
    /// @param blobOffset First position of this slice in the batch.
    /// @param versionedHashes Blob hashes in transaction order.
    event DAPublished(
        bytes32 indexed batchID, bytes32 indexed publicationID, uint32 blobOffset, bytes32[] versionedHashes
    );

    /// @notice The manifest is noncanonical or fails the configured batch constraints.
    error InvalidManifest();
    /// @notice Invalid publisher configuration, blob slice or publication coverage.
    error InvalidPublication();
    /// @notice The caller lacks the required publication or proving permission, or a prover address is zero.
    error Unauthorized();

    /// @notice Whether an address may submit a range for acceptance.
    mapping(address => bool) public authorizedProvers;
    mapping(uint64 => AcceptedRecord) private acceptedRecords;

    /// @dev An approved proof configuration and, once it is being replaced, when it stops.
    struct ApprovedProofConfig {
        ProofConfig config;
        /// @dev L1 timestamp from which submissions under it are rejected. Zero while it has no retirement time.
        uint64 retiresAt;
    }

    /// @dev Proof configurations by name. Approving one selects which aggregation, range and DA programs can
    ///      authorize a settlement, so only the protected upgrade path writes here (`onlyUpgradeAuthority`): the
    ///      Owner cannot add, change or retire one. They are kept in storage, not in the implementation, because
    ///      Ziren is upgraded more often than the settlement changes and every upgrade gives the programs new
    ///      keys: approving one must not change the implementation's address or code. At most two are accepted at
    ///      a time: the current one, and the one it replaced until its retirement time.
    /// @dev The rollup configuration hash of each must carry this contract's Outbox schedule (`outboxDomain`,
    ///      `successorOutboxDomain`, `outboxActivationE`): the proof, not `acceptRange`, checks the Outbox identity
    ///      against it. See `ProofConfig.rollupConfigHash` for the preimage.
    mapping(bytes32 => ApprovedProofConfig) private _proofConfigs;
    /// @notice Name of the proof configuration approved last. It has no retirement time unless it is withdrawn.
    bytes32 public currentProofConfig;
    /// @notice Name of the proof configuration the current one replaced, or zero.
    bytes32 public previousProofConfig;
    /// @notice Registry of Ethereum finality checkpoints accepted for range proofs.
    HistoryRegistry public immutable historyRegistry;
    /// @notice Ziren verifier of the range proof.
    address public immutable rangeVerifier;
    /// @notice Initial outbox identity used for present checkpoints. Zero disables present checkpoints.
    bytes32 public immutable outboxDomain;
    /// @notice Successor outbox identity, or zero when no transition is scheduled.
    bytes32 public immutable successorOutboxDomain;
    /// @notice Execution height at which the successor domain takes effect, or zero when unset.
    uint64 public immutable outboxActivationE;

    /// @notice Return the outbox identity selected at a given execution height.
    /// @param executionHeight Metis execution height E.
    /// @return Initial or successor outbox identity at that height.
    function outboxDomainAt(uint64 executionHeight) public view returns (bytes32) {
        return outboxActivationE != 0 && executionHeight >= outboxActivationE ? successorOutboxDomain : outboxDomain;
    }

    /// @notice Emitted when the owner sets an address's proof submission permission.
    /// @param prover Address whose range submission permission was set.
    /// @param authorized Whether it can submit a range.
    event ProverUpdated(address indexed prover, bool authorized);
    /// @notice Records the accepted interval, its batch commitment and Accepted ID, and both endpoint anchors.
    /// @param start First consensus height in the range.
    /// @param end Last consensus height in the range.
    /// @param accepted Identifier of the new Accepted record.
    /// @param batch The single registered batch ID, or the `chainDigest` of the batch IDs.
    /// @param parent Anchor immediately before the range.
    /// @param post Anchor at the accepted endpoint.
    event RangeAccepted(
        uint64 start, uint64 end, bytes32 indexed accepted, bytes32 indexed batch, StateAnchor parent, StateAnchor post
    );
    /// @notice The range, anchor, proof inputs or verifier configuration fail settlement validation.
    error InvalidRange();
    /// @notice Emitted when a proof configuration is approved.
    /// @param configName Name of the configuration.
    /// @param config Program keys and rollup configuration hash approved under the name.
    event ProofConfigApproved(bytes32 indexed configName, ProofConfig config);
    /// @notice Emitted when a proof configuration gets a retirement time.
    /// @param configName Name of the configuration.
    /// @param retiresAt L1 timestamp from which submissions under it are rejected.
    event ProofConfigRetired(bytes32 indexed configName, uint64 retiresAt);
    /// @notice The configuration name is zero or taken, a configuration value is zero, the retirement time is
    ///         zero, or the configuration to retire is neither the current nor the previous one.
    error InvalidProofConfig();

    /// @notice Set the implementation's proof dependencies and execution Outbox identity schedule.
    /// @param history Ethereum history registry.
    /// @param verifier Ziren verifier of the range proof.
    /// @param outboxDomain_ Initial Outbox identity or zero.
    /// @param successor_ Scheduled successor identity or zero.
    /// @param activationE_ Successor activation execution height or zero.
    constructor(
        HistoryRegistry history,
        address verifier,
        bytes32 outboxDomain_,
        bytes32 successor_,
        uint64 activationE_
    ) {
        if (address(history).code.length == 0 || verifier.code.length == 0) {
            revert InvalidRange();
        }
        if (
            (successor_ == 0) != (activationE_ == 0)
                || (successor_ != 0 && (outboxDomain_ == 0 || successor_ == outboxDomain_))
        ) revert InvalidRange();
        outboxDomain = outboxDomain_;
        successorOutboxDomain = successor_;
        outboxActivationE = activationE_;
        historyRegistry = history;
        rangeVerifier = verifier;
        _disableInitializers();
    }

    /// @notice Initialize the settlement proxy with its owner, protocol identities and genesis commitments.
    /// @param owner_ Initial business owner.
    /// @param network_ Metis network instance ID.
    /// @param instance_ Settlement instance ID.
    /// @param settlementProfile_ Settlement proof profile ID.
    /// @param profiles Ordered source profile activation heights, starting at H1.
    /// @param anchor Genesis consensus and execution commitments.
    /// @param genesisProofConfig Proof configuration approved under `GENESIS_PROOF_CONFIG`.
    // A malformed entry invalidates the entire profile, manifest or publication range.
    // forge-lint: disable-next-item(require-revert-in-loop)
    function initialize(
        address owner_,
        bytes32 network_,
        bytes32 instance_,
        bytes32 settlementProfile_,
        SourceProfileRange[] calldata profiles,
        GenesisAnchor calldata anchor,
        ProofConfig calldata genesisProofConfig
    ) external initializer {
        if (
            network_ == 0 || instance_ == 0 || settlementProfile_ == 0 || profiles.length == 0 || profiles[0].start != 1
        ) revert InvalidManifest();
        if (
            anchor.consensusBlockID == 0 || anchor.consensusStateRoot == 0 || anchor.executionBlockHash == 0
                || anchor.executionStateRoot == 0
        ) revert InvalidManifest();
        genesisAnchor = anchor;
        __Ownable_init(owner_);
        _approveProofConfig(GENESIS_PROOF_CONFIG, genesisProofConfig, 0);
        network = network_;
        settlementInstance = instance_;
        settlementProfile = settlementProfile_;
        for (uint256 i; i < profiles.length; ++i) {
            if (profiles[i].profile == 0 || (i > 0 && profiles[i].start <= profiles[i - 1].start)) {
                revert InvalidManifest();
            }
            sourceProfiles.push(profiles[i]);
        }
    }

    function matchesSourceRange(BatchManifest memory m) private view returns (bool) {
        for (uint256 i = sourceProfiles.length; i > 0; --i) {
            SourceProfileRange storage r = sourceProfiles[i - 1];
            if (m.endHeight >= r.start) return m.startHeight >= r.start && m.sourceProtocolProfileId == r.profile;
        }
        return false;
    }

    /// @notice Always reverts. Transfer ownership through the two-step process.
    function renounceOwnership() public pure override {
        revert OwnableInvalidOwner(address(0));
    }

    /// @notice As owner, grant or revoke DA publication authority.
    /// @param publisher Nonzero publisher address.
    /// @param authorized Whether publication is permitted.
    function setDAPublisher(address publisher, bool authorized) external onlyOwner {
        if (publisher == address(0)) revert InvalidPublication();
        // The update emits the address and its resulting authorization below.
        // forge-lint: disable-next-line(missing-events-access-control)
        authorizedDAPublishers[publisher] = authorized;
        emit DAPublisherUpdated(publisher, authorized);
    }

    /// @notice As an authorized publisher, record this blob slice and register the batch on first publication.
    /// @dev The transaction must carry exactly count blobs. Their hashes are matched to the manifest during range
    ///      acceptance.
    /// @param id Batch identifier.
    /// @param offset Starting blob position within the batch.
    /// @param count Number of blobs in this transaction.
    /// @param manifest Canonical ABI encoding required at first publication and optional thereafter.
    // A malformed entry invalidates the entire profile, manifest or publication range.
    // The encoded-length bound limits the manifest to 133 blobs.
    // forge-lint: disable-next-item(require-revert-in-loop, unsafe-typecast)
    function publishDA(bytes32 id, uint32 offset, uint32 count, bytes calldata manifest) external {
        if (!authorizedDAPublishers[msg.sender]) revert Unauthorized();
        uint32 total = batchBlobCount[id];
        if (total == 0 || manifest.length != 0) {
            if (manifest.length == 0) revert InvalidManifest();
            BatchManifest memory m = abi.decode(manifest, (BatchManifest));
            if (batchId(m) != id || keccak256(manifest) != keccak256(abi.encode(m))) revert InvalidManifest();
            if (total == 0) {
                if (
                    m.networkInstanceId != network || m.settlementProfileId != settlementProfile
                        || !matchesSourceRange(m) || m.daCodecVersion != CODEC_VERSION || m.startHeight == 0
                        || m.endHeight < m.startHeight || m.encodedLength == 0 || m.encodedLength > MAX_BATCH_BYTES
                        || m.blobVersionedHashes.length != 1 + (uint256(m.encodedLength) - 1) / BLOB_CAPACITY
                ) revert InvalidManifest();
                for (uint256 i; i < m.blobVersionedHashes.length; ++i) {
                    if (m.blobVersionedHashes[i][0] != 0x01) revert InvalidManifest();
                }
                total = uint32(m.blobVersionedHashes.length);
                batchBlobCount[id] = total;
                emit BatchRegistered(id, manifest);
            }
        }
        if (count == 0 || uint256(offset) + count > total || blobhash(count) != 0) revert InvalidPublication();
        bytes32[] memory hashes = new bytes32[](count);
        for (uint256 i; i < count; ++i) {
            hashes[i] = blobhash(i);
            if (hashes[i] == 0) revert InvalidPublication();
        }
        bytes32 publication = publicationId(settlementInstance, id, offset, hashes);
        publications[publication] = true;
        emit DAPublished(id, publication, offset, hashes);
    }

    /// @dev The protected upgrade path: the proxy admin, which reaches the implementation only through
    ///      `upgradeToAndCall`. The upgrade owner calls `ProxyAdmin.upgradeAndCall` with the current implementation
    ///      and the call as data.
    modifier onlyUpgradeAuthority() {
        _onlyUpgradeAuthority();
        _;
    }

    function _onlyUpgradeAuthority() private view {
        if (msg.sender != ERC1967Utils.getAdmin()) revert Unauthorized();
    }

    /// @notice On the upgrade path, approve a proof configuration under a new name, for example for a new program
    ///         version. It becomes the current one.
    /// @dev The configuration it replaces stays accepted until `previousRetiresAt`, for proofs in flight. The one
    ///      before that, if it is still accepted, is retired at once, so at most two are accepted at a time. A
    ///      name cannot be approved twice, also not after its retirement.
    /// @param configName Nonzero name that was never approved.
    /// @param config Program keys and rollup configuration hash, all nonzero.
    /// @param previousRetiresAt Nonzero L1 timestamp from which submissions under the replaced configuration are
    ///        rejected. A time that has passed retires it at once.
    function approveProofConfig(bytes32 configName, ProofConfig calldata config, uint64 previousRetiresAt)
        external
        onlyUpgradeAuthority
    {
        if (previousRetiresAt == 0) revert InvalidProofConfig();
        _approveProofConfig(configName, config, previousRetiresAt);
    }

    /// @notice On the upgrade path, set the time from which proofs under the current or the previous configuration
    ///         are rejected.
    /// @dev A time that has passed withdraws it at once, for example for a faulty program. The time can be set
    ///      again, earlier or later. An older configuration stays retired.
    /// @param configName Name of the current or the previous configuration.
    /// @param retiresAt Nonzero L1 timestamp from which submissions under it are rejected.
    function retireProofConfig(bytes32 configName, uint64 retiresAt) external onlyUpgradeAuthority {
        if (configName == 0 || (configName != currentProofConfig && configName != previousProofConfig)) {
            revert InvalidProofConfig();
        }
        _retireProofConfig(configName, retiresAt);
    }

    function _retireProofConfig(bytes32 configName, uint64 retiresAt) private {
        if (retiresAt == 0) revert InvalidProofConfig();
        _proofConfigs[configName].retiresAt = retiresAt;
        emit ProofConfigRetired(configName, retiresAt);
    }

    function _approveProofConfig(bytes32 configName, ProofConfig calldata config, uint64 previousRetiresAt) private {
        if (configName == 0 || isValidProofConfig(_proofConfigs[configName].config) || !isValidProofConfig(config)) {
            revert InvalidProofConfig();
        }
        bytes32 replaced = currentProofConfig;
        if (replaced != 0) {
            bytes32 older = previousProofConfig;
            uint64 olderRetiresAt = _proofConfigs[older].retiresAt;
            // Still accepted: the replaced one would be the third.
            if (older != 0 && block.timestamp < olderRetiresAt) _retireProofConfig(older, uint64(block.timestamp));
            _retireProofConfig(replaced, previousRetiresAt);
            previousProofConfig = replaced;
        }
        _proofConfigs[configName].config = config;
        currentProofConfig = configName;
        emit ProofConfigApproved(configName, config);
    }

    /// @notice The proof configuration accepted under a name now.
    /// @dev All zero for a name that was never approved, and for a configuration from its retirement time on.
    /// @param configName Name of the configuration.
    /// @return aggregationVkey Ziren key of the aggregation program.
    /// @return rangeVkeyCommitment Commitment to the range program key.
    /// @return daVkeyCommitment Commitment to the DA program key.
    /// @return rollupConfigHash Hash of the network configuration the range program replays under.
    function proofConfigs(bytes32 configName)
        external
        view
        returns (
            bytes32 aggregationVkey,
            bytes32 rangeVkeyCommitment,
            bytes32 daVkeyCommitment,
            bytes32 rollupConfigHash
        )
    {
        ProofConfig memory c = _proofConfig(configName);
        return (c.aggregationVkey, c.rangeVkeyCommitment, c.daVkeyCommitment, c.rollupConfigHash);
    }

    /// @notice L1 timestamp from which submissions under a configuration are rejected.
    /// @param configName Name of the configuration.
    /// @return Zero if it has no retirement time or was never approved.
    function proofConfigRetiresAt(bytes32 configName) external view returns (uint64) {
        return _proofConfigs[configName].retiresAt;
    }

    function _proofConfig(bytes32 configName) private view returns (ProofConfig memory c) {
        ApprovedProofConfig storage approved = _proofConfigs[configName];
        if (approved.retiresAt == 0 || block.timestamp < approved.retiresAt) c = approved.config;
    }

    /// @notice As owner, grant or revoke range submission authority.
    /// @param prover Nonzero prover address.
    /// @param authorized Whether range submission is permitted.
    function setProver(address prover, bool authorized) external onlyOwner {
        if (prover == address(0)) revert Unauthorized();
        // The update emits the address and its resulting authorization below.
        // forge-lint: disable-next-line(missing-events-access-control)
        authorizedProvers[prover] = authorized;
        emit ProverUpdated(prover, authorized);
    }

    /// @notice Read an existing Accepted record at its nonzero range endpoint.
    /// @param height Consensus height of the accepted endpoint.
    /// @return record Stored batch, profile and post-state anchor.
    /// @return id Network- and instance-bound Accepted identifier.
    function readAcceptedRecord(uint64 height) external view returns (AcceptedRecord memory record, bytes32 id) {
        record = acceptedRecords[height];
        if (height == 0 || record.postAnchor.consensusHeight != height) revert InvalidRange();
        id = acceptedID(network, settlementInstance, record);
    }

    /// @notice Read the latest accepted state anchor, or the configured genesis anchor before acceptance.
    /// @return anchor Current consensus, execution and Outbox commitments.
    function currentAnchor() public view returns (StateAnchor memory anchor) {
        if (latestAcceptedHeight != 0) return acceptedRecords[latestAcceptedHeight].postAnchor;
        GenesisAnchor storage g = genesisAnchor;
        anchor.consensusBlockID = g.consensusBlockID;
        anchor.consensusStateRoot = g.consensusStateRoot;
        anchor.executionBlockHash = g.executionBlockHash;
        anchor.executionStateRoot = g.executionStateRoot;
    }

    /// @notice As an authorized prover, extend the accepted chain by one or more verified contiguous batches.
    /// @dev The prover supplies only what this contract cannot know: the claim. The contract builds the rest of
    ///      the proof's public values from its own state (`proofPublicValues`): its network, instance and profile,
    ///      its current anchor as the parent, and the commitment to the submitted batches. A proof made for another
    ///      settlement, parent or set of batches commits other bytes and is rejected, so none of these is compared
    ///      to a submitted value. The contract checks what only L1 knows: the prover's permission, that every
    ///      batch is registered and exactly covered by publications, and that the history checkpoint is
    ///      registered. The proof checks that the batches are contiguous from the parent anchor to the post-anchor
    ///      under one source profile, that the execution height and Outbox move forward consistently, and the blob
    ///      contents against the versioned hashes each BatchID commits to.
    /// @param configName Name of the proof configuration the proof was made under.
    /// @param manifests Descriptors of the registered batches in height order.
    /// @param publicationLengths Per batch, ordered lengths of the registered publications covering its blobs.
    /// @param claim Replay commitment, history checkpoint and proposed post-anchor.
    /// @param proof Ziren proof of the configuration's aggregation program over `proofPublicValues`.
    function acceptRange(
        bytes32 configName,
        BatchManifest[] calldata manifests,
        uint32[][] calldata publicationLengths,
        SettlementClaim calldata claim,
        bytes calldata proof
    ) external {
        if (!authorizedProvers[msg.sender]) revert Unauthorized();
        if (manifests.length == 0 || publicationLengths.length != manifests.length) revert InvalidRange();
        bytes32 batch = verifyBatches(manifests, publicationLengths);
        if (!historyRegistry.registered(claim.historyCheckpointID)) revert InvalidRange();
        StateAnchor memory parent = currentAnchor();
        try IZKMVerifier(rangeVerifier)
            .verifyProof(
                _proofConfig(configName).aggregationVkey, _proofPublicValues(configName, batch, parent, claim), proof
            ) {}
        catch {
            revert InvalidRange();
        }
        uint64 start = latestAcceptedHeight + 1;
        uint64 end = claim.post.consensusHeight;
        AcceptedRecord memory record = AcceptedRecord(batch, settlementProfile, claim.post);
        acceptedRecords[end] = record;
        latestAcceptedHeight = end;
        emit RangeAccepted(start, end, acceptedID(network, settlementInstance, record), batch, parent, claim.post);
    }

    /// @notice The exact bytes the proof of the next settlement must commit, under a configuration: this
    ///         settlement's network, instance and profile, the commitment to the batches, the claim, the
    ///         configuration's rollup configuration hash and program key commitments, and the current anchor as the
    ///         parent.
    /// @dev The prover names a configuration but does not supply its values. A proof made under another rollup
    ///      configuration, or by an aggregation program that verified other range or DA programs, commits other
    ///      bytes and is rejected. Reverts for a name that is not set. The result changes with every settlement.
    /// @param configName Name of the proof configuration.
    /// @param batch Ordered commitment to the BatchIDs (`chainDigest(BATCHES_TAG, ...)`).
    /// @param claim Replay commitment, history checkpoint and post-anchor, as passed to `acceptRange`.
    /// @return ABI encoding of the `SettlementProofValues`.
    function proofPublicValues(bytes32 configName, bytes32 batch, SettlementClaim calldata claim)
        external
        view
        returns (bytes memory)
    {
        return _proofPublicValues(configName, batch, currentAnchor(), claim);
    }

    function _proofPublicValues(
        bytes32 configName,
        bytes32 batch,
        StateAnchor memory parent,
        SettlementClaim calldata claim
    ) private view returns (bytes memory) {
        ProofConfig memory config = _proofConfig(configName);
        if (!isValidProofConfig(config)) revert InvalidRange();
        return abi.encode(
            SettlementProofValues({
                network: network,
                instance: settlementInstance,
                profile: settlementProfile,
                batch: batch,
                replay: claim.replay,
                historyCheckpointID: claim.historyCheckpointID,
                rollupConfigHash: config.rollupConfigHash,
                rangeVkeyCommitment: config.rangeVkeyCommitment,
                daVkeyCommitment: config.daVkeyCommitment,
                parent: parent,
                post: claim.post
            })
        );
    }

    /// @dev Require each batch to be registered and exactly covered by publications. Return the ordered commitment
    ///      to the BatchIDs, which the proof must have been made for.
    function verifyBatches(BatchManifest[] calldata manifests, uint32[][] calldata publicationLengths)
        private
        view
        returns (bytes32 batch)
    {
        for (uint256 j; j < manifests.length; ++j) {
            BatchManifest calldata m = manifests[j];
            bytes32 id = batchId(m);
            if (batchBlobCount[id] == 0 || batchBlobCount[id] != m.blobVersionedHashes.length) revert InvalidRange();
            verifyCoverage(id, m.blobVersionedHashes, publicationLengths[j]);
            batch = j == 0 ? id : chainDigest(BATCHES_TAG, batch, id);
        }
    }

    /// @dev Require adjacent registered publication slices to cover every manifest blob exactly once.
    // A malformed entry invalidates the entire profile, manifest or publication range.
    // forge-lint: disable-next-item(require-revert-in-loop)
    function verifyCoverage(bytes32 id, bytes32[] calldata hashes, uint32[] calldata publicationLengths) private view {
        uint32 offset = 0;
        for (uint256 i; i < publicationLengths.length; ++i) {
            uint32 count = publicationLengths[i];
            uint32 end = offset + count;
            if (
                count == 0 || end > hashes.length
                    || !publications[publicationId(settlementInstance, id, offset, hashes[offset:end])]
            ) revert InvalidPublication();
            offset = end;
        }
        if (offset != hashes.length) revert InvalidPublication();
    }
}
