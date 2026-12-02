// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {ERC20} from "@openzeppelin/contracts/token/ERC20/ERC20.sol";
import {
    AssetOperation,
    AssetDisposition,
    InvalidAssetDisposition,
    requireDisposition
} from "../../shared/bridge/AssetDisposition.sol";
import {L2_OUTBOX, L2_BRIDGE_DISPATCHER} from "../system/SystemAddresses.sol";

/// @dev No additional token storage. Asset disposition uses the active bridge message.
abstract contract BridgeAssetToken is ERC20 {
    /// @notice Mint delivered bridge principal through the active L2 Dispatcher disposition.
    /// @param ctx Authenticated mint specifying this token, the recipient and amount.
    function mintBridgeAsset(AssetDisposition calldata ctx) external {
        requireDisposition(L2_BRIDGE_DISPATCHER, ctx, AssetOperation.Mint);
        require(ctx.token == address(this) && ctx.account == ctx.recipient, InvalidAssetDisposition());
        _mint(ctx.recipient, ctx.amount);
    }

    /// @notice Burn source principal for the active L2 Outbox disposition using the payer's allowance.
    /// @param ctx Authenticated burn specifying this token, the payer and amount.
    function burnBridgeAsset(AssetDisposition calldata ctx) external {
        requireDisposition(L2_OUTBOX, ctx, AssetOperation.Burn);
        require(ctx.token == address(this), InvalidAssetDisposition());
        _spendAllowance(ctx.account, L2_OUTBOX, ctx.amount);
        _burn(ctx.account, ctx.amount);
    }

    /// @notice Remint refundable principal through the active L2 Dispatcher disposition.
    /// @param ctx Authenticated refund specifying this token, the refund recipient and amount.
    function restoreBridgeBurn(AssetDisposition calldata ctx) external {
        requireDisposition(L2_BRIDGE_DISPATCHER, ctx, AssetOperation.RestoreBurn);
        require(ctx.token == address(this) && ctx.account == ctx.refundRecipient, InvalidAssetDisposition());
        _mint(ctx.refundRecipient, ctx.amount);
    }
}
