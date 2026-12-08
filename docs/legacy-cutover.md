# Legacy Cutover Plan

This plan applies to `legacy-migrate`. [M9](plans/m9.md) covers import, compatibility, and controlled rehearsal for the new chain. [M8](release.md) covers shared release gates. Gate rows use the [shared status definitions](plans.md#task-status-and-acceptance-evidence). Use [Main Specification §11](design/protocol/legacy.md#11-state-migration-for-the-old-chain-and-genesis-for-the-new-chain-only-for-legacy-migrate) and [Contracts Specification §21](design/contracts/deployment.md#sc-21) to determine which parts of L01–L06, V62–V67, G-H, and SC17 apply.

## Before the Formal Cutover

| Work Package | Status | Pass Criteria | Next Step or Dependency and Evidence | Action Gated |
| --- | --- | --- | --- | --- |
| M9.1 / L01 | `todo` | Announce the legacy chain scope and write-stop window, complete ecosystem remediation and the grace period for contract authors, and confirm migration responsibilities, inputs, and approval procedures. | Schedule and announce the scope and write-stop window. Announcement, remediation, and grace period records pending. | Formal freeze of source state and PreCutover |
| M9.7 / Independent Legacy Bridge Prerequisite | `blocked` | Obtain confirmation under the independent legacy bridge plan that the bridge is permanently stopped, all deposits and withdrawals are settled, and asset attribution is confirmed. | Requires the independently approved legacy bridge closure and settlement records. Independent legacy bridge acceptance and its bound inputs pending. [Evidence Used by the New Chain](plans/m9.md#offline-status-and-nodes) | Formal freeze of source state and PreCutover |
| M9.2–M9.6, M9.8 / L02–L05, V62–V66 | `blocked` | Pin one SourceRef after legacy writes stop. Check the actual full `.l2state`, final state from `finalize`, source, baseline, and target roots, historical builds and layouts, actual state changes, and funds. Reconcile each protected account, permission, address, code item, and storage item. Reproduce at actual chain scale and obtain evidence of how high-risk signatures are classified, handled, and executed when retaining the ChainID. | Requires M9.1, the approved legacy bridge inputs, and the actual source freeze. Actual freeze, export, scale, and signature-handling evidence pending. [Differential Checks with Fixed Inputs](plans/m9.md#offline-status-and-nodes) | G-H.PreCutover |
| M9.9 / G-H.PreCutover and SC17 Initial State | `blocked` | Use the approved final Manifest to confirm both roots, target contracts, and read-only startup rejection rules. First accept the independent legacy bridge inputs and formal freeze results, then approve migration Genesis and the formal state cutover under G-H.PreCutover. | Requires the formal freeze results, independent bridge evidence and approved final Manifest. Formal root sealing and joint approval pending. [Offline Publication and Installation](plans/m9.md#offline-status-and-nodes) | Publication of the new Genesis and formal startup |

## Acceptance After Startup

**M9.10 / L06, V67, G-H.PostCutover — `blocked`.** Requires G-H.PreCutover approval and authorized M8.6 startup. Start the core from migration Genesis under [M8.6](release.md#release-gates) with the Bridge kept Disabled. Verify the first valid NORMAL, real DA, the complete proof, a specific Accepted-finalized record, cold restart, historical isolation, authorization, and fund reconciliation. Accept the new core in migration mode once G-H.PostCutover evidence is in place. Formal network evidence is pending.

## Continuity by Asset

**M9.11 / SC17, applicable G-F/G-G, and EX — `blocked`.** Requires G-H.PostCutover and the formal asset transfer and funding evidence for the applicable M8.7 scope. For each asset, verify outstanding liabilities, the actual transfer of attributable L1 assets, and backing funds. At one authenticated cut, reconcile the actual supply of all legacy representations, attributable backing, mappings, and historical layout. Verify ETH/L2ETH and native METIS solvency separately. Aggregate ERC20 balances by underlying asset. Record the pass criteria for each direction, mapping, and asset. Follow [M8.7](release.md#release-gates) to prepare the destination to receive before enabling the source to send. Actual fund transfers, asset-by-asset solvency, and activation evidence are pending. [Controlled Contract and Funding Regression Checks](plans/m9.md#historical-assets-and-sc17)

## Cutover Record

For each cutover, record the candidate version, source and target network identities, announcement and approval evidence, frozen SourceRef, target Genesis commitments, applicable gates, and their outcomes. Record approvals separately for the source state cutover, acceptance of the new core, and continuity of each asset.
