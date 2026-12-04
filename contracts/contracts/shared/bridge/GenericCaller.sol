// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {BridgeCodec} from "./BridgeCodec.sol";
import {GasEnvelope} from "../GasEnvelope.sol";

/// @dev Dispatcher authorization binding the message, source identity, Caller and exact target call.
struct ActiveMessageContext {
    bytes32 messageID;
    bytes32 sourceKey;
    address caller;
    bytes32 callCommitment;
    bool active;
}

/// @notice Dispatcher interface consumed by the source-scoped Caller and its factory.
interface IGenericDispatcher {
    /// @notice Return the current authorization during Generic delivery.
    /// @return Active context or a zero-valued context when idle.
    function activeMessageContext() external view returns (ActiveMessageContext memory);
}

/// @dev Bind target, calldata and target gas limit into a domain-separated call commitment.
function commitCall(address target, bytes memory data, uint64 targetGasLimit) pure returns (bytes32) {
    return keccak256(abi.encode(keccak256("METIS_GENERIC_CALL_V1"), target, data, targetGasLimit));
}

/// @notice The caller, source identity, deployment or active call authorization is invalid.
error InvalidCallerContext();

/// @notice Executes zero-value calls as the deterministic address assigned to a source domain and sender.
contract GenericCaller {
    /// @notice Sole Dispatcher authorized to invoke this Caller.
    IGenericDispatcher public immutable dispatcher;
    /// @notice Source domain bound to this Caller.
    bytes32 public immutable sourceDomain;
    /// @notice Sender on the source chain bound to this Caller.
    address public immutable sourceSender;
    /// @notice Domain-and-sender identity used as the CREATE2 salt.
    bytes32 public immutable sourceKey;

    /// @notice Bind a Caller to its Dispatcher and source identity.
    /// @param dispatcher_ Authorized local Dispatcher.
    /// @param domain Source domain.
    /// @param sender Sender on the source chain.
    // The sender is part of the authenticated source identity, not a local payee.
    // forge-lint: disable-next-line(missing-zero-check)
    constructor(IGenericDispatcher dispatcher_, bytes32 domain, address sender) {
        dispatcher = dispatcher_;
        sourceDomain = domain;
        sourceSender = sender;
        sourceKey = BridgeCodec.sourceKey(domain, sender);
    }

    /// @notice Execute the exact target call authorized by the active Dispatcher context.
    /// @dev A target revert returns false. An invalid context or failure to supply the requested gas reverts.
    /// @param messageID Authenticated message identifier.
    /// @param target Destination account.
    /// @param data Exact destination calldata.
    /// @param targetGasLimit Execution gas delivered at CALL entry. State gas follows the transaction reservoir.
    /// @return EVM success status of the target call.
    function execute(bytes32 messageID, address target, bytes calldata data, uint64 targetGasLimit)
        external
        returns (bool)
    {
        require(msg.sender == address(dispatcher), InvalidCallerContext());
        ActiveMessageContext memory context = dispatcher.activeMessageContext();
        require(
            context.active && context.caller == address(this) && context.sourceKey == sourceKey
                && context.messageID == messageID && context.callCommitment == commitCall(target, data, targetGasLimit),
            InvalidCallerContext()
        );
        // Remaining work is returning a single ABI word to the dispatcher.
        return GasEnvelope.callExact(target, data, targetGasLimit, 1000);
    }
}
