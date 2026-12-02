// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {Ownable} from "@openzeppelin/contracts/access/Ownable.sol";
import {Ownable2Step} from "@openzeppelin/contracts/access/Ownable2Step.sol";

/// @dev Business ownership passes to the nominee upon acceptance. A current owner is always required.
abstract contract BusinessOwner is Ownable2Step {
    /// @notice Set the initial business owner.
    /// @param initialOwner Nonzero owner that can nominate a successor.
    constructor(address initialOwner) Ownable(initialOwner) {}

    /// @notice Always reverts. Use the two-step ownership transfer to appoint a successor.
    function renounceOwnership() public pure override {
        revert OwnableInvalidOwner(address(0));
    }
}
