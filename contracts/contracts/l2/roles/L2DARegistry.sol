// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {BusinessOwner} from "../../shared/access/BusinessOwner.sol";

/// @notice The current owner controls DA fee withdrawals. A pending owner gains that authority on acceptance.
contract L2DARegistry is BusinessOwner {
    /// @notice Set the initial DA owner and fee withdrawal authority.
    /// @param initialOwner Initial registry owner.
    constructor(address initialOwner) BusinessOwner(initialOwner) {}
}
