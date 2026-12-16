// The settlement's batchCommitment of ordered Batch IDs: the hash of the domain, the number of the IDs and the
// IDs, each one word. It is the ID of no Batch, also for one Batch.
import assert from "node:assert/strict";
import { encodeAbiParameters, keccak256, parseAbiParameters, stringToHex } from "viem";

export function batchCommitment(ids) {
  assert(ids.length > 0);
  return keccak256(
    encodeAbiParameters(parseAbiParameters("bytes32,uint256,bytes32[" + ids.length + "]"), [
      keccak256(stringToHex("METIS_BATCHES_V2")),
      BigInt(ids.length),
      ids,
    ]),
  );
}
