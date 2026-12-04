// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {AssetMappingRegistry, ERC20Adapter, AssetRoute} from "./AssetMappingRegistry.sol";
import {AssetDisposition, AssetOperation, InvalidAssetDisposition} from "./AssetDisposition.sol";
import {BridgeCodec as B} from "./BridgeCodec.sol";
import {StorageSlot} from "@openzeppelin/contracts/utils/StorageSlot.sol";

/// @dev Derive the receive-preparation storage slot for a source domain and asset mapping.
function assetPreparationSlot(bytes32 domain, bytes32 asset, uint32 version) pure returns (bytes32) {
    return keccak256(abi.encode(keccak256("METIS_ASSET_RECEIVE_PREPARED_V1"), domain, asset, version));
}

/// @notice Shared bridge endpoint that authenticates asset routes and exposes a transient custody context.
abstract contract AssetEndpoint {
    /// @notice Commitment to the disposition being performed, or zero outside that operation.
    bytes32 public transient activeAssetDisposition;

    /// @dev Resolve the local registry that owns the approved routes.
    function _registry() internal view virtual returns (AssetMappingRegistry);

    /// @dev Resolve and validate the route and payees for an asset transfer.
    // Each asset in the verified batch needs its registered route and an exact adapter plan.
    // forge-lint: disable-next-item(calls-loop)
    function _checkedRoute(B.AssetTransfer memory asset) internal view returns (AssetRoute memory r) {
        return _registry().checkedRoute(asset);
    }

    /// @dev Build a context for the correct payer or payee and require the approved adapter to confirm it.
    function _beginDisposition(B.Envelope memory e, B.AssetTransfer memory a, AssetRoute memory r, AssetOperation op)
        internal
        returns (AssetDisposition memory ctx)
    {
        address account = e.sourceSender;
        if (op == AssetOperation.Mint || op == AssetOperation.Release) account = a.recipient;
        if (op == AssetOperation.RefundLock || op == AssetOperation.RestoreBurn) account = a.refundRecipient;
        ctx = AssetDisposition(
            B.messageID(e),
            e.sourceDomain,
            e.sourceNonce,
            r.commitment,
            op,
            r.token,
            account,
            a.amount,
            a.recipient,
            a.refundRecipient
        );
        _approvePlan(a.assetId, a.mappingVersion, r.adapter, ctx);
    }

    /// @dev Publish the transient commitment and compare the adapter's plan against the exact disposition.
    // Each asset in the verified batch needs its registered route and an exact adapter plan.
    // forge-lint: disable-next-item(calls-loop, require-revert-in-loop)
    function _approvePlan(bytes32 asset, uint32 version, address adapter, AssetDisposition memory ctx) internal {
        activeAssetDisposition = keccak256(abi.encode(ctx));
        (AssetOperation actual, address token, address participant, uint256 amount) =
            ERC20Adapter(adapter).plan(asset, version, ctx);
        require(
            actual == ctx.operation && token == ctx.token && participant == ctx.account && amount == ctx.amount,
            InvalidAssetDisposition()
        );
    }

    /// @dev Clear the active disposition after the custody operation.
    function _finishDisposition() internal {
        delete activeAssetDisposition;
    }
}
