// Decide from L1 whether a Batch was accepted. latestAcceptedHeight reaching a Batch's end height only says that
// some settlement covers that height, so retrying is over. Whether it was this Batch is read from the settlement
// transaction itself: a settlement names every Batch it accepts by its manifest.
import { decodeFunctionData, encodeAbiParameters, keccak256, stringToHex } from "viem";

const acceptRange = (abi) => abi.find((v) => v.type === "function" && v.name === "acceptRange");

// BatchID of a manifest, as `batchId` in BatchManifest.sol.
export function batchID(abi, manifest) {
  const manifests = acceptRange(abi).inputs.find((v) => v.name === "manifests");
  return keccak256(
    encodeAbiParameters(
      [{ type: "bytes32" }, { type: "tuple", components: manifests.components }],
      [keccak256(stringToHex("METIS_BATCH_V1")), manifest],
    ),
  );
}

// The RangeAccepted event whose interval contains `height`, if any. Accepted intervals do not overlap.
export function coveringSettlement(events, height) {
  const covering = events.filter(({ args }) => args.start <= height && height <= args.end);
  if (covering.length > 1) throw new Error(`several settlements cover height ${height}`);
  return covering[0];
}

// The settlement that accepted Batch `id`, whose last height is `height`:
//   - undefined when no settlement covers `height` yet, so the Batch can still be submitted;
//   - { event, call, index } when the covering settlement names the Batch, at `index` of its manifests;
//   - an error when the covering settlement accepted other Batches at that height. Retrying cannot succeed and
//     the Batch must not be reported as accepted.
// `events` are the settlement's RangeAccepted events and `transaction(hash)` returns the transaction of one.
export async function acceptedBatch({ abi, events, height, id, transaction }) {
  const event = coveringSettlement(events, height);
  if (!event) return undefined;
  const { input } = await transaction(event.transactionHash);
  const call = decodeFunctionData({ abi, data: input });
  if (call.functionName !== "acceptRange")
    throw new Error(`settlement ${event.transactionHash} is not a direct acceptRange call`);
  const manifests = call.args[acceptRange(abi).inputs.findIndex((v) => v.name === "manifests")];
  const index = manifests.findIndex((manifest) => batchID(abi, manifest) === id);
  if (index < 0)
    throw new Error(
      `height ${height} was settled by ${event.transactionHash} without Batch ${id}: another Batch was accepted there`,
    );
  return { event, call, index };
}

// The public values the proof of a settlement committed, `abi.encode(SettlementProofValues)` of
// SettlementRange.sol, rebuilt from that settlement alone: its RangeAccepted `event`, the `claim` of its
// transaction and the proof `config` it named, as approved. `identity` is the settlement's network, instance and
// profile. The parent is the event's, not the settlement's anchor at an earlier block: a block can hold two
// settlements, and the second one's parent is the first one's post-anchor.
export function settlementPublicValues({ abi, identity, config, event, claim }) {
  const word = { type: "bytes32" };
  const anchor = acceptRange(abi)
    .inputs.find((v) => v.name === "claim")
    .components.find((v) => v.name === "post");
  return encodeAbiParameters(
    [
      {
        type: "tuple",
        components: [...Array(9).fill(word), { ...anchor, name: "" }, { ...anchor, name: "" }],
      },
    ],
    [
      [
        identity.network,
        identity.instance,
        identity.profile,
        event.args.batch,
        claim.replay,
        claim.historyCheckpointID,
        config.rollupConfigHash,
        config.rangeVkeyCommitment,
        config.daVkeyCommitment,
        event.args.parent,
        claim.post,
      ],
    ],
  );
}
