// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {ERC20} from "@openzeppelin/contracts/token/ERC20/ERC20.sol";

/// @notice Fixed test supply for the controlled fresh bridge devnet.
contract DevelopmentERC20 is ERC20 {
    /// @notice Mint the full development supply to its initial holder.
    /// @param name_ ERC20 display name.
    /// @param symbol_ ERC20 ticker.
    /// @param holder Recipient of the fixed supply.
    constructor(string memory name_, string memory symbol_, address holder) ERC20(name_, symbol_) {
        _mint(holder, 1_000_000 * 10 ** 6);
    }

    /// @notice Return the six decimal places used by the development token.
    /// @return Display precision.
    function decimals() public pure override returns (uint8) {
        return 6;
    }
}
