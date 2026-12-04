// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;
import {Test} from "forge-std/Test.sol";
import {NativeTransfer, nativeTransferAddress} from "../contracts/shared/NativeTransfer.sol";

/// @dev Checks reuse of the native payment helper and transaction rollback.
contract NativeTransferTest is Test {
    address constant FACTORY = 0x4e59b44847b379578588920cA78FbF26c0B4956C;
    bytes32 constant SALT = keccak256("Metis.NativeTransfer.v1");
    NativeTransfer forwarder;
    /// @dev Signals intentional rollback after a forwarded payment.
    error Rollback();

    function setUp() external {
        bytes memory init = type(NativeTransfer).creationCode;
        address expected = vm.computeCreate2Address(SALT, keccak256(init), FACTORY);
        bytes memory artifact =
            vm.getCode(string.concat(vm.projectRoot(), "/out/NativeTransfer.sol/NativeTransfer.json"));
        assertEq(vm.computeCreate2Address(SALT, keccak256(artifact), FACTORY), nativeTransferAddress());
        (bool ok,) = FACTORY.call(abi.encodePacked(SALT, init));
        assertTrue(ok);
        assertEq(expected.codehash, keccak256(type(NativeTransfer).runtimeCode));
        forwarder = NativeTransfer(expected);
    }

    // No receive or fallback: a CALL with value to this recipient fails.
    function testRepeatAndRollback() external {
        vm.deal(address(forwarder), 5);
        uint256 start = address(this).balance;
        forwarder.forward{value: 2}(payable(address(this)));
        forwarder.forward{value: 3}(payable(address(this)));
        assertEq(address(this).balance, start + 5);
        assertEq(address(forwarder).balance, 0);
        assertEq(address(forwarder).codehash, keccak256(type(NativeTransfer).runtimeCode));
        address payable recipient = payable(address(100));
        uint256 beforeBalance = recipient.balance;
        vm.expectRevert(Rollback.selector);
        this.payThenRevert(recipient);
        assertEq(recipient.balance, beforeBalance);
        assertEq(address(this).balance, start + 5);
    }

    /// @dev Forward a payment and revert the surrounding call to exercise rollback.
    function payThenRevert(address payable recipient) external {
        forwarder.forward{value: 7}(recipient);
        revert Rollback();
    }
}
