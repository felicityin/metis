// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

/// @notice Verifier configured for a specific statement and public-input encoding.
interface IProofVerifier {
    /// @notice Check whether a proof is accepted for the supplied public values.
    /// @param publicValues Canonically encoded public inputs for the configured statement.
    /// @param proof Proof bytes in the verifier's format.
    /// @return Whether the verifier accepts the pair.
    function verify(bytes calldata publicValues, bytes calldata proof) external view returns (bool);
}
