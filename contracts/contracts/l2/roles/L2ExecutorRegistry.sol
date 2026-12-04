// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {BusinessOwner} from "../../shared/access/BusinessOwner.sol";

/// @notice The owner authorizes one executor and controls earned Ethereum service fees.
contract L2ExecutorRegistry is BusinessOwner {
    /// @notice Authorized E→M caller. Zero suspends delivery.
    address public executor;

    event ExecutorChanged(address indexed previousExecutor, address indexed newExecutor);

    // Zero is the suspended executor state.
    // forge-lint: disable-next-line(missing-zero-check)
    constructor(address initialOwner, address initialExecutor) BusinessOwner(initialOwner) {
        executor = initialExecutor;
    }

    /// @notice Replace the authorized caller, or revoke authorization with address(0).
    // Zero is the suspended executor state.
    // forge-lint: disable-next-line(missing-zero-check)
    function setExecutor(address newExecutor) external onlyOwner {
        emit ExecutorChanged(executor, newExecutor);
        executor = newExecutor;
    }
}
