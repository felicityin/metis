// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;
import {L1BridgeEscrow} from "../../l1/L1BridgeEscrow.sol";
import {MerkleProof} from "@openzeppelin/contracts/utils/cryptography/MerkleProof.sol";
import {AssetMappingRegistry, ERC20Mapping, STANDARD_ERC20, NATIVE_ETH} from "./AssetMappingRegistry.sol";
import {LegacyTokenController, ILegacyToken, LEGACY_TOKEN_CONTROLLER} from "../../l2/bridge/LegacyTokenController.sol";

/// @notice Each leaf approves one fully specified mapping and its controller runtime after asset funding review.
contract LegacyAssetMappingRegistry is AssetMappingRegistry {
    uint8 private constant LEGACY_STANDARD_ERC20 = 2;
    address private constant WRAPPED_METIS = 0xDeadDeAddeAddEAddeadDEaDDEAdDeaDDeAD0000;
    bytes32 public immutable approvedMappings;

    struct Identity {
        address token;
        address underlying;
        bytes32 codeHash;
    }
    mapping(bytes32 => Identity) public legacyIdentity;

    constructor(
        address admin,
        bytes32 l1,
        bytes32 l2,
        bool ethereum,
        address metis,
        address sender,
        address receiver,
        bytes32 approved
    ) AssetMappingRegistry(admin, l1, l2, ethereum, metis, sender, receiver) {
        approvedMappings = approved;
    }

    /// @dev Amounts refer to the same audited cut for the Ethereum underlying, including all
    /// representations sharing that backing. The evidence binds ownership and actual transfer.
    struct FundingAcceptance {
        bytes32 liabilityRoot;
        bytes32 backingBlockHash;
        bytes32 settlementEvidence;
        uint256 totalLiability;
        uint256 attributableBacking;
    }

    event LegacyFundingAccepted(bytes32 indexed commitment, FundingAcceptance acceptance);

    /// @notice New standard representations use ordinary registration. Inherited liabilities require frozen approval.
    function register(ERC20Mapping calldata m) external override onlyOwner {
        require(m.assetType == STANDARD_ERC20 && m.l2Token != WRAPPED_METIS, InvalidMapping());
        if (!onEthereum) {
            // An ordinary route cannot burn a token whose mint/burn authority remains the original bridge.
            try ILegacyToken(m.l2Token).l2Bridge() returns (address bridge) {
                require(bridge != LEGACY_TOKEN_CONTROLLER, InvalidMapping());
            } catch {}
        }
        _register(m, BRIDGED_ERC20, bytes32(0));
    }

    function registerLegacy(ERC20Mapping calldata m, FundingAcceptance calldata acceptance, bytes32[] calldata proof)
        external
        onlyOwner
    {
        require(
            acceptance.liabilityRoot != 0 && acceptance.backingBlockHash != 0 && acceptance.settlementEvidence != 0
                && acceptance.attributableBacking >= acceptance.totalLiability,
            InvalidMapping()
        );
        bytes32 runtimeHash = keccak256(type(LegacyTokenController).runtimeCode);
        bytes32 leaf = keccak256(
            abi.encode(
                keccak256("METIS_LEGACY_MAPPING_APPROVAL_V1"), m, LEGACY_TOKEN_CONTROLLER, runtimeHash, acceptance
            )
        );
        require(
            m.l2Token != WRAPPED_METIS && MerkleProof.verifyCalldata(proof, approvedMappings, leaf), InvalidMapping()
        );
        bool historicalToken = m.assetType == STANDARD_ERC20;
        if (onEthereum) {
            uint256 backing =
                m.assetType == NATIVE_ETH ? m.l1Escrow.balance : L1BridgeEscrow(m.l1Escrow).lockedPrincipal(m.l1Token);
            require(backing >= acceptance.attributableBacking, InvalidMapping());
        } else if (historicalToken) {
            require(
                LEGACY_TOKEN_CONTROLLER.codehash == runtimeHash
                    && ILegacyToken(m.l2Token).l2Bridge() == LEGACY_TOKEN_CONTROLLER,
                InvalidMapping()
            );
        }
        bytes32 commitment = _register(m, LEGACY_STANDARD_ERC20, leaf);
        if (historicalToken) legacyIdentity[commitment] = Identity(m.l2Token, m.l1Token, m.l2TokenCode);
        emit LegacyFundingAccepted(commitment, acceptance);
    }
}
