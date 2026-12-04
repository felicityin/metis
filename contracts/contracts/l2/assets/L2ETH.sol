// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {ERC20} from "@openzeppelin/contracts/token/ERC20/ERC20.sol";

/// @notice L2 Ether token, initialized with zero supply at fresh genesis.
/// @dev The legacy address fields follow ERC20 storage at slots 5 and 6.
contract L2ETH is ERC20 {
    /// @notice Historical L1 token address; zero at fresh genesis.
    // forge-lint: disable-next-line(uninitialized-state)
    address public l1Token;
    /// @notice Historical L2 bridge address; zero at fresh genesis. This field grants no token permissions.
    // forge-lint: disable-next-line(uninitialized-state)
    address public l2Bridge;
    /// @notice Set the Ether token name and WETH symbol with an empty initial supply.
    constructor() ERC20("Ether", "WETH") {}
}
