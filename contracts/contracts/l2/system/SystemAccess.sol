// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {SYSTEM_CALLER} from "./SystemAddresses.sol";

/// @notice The caller is not the protocol system address.
error Unauthorized();

/// @dev Restricts protocol hooks to direct calls from the execution layer's system address.
abstract contract SystemAccess {
    /// @dev Require the immediate caller to be the fixed execution-layer system address.
    modifier onlySystem() {
        if (msg.sender != SYSTEM_CALLER) revert Unauthorized();
        _;
    }
}
