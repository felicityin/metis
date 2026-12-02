// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {BridgeCodec as B} from "./BridgeCodec.sol";

/// @dev Optional successor Outbox instance, tree capacity and activation execution block.
struct InstanceTransition {
    bytes32 successorInstance;
    uint64 successorCapacity;
    uint64 activationBlock;
}

/// @notice Resolves source domains and instance IDs for a primary Outbox and its optional successor.
abstract contract OutboxInstances {
    bytes32 internal immutable primaryDomain;
    bytes32 internal immutable primaryInstance;
    bytes32 internal immutable successorDomain;
    bytes32 internal immutable successorInstance;
    uint64 internal immutable successorCapacity;
    uint64 internal immutable activationBlock;

    /// @notice The source domain or successor configuration is invalid.
    error InvalidInstance();

    /// @notice Derive both domains and validate the optional successor parameters as a unit.
    /// @param source Primary source descriptor.
    /// @param transition Successor instance, tree capacity and activation execution block.
    constructor(B.SourceDomain memory source, InstanceTransition memory transition) {
        primaryDomain = B.domain(source);
        primaryInstance = source.outboxInstanceId;
        successorInstance = transition.successorInstance;
        successorCapacity = transition.successorCapacity;
        activationBlock = transition.activationBlock;
        if (successorInstance == 0) {
            require(activationBlock == 0 && successorCapacity == 0, InvalidInstance());
        } else {
            require(
                activationBlock != 0 && successorCapacity != 0 && successorCapacity <= 1 << 32
                    && successorInstance != primaryInstance,
                InvalidInstance()
            );
            B.SourceDomain memory next = abi.decode(abi.encode(source), (B.SourceDomain));
            next.outboxInstanceId = successorInstance;
            successorDomain = B.domain(next);
        }
    }

    /// @dev Resolve a configured domain to its Outbox instance ID.
    function _instance(bytes32 domain) internal view returns (bytes32) {
        if (domain == primaryDomain) return primaryInstance;
        require(domain != 0 && domain == successorDomain, InvalidInstance());
        return successorInstance;
    }
}
