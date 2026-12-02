// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {RLP} from "@openzeppelin/contracts/utils/RLP.sol";
import {Test} from "forge-std/Test.sol";

/// @dev Submit each call in its own transaction with a fresh access set and fork-specific gas accounting.
abstract contract SignedTransaction is Test {
    function executeSigned(uint256 key, address to, bytes memory data, uint256 gasLimit)
        internal
        returns (bytes memory)
    {
        bytes[] memory fields = new bytes[](9);
        fields[0] = RLP.encode(uint256(vm.getNonce(vm.addr(key))));
        fields[1] = RLP.encode(uint256(1));
        fields[2] = RLP.encode(gasLimit);
        fields[3] = RLP.encode(to);
        fields[4] = RLP.encode(uint256(0));
        fields[5] = RLP.encode(data);
        fields[6] = RLP.encode(block.chainid);
        fields[7] = RLP.encode(uint256(0));
        fields[8] = RLP.encode(uint256(0));
        (uint8 v, bytes32 r, bytes32 s) = vm.sign(key, keccak256(RLP.encode(fields)));
        fields[6] = RLP.encode(block.chainid * 2 + 35 + v - 27);
        fields[7] = RLP.encode(uint256(r));
        fields[8] = RLP.encode(uint256(s));
        return vm.executeTransaction(RLP.encode(fields));
    }
}
