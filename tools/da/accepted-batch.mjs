// Decide from L1 whether a Batch was accepted. latestAcceptedHeight reaching a Batch's end height only says that
// some settlement covers that height, so retrying is over. Whether it was this Batch is read from L1: a
// settlement commits to its Batches by the fold of their IDs, and the Batches themselves are the registered ones
// (BatchRegistered) that chain over its interval to that fold. The settlement transaction no longer names them.
import {
  decodeFunctionData,
  encodeAbiParameters,
  keccak256,
  parseAbiParameters,
  stringToHex,
} from "viem";

const acceptRange = (abi) => abi.find((v) => v.type === "function" && v.name === "acceptRange");
const claimType = (abi) => acceptRange(abi).inputs.find((v) => v.name === "claim");

// BatchManifest of BatchManifest.sol.
export const manifestType = parseAbiParameters(
  "(bytes32 networkInstanceId, bytes32 settlementProfileId, bytes32 sourceProtocolProfileId, uint32 daCodecVersion, uint64 startHeight, uint64 endHeight, bytes32 parentBlockId, bytes32 lastBlockId, bytes32 replayCommitment, uint64 encodedLength, bytes32[] blobVersionedHashes)",
)[0];

// BatchID of a manifest, as `batchId` in BatchManifest.sol.
export function batchID(manifest) {
  return keccak256(
    encodeAbiParameters(
      [{ type: "bytes32" }, manifestType],
      [keccak256(stringToHex("METIS_BATCH_V1")), manifest],
    ),
  );
}

// Extend the commitment to the preceding Batches by the next BatchID, as `chainDigest` under BATCHES_TAG in
// SettlementRange.sol. The first BatchID is used as-is.
export function foldBatch(previous, next) {
  if (previous === undefined) return next;
  return keccak256(
    encodeAbiParameters(parseAbiParameters("bytes32,bytes32,bytes32"), [
      keccak256(stringToHex("METIS_BATCHES_V1")),
      previous,
      next,
    ]),
  );
}

// The RangeAccepted event whose interval contains `height`, if any. Accepted intervals do not overlap.
export function coveringSettlement(events, height) {
  const covering = events.filter(({ args }) => args.start <= height && height <= args.end);
  if (covering.length > 1) throw new Error(`several settlements cover height ${height}`);
  return covering[0];
}

// The IDs of the Batches a settlement accepted, in height order: the registered manifests that chain from the
// first to the last height of its RangeAccepted `event`, each on the last block of the one before, and fold to the
// event's batch commitment. Several Batches can be registered at one height; the commitment selects among them.
// Undefined when no registered chain folds to it.
export function settledBatches(event, manifests) {
  const { start, end, batch } = event.args;
  const from = (height, parent, folded) => {
    for (const manifest of manifests) {
      if (manifest.startHeight !== height || manifest.endHeight > end) continue;
      if (parent !== undefined && manifest.parentBlockId !== parent) continue;
      const id = batchID(manifest);
      const next = foldBatch(folded, id);
      if (manifest.endHeight === end) {
        if (next === batch) return [id];
        continue;
      }
      const rest = from(manifest.endHeight + 1n, manifest.lastBlockId, next);
      if (rest) return [id, ...rest];
    }
    return undefined;
  };
  return from(start, undefined, undefined);
}

// The settlement that accepted Batch `id`, whose last height is `height`:
//   - undefined when no settlement covers `height` yet, so the Batch can still be submitted;
//   - { event, call, claim, ids, index } when the covering settlement accepted the Batch, at `index` of its
//     Batches `ids`;
//   - an error when the covering settlement accepted other Batches at that height. Retrying cannot succeed and
//     the Batch must not be reported as accepted.
// `events` are the settlement's RangeAccepted events, `transaction(hash)` returns the transaction of one, and
// `manifests` are the manifests of its BatchRegistered events.
export async function acceptedBatch({ abi, events, height, id, transaction, manifests }) {
  const event = coveringSettlement(events, height);
  if (!event) return undefined;
  const { input } = await transaction(event.transactionHash);
  const call = decodeFunctionData({ abi, data: input });
  if (call.functionName !== "acceptRange")
    throw new Error(`settlement ${event.transactionHash} is not a direct acceptRange call`);
  const claim = call.args[acceptRange(abi).inputs.findIndex((v) => v.name === "claim")];
  if (claim.batch !== event.args.batch)
    throw new Error(`settlement ${event.transactionHash} claims another batch commitment`);
  const ids = settledBatches(event, manifests);
  if (!ids)
    throw new Error(
      `no registered Batches chain over the range of settlement ${event.transactionHash} to its commitment`,
    );
  const index = ids.indexOf(id);
  if (index < 0)
    throw new Error(
      `height ${height} was settled by ${event.transactionHash} without Batch ${id}: another Batch was accepted there`,
    );
  return { event, call, claim, ids, index };
}

// The public values the proof of a settlement committed, `abi.encode(SettlementProofValues)` of
// SettlementRange.sol, rebuilt from that settlement alone: its RangeAccepted `event`, the `claim` of its
// transaction and the proof `config` it named, as approved. `identity` is the settlement's network, instance,
// address and profile. The parent is the event's, not the settlement's anchor at an earlier block: a block can
// hold two settlements, and the second one's parent is the first one's post-anchor.
export function settlementPublicValues({ abi, identity, config, event, claim }) {
  const word = { type: "bytes32" };
  const anchor = {
    ...claimType(abi).components.find((v) => v.name === "post"),
    name: "",
  };
  return encodeAbiParameters(
    [
      {
        type: "tuple",
        components: [word, word, { type: "address" }, ...Array(7).fill(word), anchor, anchor],
      },
    ],
    [
      [
        identity.network,
        identity.instance,
        identity.address,
        identity.profile,
        claim.batch,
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
