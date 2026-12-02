# Build and Development Checks

Run the commands on this page from the repository root. Install Git, Make, Go, rustup, Foundry, Node.js, and pnpm. See the [Makefile](../Makefile) and [CI workflow](../.github/workflows/check.yml) for toolchain selection and CI steps.

The node and Executor CLIs use Cobra. Run `go run ./cmd/metis-node --help` to list the standalone node, `genesis`, and `devnet` commands. Run `go run ./cmd/metis-node init --help` for the standalone node initialization options.

```sh
make bootstrap && make check
```

Bootstrap needs network access to update Rust stable, including rustfmt and Clippy, install the latest golangci-lint with the current Go toolchain, and restore project dependencies from the lockfiles. The JavaScript and Devnet jobs select pnpm and Node.js from the root `package.json`. CI resolves the latest stable Go, Rust, and Foundry releases. Replay uses the latest stable Node.js. System contracts use Solidity 0.8.39 and the Amsterdam configuration to reproduce Genesis bytecode.

Run `pnpm install --frozen-lockfile` from the repository root to restore dependencies. The TypeScript SDK, browser bridge, devnet integration tests, repository tools, and test vector scripts each declare their own dependencies and share the root lockfile.

| Command | Purpose |
| --- | --- |
| `make bootstrap` | Prepare local verification tools and locked dependencies |
| `make build` | Build Go and Rust code, and compile Solidity test fixtures that use OpenZeppelin and forge-std |
| `make lint` | Check Go, Rust, Solidity, and JavaScript formatting and run the Go linter, Clippy, and Oxlint |
| `pnpm run fmt` | Format JavaScript files with Oxfmt |
| `pnpm --filter @metisl2/sdk run typecheck` | Type-check the SDK and its unit tests |
| `make contracts-build && pnpm -r run test` | Run every pnpm workspace that defines `test`, including the SDK, repository tools, and six devnet integration suites |
| `pnpm --filter @metisl2/sdk test` | Run SDK wallet and bridge proof vector tests |
| `make contracts-build && pnpm --filter @metisl2/tools test` | Build the contracts and run the tools' Outbox proof and checkpoint registration tests |
| `pnpm --filter @metisl2/integration test` | Run the devnet integration tests used by `make integration-check` |
| `make test` | Build the contracts and run pnpm workspace, Go, Rust, and Solidity tests |
| `make check` | Run the same development checks as the PR gate |
| `make check-blob` | Build contracts and run the Go, Rust, and Solidity Blob checks |
| `make check-replay` | Build contracts and run the Go and Rust Blob checks, cross-language claim proofs, six archive replays, interval Witness checks, and queue checks |

## GitHub Actions

The [Check workflow](../.github/workflows/check.yml) runs on pushes, pull requests, merge groups, and manual requests. Its `check` job succeeds when Solidity, Go, Rust, JavaScript, Replay, and Devnet all succeed. A new run for the same pull request cancels the previous run.

Solidity verifies the Genesis system addresses and uploads `contracts/out` as `contracts-out`. The Go, JavaScript, Replay, and Devnet jobs download the artifact from that run. They use `make --assume-old=contracts-build` to reuse it. Rust starts independently. Each validation job checks that tracked dependency files remain unchanged.

Run `make bootstrap && make check` to reproduce the gate locally. To reproduce a single job, use its Make targets listed below after `make bootstrap`. The local commands build the contracts where required.

| Job | Local command |
| --- | --- |
| Solidity | `make contracts-build lint-contracts test-contracts check-blob-solidity` |
| Go | `make build-go lint-go test-go` |
| Rust | `make build-rust lint-rust test-rust` |
| JavaScript | `make lint-js test-js test-bridge-browser` (on Linux, install browser system dependencies with `pnpm --dir bridge-spa exec playwright install-deps chromium`) |
| Replay | `make check-replay` |
| Devnet | `make integration-check` |

Rerun failed jobs to reuse an available Solidity artifact. If the artifact has expired, rerun the entire workflow.

## Running Individual Acceptance Checks

Run these commands from the repository root. The contract build verifies system address bindings. The node build produces `build/metis-node` and the fixture build also produces `build/metis-auction-peer`. Checks run together can share a build. Set `METIS_AUCTION_BASE_PORT` to the start of an unused port range when another local devnet occupies the auction fixture's default range.

```sh
make contracts-build && bash tools/replay/archive.sh normal
make metis-node-build && node integration/devnet/public-check.mjs
make devnet-fixture-build && node integration/devnet/auction-check.mjs
```

Run `bash tools/executor/kms.sh` for KMS signing, `bash tools/executor/disk.sh` for disk pressure, and `bash tools/executor/storage.sh` for object storage. For on-site settlement and bridge acceptance, run `make contracts-build` first, then run the on-site script in the mode specified by the milestone document.

Use the [development plan](plans.md) to find milestone acceptance evidence for a height, network identity, or protocol behavior. To set up a devnet for ongoing use, see the [devnet guide](guides/devnet.md).
