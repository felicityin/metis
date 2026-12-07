import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { decodeAbiParameters, encodeFunctionData, toHex } from "viem";
import { acceptedBatch, batchID, coveringSettlement } from "./accepted-batch.mjs";

const { abi } = JSON.parse(
  readFileSync(new URL("../../contracts/out/L1Settlement.sol/L1Settlement.json", import.meta.url)),
);
const word = (n) => toHex(n, { size: 32 });
const manifest = (startHeight, endHeight, salt = 0) => ({
  networkInstanceId: word(1),
  settlementProfileId: word(2),
  sourceProtocolProfileId: word(3),
  daCodecVersion: 1,
  startHeight,
  endHeight,
  parentBlockId: word(100n + startHeight),
  lastBlockId: word(200n + endHeight + BigInt(salt)),
  replayCommitment: word(300n + endHeight),
  encodedLength: 1n,
  blobVersionedHashes: [word(400n + endHeight)],
});
const anchor = (h) => ({
  consensusHeight: h,
  consensusBlockID: word(h),
  consensusStateRoot: word(h),
  executionHeight: h,
  executionBlockHash: word(h),
  executionStateRoot: word(h),
  outbox: { present: false, identity: word(0), root: word(0), count: 0n },
});
function decodeManifest(encoded) {
  const manifests = abi
    .find((v) => v.type === "function" && v.name === "acceptRange")
    .inputs.find((v) => v.name === "manifests");
  return decodeAbiParameters([{ type: "tuple", components: manifests.components }], encoded);
}
// A chain of settlements, each a transaction accepting the given manifests.
function chain(settlements) {
  const transactions = new Map();
  const events = settlements.map((manifests, i) => {
    const transactionHash = word(1000 + i);
    const start = manifests[0].startHeight;
    const end = manifests.at(-1).endHeight;
    transactions.set(transactionHash, {
      input: encodeFunctionData({
        abi,
        functionName: "acceptRange",
        args: [
          word(7),
          manifests,
          manifests.map(() => [1]),
          { replay: word(8), historyCheckpointID: word(9), post: anchor(end) },
          "0x",
        ],
      }),
    });
    return { transactionHash, args: { start, end } };
  });
  return { events, transaction: async (hash) => transactions.get(hash) };
}

test("BatchID is batchId of BatchManifest.sol", () => {
  // The manifest and ID of spec/testvectors/da/accepted-range.json.
  const vector = JSON.parse(
    readFileSync(new URL("../../spec/testvectors/da/accepted-range.json", import.meta.url)),
  );
  const [m] = decodeManifest(vector.manifest);
  assert.equal(batchID(abi, m), vector.batchID);
});

test("a Batch is accepted only by a settlement that names it", async () => {
  const a = manifest(1n, 2n);
  const b = manifest(3n, 5n);
  const c = manifest(6n, 6n);
  const d = manifest(7n, 9n);
  // One settlement of a alone, then one of b, c and d together.
  const l1 = chain([[a], [b, c, d]]);
  const find = (m, id = batchID(abi, m)) => acceptedBatch({ abi, ...l1, height: m.endHeight, id });

  // Alone, in the middle of a multi-Batch settlement and at its end.
  assert.equal((await find(a)).event, l1.events[0]);
  assert.deepEqual([(await find(b)).event, (await find(b)).index], [l1.events[1], 0]);
  assert.deepEqual([(await find(c)).event, (await find(c)).index], [l1.events[1], 1]);
  assert.deepEqual([(await find(d)).event, (await find(d)).index], [l1.events[1], 2]);

  // Nothing covers the height yet: the Batch can still be submitted.
  assert.equal(await find(manifest(10n, 12n)), undefined);

  // The height is covered, so latestAcceptedHeight >= endHeight holds, but by another Batch: a fork of c with
  // the same heights, and a Batch whose end height is inside d.
  await assert.rejects(find(manifest(6n, 6n, 1)), /another Batch was accepted there/);
  await assert.rejects(find(manifest(7n, 8n)), /another Batch was accepted there/);
});

test("the covering settlement is the one whose interval contains the height", () => {
  const events = [{ args: { start: 1n, end: 2n } }, { args: { start: 3n, end: 9n } }];
  assert.equal(coveringSettlement(events, 2n), events[0]);
  assert.equal(coveringSettlement(events, 3n), events[1]);
  assert.equal(coveringSettlement(events, 9n), events[1]);
  assert.equal(coveringSettlement(events, 10n), undefined);
  assert.throws(() => coveringSettlement([...events, events[1]], 5n), /several settlements/);
});

test("a settlement through another contract is not read as a direct call", async () => {
  const a = manifest(1n, 2n);
  const l1 = chain([[a]]);
  const transaction = async () => ({
    input: encodeFunctionData({
      abi,
      functionName: "setProver",
      args: [word(1).slice(0, 42), true],
    }),
  });
  await assert.rejects(
    acceptedBatch({ abi, events: l1.events, transaction, height: 2n, id: batchID(abi, a) }),
    /not a direct acceptRange call/,
  );
});
