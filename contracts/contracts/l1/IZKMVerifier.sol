// SPDX-License-Identifier: MIT
pragma solidity 0.8.39;

/// @notice Ziren proof verifier (zkm-contracts `IZKMVerifier`), normally its `ZKMVerifierGateway`, which routes on
///         the proof's first four bytes to a released Groth16 or PLONK verifier.
interface IZKMVerifier {
    /// @notice Verify a proof of the program with the given key over the given public values. Reverts when the
    ///         proof is not accepted.
    /// @param programVKey Ziren key of the proven program.
    /// @param publicValues Exact bytes the program committed.
    /// @param proofBytes Proof bytes, starting with the verifier selector.
    function verifyProof(bytes32 programVKey, bytes calldata publicValues, bytes calldata proofBytes) external view;
}
