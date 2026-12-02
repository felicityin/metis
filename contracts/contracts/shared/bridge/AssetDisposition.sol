// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

/// @notice Core contracts expose this commitment only while performing the exact disposition.
interface IAssetDispositionContext {
    /// @notice Return the commitment checked by custody contracts and adapters.
    /// @return Hash of the active disposition, or zero outside an operation.
    function activeAssetDisposition() external view returns (bytes32);
}

/// @dev Source custody, destination settlement and source refund operations.
enum AssetOperation {
    Lock,
    Burn,
    Mint,
    Release,
    RefundLock,
    RestoreBurn
}

/// @dev Binds the authenticated message, route, operation, token, participant and amount into one custody context.
struct AssetDisposition {
    bytes32 messageID;
    bytes32 sourceDomain;
    uint64 nonce;
    bytes32 mappingCommitment;
    AssetOperation operation;
    address token;
    address account;
    uint256 amount;
    address recipient;
    address refundRecipient;
}

/// @notice The custody authority, disposition or exact transfer terms are invalid.
error InvalidAssetDisposition();

/// @dev Require the designated authority to be performing the exact supplied disposition.
/// @param authority Core bridge contract permitted to make the call.
/// @param ctx Disposition supplied by that contract.
/// @param operation Custody operation expected by the callee.
function requireDisposition(address authority, AssetDisposition calldata ctx, AssetOperation operation) view {
    require(
        msg.sender == authority && ctx.operation == operation && ctx.token != address(0) && ctx.account != address(0)
            && ctx.amount != 0
            && IAssetDispositionContext(authority).activeAssetDisposition() == keccak256(abi.encode(ctx)),
        InvalidAssetDisposition()
    );
}
