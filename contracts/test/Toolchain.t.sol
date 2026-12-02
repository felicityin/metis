// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {OwnableUpgradeable} from "@openzeppelin/contracts-upgradeable/access/OwnableUpgradeable.sol";
import {Test} from "forge-std/Test.sol";

/// @dev Exercises the pinned compiler, Foundry and upgradeable ownership initialization together.
contract ToolchainTest is Test, OwnableUpgradeable {
    function setUp() public initializer {
        __Ownable_init(address(this));
    }

    function testOwnerInitialized() public view {
        assertEq(owner(), address(this));
    }
}
