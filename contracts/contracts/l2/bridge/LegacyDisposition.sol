// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {SafeERC20, IERC20} from "@openzeppelin/contracts/token/ERC20/utils/SafeERC20.sol";
import {LegacyTokenController} from "./LegacyTokenController.sol";
import {AssetDisposition, AssetOperation, InvalidAssetDisposition} from "../../shared/bridge/AssetDisposition.sol";
import {LEGACY_TOKEN_CONTROLLER, ILegacyDisposition, ILegacyRegistry} from "./LegacyTokenController.sol";
import {L2_OUTBOX, L2_ASSET_ADAPTER_REGISTRY} from "../system/SystemAddresses.sol";

/// @dev Legacy endpoints issue a single callback ticket inside the authenticated bridge operation.
abstract contract LegacyDisposition is ILegacyDisposition {
    bytes32 private transient ticket;
    bytes32 private transient mappingCommitment;

    function _beginLegacy(AssetDisposition memory ctx, bytes32 active) internal returns (bool) {
        // The controller verifies underlying and code hash when it consumes the ticket.
        // forge-lint: disable-next-line(unused-return)
        (address token,,) = ILegacyRegistry(L2_ASSET_ADAPTER_REGISTRY).legacyIdentity(ctx.mappingCommitment);
        if (token == address(0)) return false;
        require(
            token == ctx.token && ctx.messageID != 0 && active == keccak256(abi.encode(ctx)), InvalidAssetDisposition()
        );
        address account = ctx.operation == AssetOperation.Burn ? L2_OUTBOX : ctx.account;
        mappingCommitment = ctx.mappingCommitment;
        ticket = keccak256(abi.encode(ctx.operation, token, account, ctx.amount));
        return true;
    }

    // The active bridge disposition identifies the payer and amount.
    // Exact token balance changes enforce one-for-one bridge accounting.
    // forge-lint: disable-next-item(arbitrary-send-erc20, incorrect-strict-equality)
    function _collectLegacyBurn(AssetDisposition memory ctx) internal {
        IERC20 token = IERC20(ctx.token);
        uint256 balance = token.balanceOf(address(this));
        uint256 payerBalance = token.balanceOf(ctx.account);
        uint256 supply = token.totalSupply();
        SafeERC20.safeTransferFrom(token, ctx.account, address(this), ctx.amount);
        require(
            token.balanceOf(address(this)) == balance + ctx.amount
                && token.balanceOf(ctx.account) == payerBalance - ctx.amount && token.totalSupply() == supply,
            InvalidAssetDisposition()
        );
        LegacyTokenController(LEGACY_TOKEN_CONTROLLER).burnBridgeAsset(ctx.token, ctx.amount);
    }

    function consumeLegacyDisposition(AssetOperation operation, address token, address account, uint256 amount)
        external
        returns (bytes32 commitment)
    {
        require(
            msg.sender == LEGACY_TOKEN_CONTROLLER && ticket == keccak256(abi.encode(operation, token, account, amount)),
            InvalidAssetDisposition()
        );
        commitment = mappingCommitment;
        delete ticket;
        delete mappingCommitment;
    }
}
