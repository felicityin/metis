# `metis-execution-stf`

Independently replays execution-layer state transitions for the Amsterdam development Profile using REVM and authenticated Witness data. Both transaction-range and full-block replay open the required accounts, storage, and code from the parent execution root and recompute the state root, receipts, and gas. Full-block replay also checks the recomputed results against the execution header commitments. [Transaction Range Entry Point](src/lib.rs) / [Full-Block Range Acceptance](../../docs/plans/m0.md#m08-full-block-trading-interval-vector)

- `normal` replays the NORMAL execution path, including Hub upgrades that are due, the parent `L1Origin` projection, user transactions, withdrawals, and end-of-block Hub requests. `origin` provides a separate entry point to check the `L1Origin` system call. [NORMAL](src/normal.rs) / [L1Origin](src/origin.rs)
- `replay` verifies the signed Record and Witness against the joint parent head, calls the protocol crate to advance CL, and recomputes EL for NORMAL. NO_REVEAL and INVALID_PAYLOAD advance CL and inherit the parent execution anchor. `RangeReplay` applies this process to contiguous signed history. [Joint Replay](src/replay.rs) / [Native Protocol](../protocol/README.md)

Run `cargo test --locked -p metis-execution-stf` from the repository root to verify replay results against the bundled range, signed archive, and settlement vectors. [Archive Replay Cases](tests/normal.rs) / [Signed Range Acceptance](../../docs/plans/m5.md#native-replay-of-a-signed-range)
