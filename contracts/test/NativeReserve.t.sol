// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {Test} from "forge-std/Test.sol";
import {Address} from "@openzeppelin/contracts/utils/Address.sol";
import {DevelopmentMETIS} from "../contracts/dev/l1/DevelopmentMETIS.sol";
import {L1BridgeEscrow} from "../contracts/l1/L1BridgeEscrow.sol";
import {L2NativeReserve} from "../contracts/l2/bridge/L2NativeReserve.sol";
import {NativeTransfer} from "../contracts/shared/NativeTransfer.sol";
import {
    AssetDisposition,
    AssetOperation,
    InvalidAssetDisposition
} from "../contracts/shared/bridge/AssetDisposition.sol";
import {L2_BRIDGE_DISPATCHER, L2_OUTBOX, L2_NATIVE_RESERVE} from "../contracts/l2/system/SystemAddresses.sol";

/// @dev Isolates the fixed endpoint's active-disposition interface from finality and delivery.
contract ReserveEndpointFixture {
    /// @dev Commitment exposed while the fixture invokes the custody endpoint.
    bytes32 public transient activeAssetDisposition;

    /// @dev Expose a disposition only for the duration of the forwarded custody call.
    function dispatch(bytes32 commitment, address target, bytes calldata data) external payable {
        activeAssetDisposition = commitment;
        Address.functionCallWithValue(target, data, msg.value);
        delete activeAssetDisposition;
    }
}

