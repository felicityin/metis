// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {L2DAFeeVault} from "../assets/L2DAFeeVault.sol";
import {L2_OUTBOX} from "../system/SystemAddresses.sol";
import {L2Outbox} from "./L2Outbox.sol";

/// @notice Holds native METIS service fees under the current DA owner's authority.
contract L2BridgeFeeVault is L2DAFeeVault {
    /// @notice The current Outbox checkpoint is disabled.
    error SendingDisabled();

    /// @notice Withdraw native METIS service fees as the current DA owner.
    /// @dev Requires a nonzero checkpoint identity for the current Outbox domain.
    /// @inheritdoc L2DAFeeVault
    function withdraw(address payable recipient, uint256 amountWei) public override {
        // Only the domain determines whether the checkpoint is active.
        // forge-lint: disable-next-line(unused-return)
        (bytes32 domain,,) = L2Outbox(L2_OUTBOX).executionCheckpoint();
        require(domain != 0, SendingDisabled());
        super.withdraw(recipient, amountWei);
    }
}
