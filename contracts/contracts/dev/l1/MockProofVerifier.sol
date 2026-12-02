// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

import {IProofVerifier} from "../../l1/IProofVerifier.sol";

/// Development fixture for a single expected (publicValues, proof) pair.
contract MockProofVerifier is IProofVerifier {
    bytes32 private immutable expected;

    /// @notice Fix the single pair this development verifier accepts.
    /// @param publicValues Expected encoded public inputs.
    /// @param proof Expected development proof bytes.
    constructor(bytes memory publicValues, bytes memory proof) {
        expected = keccak256(abi.encode(publicValues, proof));
    }

    /// @notice Compare the pair against the fixture supplied at deployment.
    /// @param publicValues Encoded public inputs.
    /// @param proof Development proof bytes.
    /// @return Whether both inputs match the fixture.
    function verify(bytes calldata publicValues, bytes calldata proof) external view returns (bool) {
        return keccak256(abi.encode(publicValues, proof)) == expected;
    }
}