/// @dev Verifies native METIS custody, Ethereum backing and issuance across transfers and refunds.
contract NativeReserveTest is Test {
    address constant FACTORY = 0x4e59b44847b379578588920cA78FbF26c0B4956C;
    uint256 constant SUPPLY = 1000;
    uint256 constant OUTSIDE = 400;
    address payer;
    address recipient;
    DevelopmentMETIS metis;
    L2NativeReserve reserve = L2NativeReserve(L2_NATIVE_RESERVE);
    L1BridgeEscrow escrow;
    ReserveEndpointFixture l1;
    ReserveEndpointFixture sender = ReserveEndpointFixture(L2_OUTBOX);
    ReserveEndpointFixture dispatcher = ReserveEndpointFixture(L2_BRIDGE_DISPATCHER);

    function setUp() public {
        payer = makeAddr("holder");
        recipient = address(new ReserveEndpointFixture()); // no payable receive or fallback
        l1 = new ReserveEndpointFixture();
        vm.etch(L2_OUTBOX, address(l1).code);
        vm.etch(L2_BRIDGE_DISPATCHER, address(l1).code);
        (bool deployed,) =
            FACTORY.call(abi.encodePacked(keccak256("Metis.NativeTransfer.v1"), type(NativeTransfer).creationCode));
        assertTrue(deployed);
        L2NativeReserve implementation = new L2NativeReserve();
        vm.etch(L2_NATIVE_RESERVE, address(implementation).code);
        vm.deal(L2_NATIVE_RESERVE, SUPPLY);
        vm.deal(payer, OUTSIDE);
        metis = new DevelopmentMETIS(payer, SUPPLY);
        escrow = new L1BridgeEscrow(address(l1), address(l1), address(metis));
        vm.startPrank(payer);
        metis.transfer(address(escrow), OUTSIDE);
        metis.approve(address(escrow), type(uint256).max);
        vm.stopPrank();
    }

    function context(uint64 nonce, AssetOperation op, address token, uint256 amount)
        private
        view
        returns (AssetDisposition memory ctx)
    {
        ctx = AssetDisposition(
            bytes32(uint256(nonce)),
            bytes32(uint256(9)),
            nonce,
            bytes32(uint256(8)),
            op,
            token,
            payer,
            amount,
            recipient,
            payer
        );
        if (op == AssetOperation.Release) ctx.account = recipient;
    }

    function cut(uint256 expectedReserve, uint256 expectedBacking, uint256 incoming, uint256 outgoing) private view {
        uint256 outside = payer.balance + recipient.balance;
        assertEq(L2_NATIVE_RESERVE.balance, expectedReserve);
        assertEq(outside + expectedReserve, SUPPLY + OUTSIDE);
        assertEq(metis.balanceOf(address(escrow)), expectedBacking);
        assertEq(expectedBacking, outside + incoming + outgoing);
        assertEq(metis.totalSupply(), SUPPLY);
    }

    function onL1(uint64 nonce, AssetOperation op, uint256 amount) private {
        AssetDisposition memory ctx = context(nonce, op, address(metis), amount);
        bytes memory data;
        if (op == AssetOperation.Lock) data = abi.encodeCall(escrow.lockERC20, (ctx));
        else if (op == AssetOperation.RefundLock) data = abi.encodeCall(escrow.refundERC20, (ctx));
        else data = abi.encodeCall(escrow.releaseERC20, (ctx));
        l1.dispatch(keccak256(abi.encode(ctx)), address(escrow), data);
    }

    function onL2(uint64 nonce, AssetOperation op, uint256 amount) private {
        AssetDisposition memory ctx = context(nonce, op, L2_NATIVE_RESERVE, amount);
        bytes32 active = keccak256(abi.encode(ctx));
        if (op == AssetOperation.Lock) {
            vm.prank(payer);
            sender.dispatch{value: amount}(active, L2_NATIVE_RESERVE, abi.encodeCall(reserve.lockNative, (ctx)));
        } else {
            bytes memory data = op == AssetOperation.RefundLock
                ? abi.encodeCall(reserve.refundNative, (ctx))
                : abi.encodeCall(reserve.releaseNative, (ctx));
            dispatcher.dispatch(active, L2_NATIVE_RESERVE, data);
        }
    }

    function testPrincipalAtEachDisposition() external {
        cut(1000, 400, 0, 0);
        onL1(1, AssetOperation.Lock, 17);
        onL1(2, AssetOperation.Lock, 28);
        cut(1000, 445, 45, 0);
        onL2(1, AssetOperation.Release, 17);
        cut(983, 445, 28, 0);
        onL1(2, AssetOperation.RefundLock, 28);
        cut(983, 417, 0, 0);
        onL2(3, AssetOperation.Lock, 10);
        onL2(4, AssetOperation.Lock, 15);
        cut(1008, 417, 0, 25);
        onL1(3, AssetOperation.Release, 10);
        cut(1008, 407, 0, 15);
        onL2(4, AssetOperation.RefundLock, 15);
        cut(993, 407, 0, 0);
        assertEq(recipient.balance, 17);
        assertEq(metis.balanceOf(recipient), 10);
    }

    function testRejectUnfundedOrMismatchedDisposition() external {
        AssetDisposition memory ctx = context(1, AssetOperation.Lock, L2_NATIVE_RESERVE, 1);
        vm.expectRevert(InvalidAssetDisposition.selector);
        reserve.lockNative{value: 1}(ctx);
        vm.expectRevert(InvalidAssetDisposition.selector);
        sender.dispatch(keccak256(abi.encode(ctx)), L2_NATIVE_RESERVE, abi.encodeCall(reserve.lockNative, (ctx)));
        vm.expectRevert(InvalidAssetDisposition.selector);
        dispatcher.dispatch(bytes32(0), L2_NATIVE_RESERVE, abi.encodeCall(reserve.releaseNative, (ctx)));
        for (uint256 i; i < 4; ++i) {
            ctx = context(2, AssetOperation.Release, L2_NATIVE_RESERVE, i == 3 ? SUPPLY + 1 : 1);
            if (i < 3) {
                ctx.recipient = i == 0 ? address(0) : i == 1 ? L2_NATIVE_RESERVE : address(reserve.forwarder());
                ctx.account = ctx.recipient;
            }
            vm.expectRevert(InvalidAssetDisposition.selector);
            dispatcher.dispatch(
                keccak256(abi.encode(ctx)), L2_NATIVE_RESERVE, abi.encodeCall(reserve.releaseNative, (ctx))
            );
        }
        cut(1000, 400, 0, 0);
    }

    function testInitialSupportCoversFirstMetisExit() external {
        onL2(1, AssetOperation.Lock, 19);
        cut(1019, 400, 0, 19);
        onL1(1, AssetOperation.Release, 19);
        cut(1019, 381, 0, 0);
        assertEq(escrow.lockedPrincipal(address(metis)), 381);
    }

    function testBurnDoesNotReopenIssuance() external {
        assertEq(metis.decimals(), 18);
        vm.prank(payer);
        metis.burn(1);
        assertEq(metis.totalSupply(), SUPPLY - 1);
        (bool minted,) = address(metis).call(abi.encodeWithSignature("mint(address,uint256)", payer, 1));
        assertFalse(minted);
        assertEq(metis.totalSupply(), SUPPLY - 1);
    }
}
