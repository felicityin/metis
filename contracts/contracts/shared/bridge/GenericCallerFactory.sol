// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;
import {Create2} from "@openzeppelin/contracts/utils/Create2.sol";
import {BridgeCodec} from "./BridgeCodec.sol";
import {GenericCaller, IGenericDispatcher, ActiveMessageContext, InvalidCallerContext} from "./GenericCaller.sol";

/// @notice Deploys and reuses deterministic Callers authorized by the active Dispatcher context.
contract GenericCallerFactory {
    /// @notice Sole Dispatcher allowed to obtain or deploy a Caller.
    IGenericDispatcher public immutable dispatcher;
    mapping(bytes32 sourceKey => bytes32 runtimeCodeHash) private deployedCode;

    /// @notice Bind the factory to its nonzero Dispatcher.
    /// @param dispatcher_ Authorized local Dispatcher.
    constructor(IGenericDispatcher dispatcher_) {
        require(address(dispatcher_) != address(0), InvalidCallerContext());
        dispatcher = dispatcher_;
    }

    /// @notice Predict the Caller address from the source domain and sender using CREATE2.
    /// @param sourceDomain Source domain committed to by the message.
    /// @param sourceSender Sender on the source chain.
    /// @return Deterministic Caller address.
    function callerAddress(bytes32 sourceDomain, address sourceSender) public view returns (address) {
        bytes32 initCodeHash = keccak256(
            bytes.concat(type(GenericCaller).creationCode, abi.encode(dispatcher, sourceDomain, sourceSender))
        );
        return Create2.computeAddress(BridgeCodec.sourceKey(sourceDomain, sourceSender), initCodeHash);
    }

    /// @notice Deploy the Caller for the active source context, or verify and reuse its existing runtime.
    /// @param sourceDomain Source domain committed to by the message.
    /// @param sourceSender Sender on the source chain.
    /// @return caller Verified Caller for that source.
    function getOrCreate(bytes32 sourceDomain, address sourceSender) external returns (GenericCaller caller) {
        require(msg.sender == address(dispatcher), InvalidCallerContext());
        bytes32 key = BridgeCodec.sourceKey(sourceDomain, sourceSender);
        address expected = callerAddress(sourceDomain, sourceSender);
        ActiveMessageContext memory context = dispatcher.activeMessageContext();
        require(context.active && context.sourceKey == key && context.caller == expected, InvalidCallerContext());
        bytes32 runtime = deployedCode[key];
        if (runtime == 0) {
            caller = new GenericCaller{salt: key}(dispatcher, sourceDomain, sourceSender);
            require(address(caller) == expected, InvalidCallerContext());
            deployedCode[key] = expected.codehash;
        } else {
            require(expected.codehash == runtime, InvalidCallerContext());
            caller = GenericCaller(expected);
        }
    }
}
