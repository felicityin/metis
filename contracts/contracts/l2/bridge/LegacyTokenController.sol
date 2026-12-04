// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {IERC20} from "@openzeppelin/contracts/token/ERC20/IERC20.sol";
import {AssetOperation, InvalidAssetDisposition} from "../../shared/bridge/AssetDisposition.sol";
import {L2_OUTBOX, L2_BRIDGE_DISPATCHER, L2_ASSET_ADAPTER_REGISTRY} from "../system/SystemAddresses.sol";

address constant LEGACY_TOKEN_CONTROLLER = 0x4200000000000000000000000000000000000010;

interface ILegacyToken is IERC20 {
    function l1Token() external view returns (address);
    function l2Bridge() external view returns (address);
    function mint(address recipient, uint256 amount) external;
    function burn(address account, uint256 amount) external;
}

interface ILegacyRegistry {
    function legacyIdentity(bytes32 commitment)
        external
        view
        returns (address token, address underlying, bytes32 codeHash);
}

interface ILegacyDisposition {
    function consumeLegacyDisposition(AssetOperation operation, address token, address account, uint256 amount)
        external
        returns (bytes32 commitment);
}

/// @notice Historical bridge address; retained storage fields carry no disposition authority.
contract LegacyTokenController {
    // forge-lint: disable-next-line(uninitialized-state)
    address public messenger;
    // forge-lint: disable-next-line(uninitialized-state)
    address public l1TokenBridge;

    function mintBridgeAsset(address token, address recipient, uint256 amount) external {
        _dispose(AssetOperation.Mint, token, recipient, amount);
    }

    function restoreBridgeBurn(address token, address recipient, uint256 amount) external {
        _dispose(AssetOperation.RestoreBurn, token, recipient, amount);
    }

    function burnBridgeAsset(address token, uint256 amount) external {
        _dispose(AssetOperation.Burn, token, L2_OUTBOX, amount);
    }

    // Exact token balance changes enforce one-for-one bridge accounting.
    // forge-lint: disable-next-item(incorrect-strict-equality)
    function _dispose(AssetOperation operation, address token, address account, uint256 amount) private {
        bool burn = operation == AssetOperation.Burn;
        require(msg.sender == (burn ? L2_OUTBOX : L2_BRIDGE_DISPATCHER), InvalidAssetDisposition());
        bytes32 commitment = ILegacyDisposition(msg.sender).consumeLegacyDisposition(operation, token, account, amount);
        (address approved, address underlying, bytes32 codeHash) =
            ILegacyRegistry(L2_ASSET_ADAPTER_REGISTRY).legacyIdentity(commitment);
        ILegacyToken asset = ILegacyToken(token);
        require(
            token == approved && token.codehash == codeHash && asset.l1Token() == underlying
                && asset.l2Bridge() == address(this),
            InvalidAssetDisposition()
        );
        uint256 balance = asset.balanceOf(account);
        uint256 supply = asset.totalSupply();
        if (burn) {
            asset.burn(account, amount);
            require(
                asset.balanceOf(account) == balance - amount && asset.totalSupply() == supply - amount,
                InvalidAssetDisposition()
            );
        } else {
            asset.mint(account, amount);
            require(
                asset.balanceOf(account) == balance + amount && asset.totalSupply() == supply + amount,
                InvalidAssetDisposition()
            );
        }
    }
}
