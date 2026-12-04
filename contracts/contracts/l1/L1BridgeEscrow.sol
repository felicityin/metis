// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {NativeTransfer, nativeTransferAddress} from "../shared/NativeTransfer.sol";
import {IERC20} from "@openzeppelin/contracts/token/ERC20/IERC20.sol";
import {SafeERC20} from "@openzeppelin/contracts/token/ERC20/utils/SafeERC20.sol";
import {
    AssetOperation,
    AssetDisposition,
    InvalidAssetDisposition,
    requireDisposition
} from "../shared/bridge/AssetDisposition.sol";

/// @notice Source Hub interface for authenticating a pending ETH service fee lock.
interface IActiveFeeLock {
    /// @notice Read the pending fee-lock context.
    /// @return Message ID being charged.
    /// @return Fee amount in wei.
    /// @return Whether the lock is active.
    function activeFeeLock() external view returns (bytes32, uint256, bool);
}

/// @notice ETH service fees remain in escrow as backing for outstanding and claimed fees.
contract L1BridgeEscrow {
    using SafeERC20 for IERC20;
    /// @notice Sole source Hub permitted to lock principal and service fees.
    address public immutable hub;
    /// @notice Sole destination Dispatcher permitted to release or refund principal.
    address public immutable dispatcher;
    /// @notice ERC20 used as the Ethereum-side backing for native METIS.
    address public immutable metisToken;
    /// @notice Cumulative ETH service fees locked, in wei.
    uint256 public totalLockedFeeWei;
    mapping(address token => uint256) internal lockedERC20;

    /// @notice Emitted when the escrow locks the service fee for a message.
    /// @param messageID Message whose fee was collected.
    /// @param amountWei ETH service fee in wei.
    event FeeLocked(bytes32 indexed messageID, uint256 amountWei);
    /// @notice The escrow endpoints, caller or active fee-lock context are invalid.
    error InvalidFeeLock();

    /// @notice Bind the escrow to its source Hub, target Dispatcher and METIS token.
    /// @param hub_ Authorized source Hub.
    /// @param dispatcher_ Authorized target Dispatcher.
    /// @param metisToken_ Ethereum-side METIS token.
    // A zero METIS token leaves the special METIS backing route unset.
    // forge-lint: disable-next-line(missing-zero-check)
    constructor(address hub_, address dispatcher_, address metisToken_) {
        require(hub_ != address(0) && dispatcher_ != address(0), InvalidFeeLock());
        hub = hub_;
        dispatcher = dispatcher_;
        metisToken = metisToken_;
    }

    /// @notice Lock the ETH fee matching the Hub's active fee-lock context.
    /// @param id Message whose exact fee is supplied as msg.value.
    function lockFee(bytes32 id) external payable {
        require(msg.sender == hub, InvalidFeeLock());
        (bytes32 current, uint256 amount, bool active) = IActiveFeeLock(hub).activeFeeLock();
        require(active && current == id && amount == msg.value, InvalidFeeLock());
        totalLockedFeeWei += msg.value;
        emit FeeLocked(id, msg.value);
    }

    /// @notice Lock ETH principal for a matching active Hub disposition.
    /// @param ctx Disposition specifying this escrow and the exact payable amount.
    function lockETH(AssetDisposition calldata ctx) external payable {
        requireDisposition(hub, ctx, AssetOperation.Lock);
        require(ctx.token == address(this) && msg.value == ctx.amount, InvalidAssetDisposition());
    }

    /// @notice Release ETH principal to the recipient of the active Dispatcher disposition.
    /// @param ctx Authenticated delivery disposition.
    function releaseETH(AssetDisposition calldata ctx) external {
        requireDisposition(dispatcher, ctx, AssetOperation.Release);
        require(ctx.account == ctx.recipient, InvalidAssetDisposition());
        _payETH(ctx);
    }

    /// @notice Pay ETH principal to the refund recipient of the active Dispatcher disposition.
    /// @param ctx Authenticated refund disposition.
    function refundETH(AssetDisposition calldata ctx) external {
        requireDisposition(dispatcher, ctx, AssetOperation.RefundLock);
        require(ctx.account == ctx.refundRecipient, InvalidAssetDisposition());
        _payETH(ctx);
    }

    /// @dev Transfer principal through the approved native forwarder without running recipient code.
    function _payETH(AssetDisposition calldata ctx) private {
        address helper = nativeTransferAddress();
        require(
            ctx.token == address(this) && ctx.account != address(this) && ctx.account != helper
                && ctx.amount <= address(this).balance
                && helper.codehash == keccak256(type(NativeTransfer).runtimeCode),
            InvalidAssetDisposition()
        );
        // The authenticated disposition selects the payee and the helper code hash is checked.
        // forge-lint: disable-next-line(arbitrary-send-eth)
        NativeTransfer(helper).forward{value: ctx.amount}(payable(ctx.account));
    }

    /// @notice Pull the exact ERC20 principal from the payer for the Hub's active lock disposition.
    /// @dev Requires both payer debit and escrow credit to equal the disposition amount.
    /// @param ctx Active lock disposition specifying the token, payer and amount.
    // The active bridge disposition identifies the payer and amount.
    // Exact token balance changes enforce one-for-one bridge accounting.
    // forge-lint: disable-next-item(arbitrary-send-erc20, incorrect-strict-equality)
    function lockERC20(AssetDisposition calldata ctx) external {
        requireDisposition(hub, ctx, AssetOperation.Lock);
        IERC20 token = IERC20(ctx.token);
        uint256 beforeEscrow = token.balanceOf(address(this));
        uint256 beforePayer = token.balanceOf(ctx.account);
        token.safeTransferFrom(ctx.account, address(this), ctx.amount);
        require(
            token.balanceOf(address(this)) == beforeEscrow + ctx.amount
                && token.balanceOf(ctx.account) == beforePayer - ctx.amount,
            InvalidAssetDisposition()
        );
        if (ctx.token != metisToken) lockedERC20[ctx.token] += ctx.amount;
    }

    /// @notice Read the escrow backing for an Ethereum token.
    /// @dev Initial METIS funding is included in the actual balance even when deposited without a bridge message.
    /// @param token Ethereum ERC20 address.
    /// @return Actual escrow balance for METIS or tracked principal for another token, in smallest token units.
    function lockedPrincipal(address token) public view virtual returns (uint256) {
        return token == metisToken && token != address(0) ? IERC20(token).balanceOf(address(this)) : lockedERC20[token];
    }

    /// @notice Release ERC20 principal to the recipient of the active Dispatcher disposition.
    /// @param ctx Authenticated delivery disposition.
    function releaseERC20(AssetDisposition calldata ctx) external {
        requireDisposition(dispatcher, ctx, AssetOperation.Release);
        require(ctx.account == ctx.recipient, InvalidAssetDisposition());
        _payERC20(ctx);
    }

    /// @notice Pay ERC20 principal to the refund recipient of the active Dispatcher disposition.
    /// @param ctx Authenticated refund disposition.
    function refundERC20(AssetDisposition calldata ctx) external {
        requireDisposition(dispatcher, ctx, AssetOperation.RefundLock);
        require(ctx.account == ctx.refundRecipient, InvalidAssetDisposition());
        _payERC20(ctx);
    }

    /// @dev Check principal backing and require the exact escrow debit and recipient credit.
    // Exact token balance changes enforce one-for-one bridge accounting.
    // forge-lint: disable-next-item(incorrect-strict-equality)
    function _payERC20(AssetDisposition calldata ctx) private {
        IERC20 token = IERC20(ctx.token);
        require(ctx.account != address(this) && lockedPrincipal(ctx.token) >= ctx.amount, InvalidAssetDisposition());
        if (ctx.token != metisToken) lockedERC20[ctx.token] -= ctx.amount;
        uint256 beforeEscrow = token.balanceOf(address(this));
        uint256 beforeRecipient = token.balanceOf(ctx.account);
        token.safeTransfer(ctx.account, ctx.amount);
        require(
            token.balanceOf(address(this)) == beforeEscrow - ctx.amount
                && token.balanceOf(ctx.account) == beforeRecipient + ctx.amount,
            InvalidAssetDisposition()
        );
    }
}

/// @notice Legacy deployment counts each underlying's approved opening backing once.
/// Native ETH and METIS already use actual custody. ERC20 releases remain bounded by
/// both the attributed principal and the actual token balance.
contract LegacyL1BridgeEscrow is L1BridgeEscrow {
    struct OpeningBacking {
        address token;
        uint256 amount;
    }

    // Opening balances must all be valid and unique.
    // forge-lint: disable-next-item(require-revert-in-loop)
    constructor(address hub_, address dispatcher_, address metis, OpeningBacking[] memory opening)
        L1BridgeEscrow(hub_, dispatcher_, metis)
    {
        for (uint256 i; i < opening.length; ++i) {
            OpeningBacking memory b = opening[i];
            require(
                b.token != address(0) && b.token != metis && b.amount != 0 && lockedERC20[b.token] == 0,
                InvalidAssetDisposition()
            );
            lockedERC20[b.token] = b.amount;
        }
    }
    receive() external payable {}

    function lockedPrincipal(address token) public view override returns (uint256) {
        uint256 attributed = super.lockedPrincipal(token);
        if (attributed == 0 || token == metisToken) return attributed;
        uint256 actual = IERC20(token).balanceOf(address(this));
        return actual < attributed ? actual : attributed;
    }
}
