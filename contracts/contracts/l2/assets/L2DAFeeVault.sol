// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {L2_DA_REGISTRY} from "../system/SystemAddresses.sol";

import {ReentrancyGuardTransient} from "@openzeppelin/contracts/utils/ReentrancyGuardTransient.sol";
import {L2DARegistry} from "../roles/L2DARegistry.sol";

/// @notice Holds native METIS collected as DA fees.
contract L2DAFeeVault is ReentrancyGuardTransient {
    /// @notice Emitted after payment to the recipient, recording the DA owner that authorized it.
    /// @param owner Current DA registry owner authorizing the withdrawal.
    /// @param recipient Address receiving native METIS.
    /// @param amountWei Amount paid in wei.
    event Withdrawal(address indexed owner, address indexed recipient, uint256 amountWei);

    /// @notice Accept native METIS into the vault balance.
    receive() external payable {}

    /// @return Available native balance in wei.
    function availableBalance() external view returns (uint256) {
        return address(this).balance;
    }

    /// @notice As the current DA registry owner, pay the recipient from the vault balance.
    /// @dev Authority is read from the DA registry on each withdrawal.
    /// @param recipient Payable destination other than the zero address or this vault.
    /// @param amountWei Positive amount in wei, up to the current vault balance.
    // Only the current DA registry owner can select the payee.
    // The withdrawal guard covers the payment and its completion event.
    // forge-lint: disable-next-item(arbitrary-send-eth, reentrancy-events)
    function withdraw(address payable recipient, uint256 amountWei) public virtual nonReentrant {
        require(L2DARegistry(L2_DA_REGISTRY).owner() == msg.sender);
        require(recipient != address(0) && recipient != address(this));
        require(amountWei != 0 && amountWei <= address(this).balance);
        (bool paid,) = recipient.call{value: amountWei}("");
        require(paid);
        emit Withdrawal(msg.sender, recipient, amountWei);
    }
}
