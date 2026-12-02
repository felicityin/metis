// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {InstanceTransition} from "../contracts/shared/bridge/OutboxInstances.sol";
import {Test} from "forge-std/Test.sol";
import {L1Origin} from "../contracts/l2/origin/L1Origin.sol";
import {L1_ORIGIN} from "../contracts/l2/system/SystemAddresses.sol";
import {L2BridgeDispatcher} from "../contracts/l2/bridge/L2BridgeDispatcher.sol";
import {BridgeCodec as B} from "../contracts/shared/bridge/BridgeCodec.sol";
import {AcceptedStorage} from "../contracts/shared/proofs/AcceptedStorage.sol";
import {StateProof} from "../contracts/shared/proofs/StateProof.sol";
import {AcceptedRecord} from "../contracts/l1/SettlementRange.sol";

/// @dev Checks bridge preparation from an applied origin and an authenticated historical settlement deployment.
contract BridgeBootstrapTest is Test {
    function testAppliedOriginAndHistoricalSettlement() external {
        string memory v = vm.readFile("../spec/testvectors/bridge/bootstrap.json");
        L1Origin.Origin memory origin = abi.decode(vm.parseJsonBytes(v, ".origin"), (L1Origin.Origin));
        deployCodeTo("L1Origin.sol:L1Origin", abi.encode(origin), L1_ORIGIN);
        AcceptedStorage.Route memory route = abi.decode(vm.parseJsonBytes(v, ".route"), (AcceptedStorage.Route));
        B.SourceDomain memory source = B.SourceDomain(
            754157,
            origin.ethereumNetworkIdentity,
            block.chainid,
            route.network,
            bytes32(uint256(5)),
            1,
            1,
            B.Direction.EthereumToMetis
        );
        L2BridgeDispatcher dispatcher =
            new L2BridgeDispatcher(address(this), source, 0, route, route.deployment, 300, InstanceTransition(0, 0, 0));
        bytes memory callData = vm.parseJsonBytes(v, ".calldata");
        (bool ok, bytes memory result) = address(dispatcher).call(callData);
        if (!ok) {
            assembly ("memory-safe") { revert(add(result, 32), mload(result)) }
        }
        assertTrue(dispatcher.receivePrepared(B.domain(source)));
        vm.expectRevert(L2BridgeDispatcher.InvalidBootstrap.selector);
        (ok,) = address(dispatcher).call(callData);

        // Same record and openings under another approved implementation must fail.
        route.deployment.implementation.codeHash ^= bytes32(uint256(1));
        dispatcher =
            new L2BridgeDispatcher(address(this), source, 0, route, route.deployment, 300, InstanceTransition(0, 0, 0));
        vm.expectRevert(StateProof.InvalidProof.selector);
        (ok,) = address(dispatcher).call(callData);
        assertFalse(dispatcher.receivePrepared(B.domain(source)));
    }
}
