// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

/// @notice Reserves a predeploy address while its protocol feature is disabled.
contract DisabledPredeploy {
    /// @notice The protocol feature at this address is disabled.
    error Disabled();

    /// @dev Rejects every call, including plain native-token transfers.
    fallback() external payable {
        revert Disabled();
    }
}
