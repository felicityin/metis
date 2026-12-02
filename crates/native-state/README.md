# `metis-native-state`

Implements the keyspace, commitments, and Witness verification for Metis native consensus state. State paths derive from the network instance, namespace, and original key. The sparse Merkle tree (SMT) uses Keccak-256 to commit leaf values that use SSZ ValueRoot. [Keyspace and Paths](src/lib.rs) / [SMT](src/smt.rs)

- `frontier::Frontier` authenticates the parent state root against the Replay Witness, opens present or absent entries, and recomputes the successor root from changes along authenticated paths. The protocol crate uses this interface to apply native state transitions. [Frontier](src/frontier.rs) / [Native Protocol](../protocol/README.md)
- `reward_state` checks the state transitions for reward accounting, reservation, and payment against SMT proofs. `qualification` checks permanent members' eligibility under the current `MinBond` and changes in disciplinary status against the joint parent state. [Reward State](src/reward_state.rs) / [Member Eligibility](src/qualification.rs)

Run `cargo test --locked -p metis-native-state` from the repository root to reproduce the membership proof vectors. The milestone plans record cross-language evidence for the native keyspace, SMT, and Witness. [Native Keyspace](../../docs/plans/m1.md#development-keys-space-and-outbound-checkpoint) / [Signed Range Acceptance](../../docs/plans/m5.md#native-replay-of-a-signed-range)
