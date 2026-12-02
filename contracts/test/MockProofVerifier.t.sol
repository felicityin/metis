// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {Test} from "forge-std/Test.sol";
import {MockProofVerifier} from "../contracts/dev/l1/MockProofVerifier.sol";
import {IProofVerifier} from "../contracts/l1/IProofVerifier.sol";

/// @dev Checks that the development verifier accepts only the configured pair.
contract MockProofVerifierTest is Test {
    function testExactProofAndPublicValues() public {
        IProofVerifier verifier = new MockProofVerifier(hex"0102", hex"0304");
        assertTrue(verifier.verify(hex"0102", hex"0304"));
        assertFalse(verifier.verify(hex"0103", hex"0304"));
        assertFalse(verifier.verify(hex"0102", hex"0305"));
        assertFalse(verifier.verify(hex"01", hex"020304"));
        assertFalse(verifier.verify("", ""));
    }
}
