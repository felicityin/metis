// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {NativeTransfer, nativeTransferAddress} from "../../shared/NativeTransfer.sol";
import {
    AssetDisposition,
    AssetOperation,
    InvalidAssetDisposition,
    requireDisposition
} from "../../shared/bridge/AssetDisposition.sol";
import {L2_OUTBOX, L2_BRIDGE_DISPATCHER} from "../system/SystemAddresses.sol";

/// @notice Holds native METIS principal for the fixed Outbox and Dispatcher.
contract L2NativeReserve {
    /// @notice Approved native transfer helper used for principal payments.
    NativeTransfer public immutable forwarder;

    /// @notice Bind the reserve to the deployed native forwarder after checking its runtime code hash.
    constructor() {
        address deployed = nativeTransferAddress();
        require(deployed.codehash == keccak256(type(NativeTransfer).runtimeCode), InvalidAssetDisposition());
        forwarder = NativeTransfer(deployed);
    }

    /// @notice Lock native METIS for the active Outbox disposition.
    /// @param ctx Authenticated lock specifying this reserve and the exact payable amount.
    function lockNative(AssetDisposition calldata ctx) external payable {
        requireDisposition(L2_OUTBOX, ctx, AssetOperation.Lock);
        require(ctx.token == address(this) && msg.value == ctx.amount, InvalidAssetDisposition());
    }

    /// @notice Release native METIS principal for an active Dispatcher delivery.
    /// @param ctx Authenticated delivery specifying this reserve and the message recipient.
    function releaseNative(AssetDisposition calldata ctx) external {
        requireDisposition(L2_BRIDGE_DISPATCHER, ctx, AssetOperation.Release);
        require(ctx.account == ctx.recipient, InvalidAssetDisposition());
        _pay(ctx);
    }

    /// @notice Refund locked native METIS for an active Dispatcher refund.
    /// @param ctx Authenticated refund specifying this reserve and the original refund recipient.
    function refundNative(AssetDisposition calldata ctx) external {
        requireDisposition(L2_BRIDGE_DISPATCHER, ctx, AssetOperation.RefundLock);
        require(ctx.account == ctx.refundRecipient, InvalidAssetDisposition());
        _pay(ctx);
    }

    /// @dev Verify reserve backing and transfer through the approved forwarder without invoking recipient code.
    function _pay(AssetDisposition calldata ctx) private {
        require(
            ctx.token == address(this) && ctx.account != address(this) && ctx.account != address(forwarder)
                && ctx.amount <= address(this).balance,
            InvalidAssetDisposition()
        );
        forwarder.forward{value: ctx.amount}(payable(ctx.account));
    }
}
