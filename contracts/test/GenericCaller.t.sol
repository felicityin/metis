// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;
import {Test} from "forge-std/Test.sol";
import {
    GenericCaller,
    IGenericDispatcher,
    ActiveMessageContext,
    InvalidCallerContext,
    commitCall
} from "../contracts/shared/bridge/GenericCaller.sol";
import {GenericCallerFactory} from "../contracts/shared/bridge/GenericCallerFactory.sol";
import {BridgeCodec as B} from "../contracts/shared/bridge/BridgeCodec.sol";
import {GasEnvelope} from "../contracts/shared/GasEnvelope.sol";

/// @dev Acts as Dispatcher and target to verify scoped caller identity and EVM call outcomes.
contract GenericCallerTest is Test, IGenericDispatcher {
    GenericCallerFactory factory = new GenericCallerFactory(this);
    ActiveMessageContext private context;

    /// @inheritdoc IGenericDispatcher
    function activeMessageContext() external view returns (ActiveMessageContext memory) {
        return context;
    }

    /// @dev Accept a zero-value call from the active Caller and return ABI false as target data.
    function receiveCall() external payable returns (bool) {
        require(msg.sender == context.caller && msg.value == 0);
        return false;
    }

    /// @dev Revert as the Generic call target.
    function targetFailure() external pure {
        revert();
    }

    /// @dev Install the test authorization for one exact call to this fixture.
    function bind(bytes32 domain, address sender, bytes calldata input, uint64 gasLimit) external {
        context = ActiveMessageContext(
            bytes32(uint256(7)),
            B.sourceKey(domain, sender),
            factory.callerAddress(domain, sender),
            commitCall(address(this), input, gasLimit),
            true
        );
    }

    function testFrozenIdentityAndRealCall() external {
        address sender = address(123);
        bytes32 domain = bytes32(uint256(9));
        bytes memory input = abi.encodeCall(this.receiveCall, ());
        uint64 gasLimit = 100000;
        vm.expectRevert(InvalidCallerContext.selector);
        factory.getOrCreate(domain, sender);
        this.bind(domain, sender, input, gasLimit);
        GenericCaller caller = factory.getOrCreate(domain, sender);
        assertEq(address(caller), context.caller);
        assertEq(caller.sourceSender(), sender);
        assertEq(caller.sourceDomain(), domain);
        assertNotEq(address(caller), factory.callerAddress(domain, address(124)));
        assertNotEq(address(caller), factory.callerAddress(bytes32(uint256(10)), sender));
        vm.expectCall(address(this), 0, input);
        assertTrue(caller.execute(context.messageID, address(this), input, gasLimit));
        vm.expectRevert(InvalidCallerContext.selector);
        caller.execute(context.messageID, address(this), input, gasLimit - 1);
        vm.prank(sender);
        vm.expectRevert(InvalidCallerContext.selector);
        caller.execute(context.messageID, address(this), input, gasLimit);
        input = abi.encodeCall(this.targetFailure, ());
        this.bind(domain, sender, input, gasLimit);
        assertEq(address(factory.getOrCreate(domain, sender)), address(caller));
        assertFalse(caller.execute(context.messageID, address(this), input, gasLimit));
        vm.expectRevert(GasEnvelope.InsufficientCallGas.selector);
        caller.execute{gas: gasLimit}(context.messageID, address(this), input, gasLimit);
        delete context;
        vm.expectRevert(InvalidCallerContext.selector);
        caller.execute(bytes32(uint256(7)), address(this), input, gasLimit);
    }
}
