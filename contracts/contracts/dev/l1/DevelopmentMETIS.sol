// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {ERC20} from "@openzeppelin/contracts/token/ERC20/ERC20.sol";
import {ERC20Burnable} from "@openzeppelin/contracts/token/ERC20/extensions/ERC20Burnable.sol";

/// @notice Non-proxied fixed issuance for controlled fresh-genesis METIS acceptance.
contract DevelopmentMETIS is ERC20Burnable {
    /// @notice Mint the configured development issuance to one holder.
    /// @param holder Initial issuance recipient.
    /// @param issuanceWei Fixed issuance in smallest METIS units.
    constructor(address holder, uint256 issuanceWei) ERC20("Development METIS", "METIS") {
        _mint(holder, issuanceWei);
    }
}
