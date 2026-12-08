import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import test from "node:test";
import { decodeAbiParameters, encodeAbiParameters, encodeFunctionData, toHex } from "viem";
import {
  acceptedBatch,
  batchID,
  coveringSettlement,
  foldBatch,
  manifestType,
  settledBatches,
  settlementPublicValues,
} from "./accepted-batch.mjs";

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
// A chain of settlements, each a transaction accepting the given manifests, and every manifest ever registered.
function chain(settlements, others = []) {
  const transactions = new Map();
  const events = settlements.map((manifests, i) => {
    const transactionHash = word(1000 + i);
    const start = manifests[0].startHeight;
    const end = manifests.at(-1).endHeight;
    const batch = manifests.map(batchID).reduce(foldBatch, undefined);
    transactions.set(transactionHash, {
      input: encodeFunctionData({
        abi,
        functionName: "acceptRange",
        args: [
          word(7),
          {
            batch,
            replay: word(8),
            historyCheckpointID: word(9),
            post: anchor(end),
          },
          "0x",
        ],
      }),
    });
    return { transactionHash, args: { start, end, batch } };
  });
  return {
    events,
    transaction: async (hash) => transactions.get(hash),
    manifests: [...others, ...settlements.flat()],
  };
}
// Consecutive manifests, each on the last block of the one before.
function linked(...manifests) {
  for (let i = 1; i < manifests.length; i++)
    manifests[i].parentBlockId = manifests[i - 1].lastBlockId;
  return manifests;
}

test("BatchID is batchId of BatchManifest.sol", () => {
  // The manifest and ID of spec/testvectors/da/accepted-range.json.
  const vector = JSON.parse(
    readFileSync(new URL("../../spec/testvectors/da/accepted-range.json", import.meta.url)),
  );
  const [m] = decodeAbiParameters([manifestType], vector.manifest);
  assert.equal(batchID(m), vector.batchID);
});

test("a Batch is accepted only by a settlement that committed to it", async () => {
  const a = manifest(1n, 2n);
  const [b, c, d] = linked(manifest(3n, 5n), manifest(6n, 6n), manifest(7n, 9n));
  // Registered and never settled: a fork of c with the same heights and parent, and a Batch ending inside d.
  const fork = { ...manifest(6n, 6n, 1), parentBlockId: c.parentBlockId };
  const inside = { ...manifest(7n, 8n), parentBlockId: d.parentBlockId };
  // One settlement of a alone, then one of b, c and d together.
  const l1 = chain([[a], [b, c, d]], [fork, inside]);
  const find = (m, id = batchID(m)) => acceptedBatch({ abi, ...l1, height: m.endHeight, id });

  // Alone, in the middle of a multi-Batch settlement and at its end.
  assert.equal((await find(a)).event, l1.events[0]);
  assert.deepEqual((await find(a)).ids, [batchID(a)]);
  assert.deepEqual([(await find(b)).event, (await find(b)).index], [l1.events[1], 0]);
  assert.deepEqual([(await find(c)).event, (await find(c)).index], [l1.events[1], 1]);
  assert.deepEqual([(await find(d)).event, (await find(d)).index], [l1.events[1], 2]);
  assert.deepEqual((await find(c)).ids, [b, c, d].map(batchID));
  assert.equal((await find(c)).claim.batch, l1.events[1].args.batch);

  // Nothing covers the height yet: the Batch can still be submitted.
  assert.equal(await find(manifest(10n, 12n)), undefined);

  // The height is covered, so latestAcceptedHeight >= endHeight holds, but by another Batch.
  await assert.rejects(find(fork), /another Batch was accepted there/);
  await assert.rejects(find(inside), /another Batch was accepted there/);
});

test("the Batches of a settlement are the registered chain that folds to its commitment", () => {
  const [b, c, d] = linked(manifest(3n, 5n), manifest(6n, 6n), manifest(7n, 9n));
  const fork = { ...manifest(6n, 6n, 1), parentBlockId: c.parentBlockId };
  // d does not build on the fork, so only one chain reaches the end; with a d on each, the commitment decides.
  const onFork = { ...manifest(7n, 9n, 1), parentBlockId: fork.lastBlockId };
  const event = (...manifests) => ({
    args: {
      start: 3n,
      end: 9n,
      batch: manifests.map(batchID).reduce(foldBatch, undefined),
    },
  });
  const registered = [fork, onFork, d, c, b];
  assert.deepEqual(settledBatches(event(b, c, d), registered), [b, c, d].map(batchID));
  assert.deepEqual(
    settledBatches(event(b, fork, onFork), registered),
    [b, fork, onFork].map(batchID),
  );
  // A single Batch commits to its own ID.
  assert.equal(foldBatch(undefined, batchID(b)), batchID(b));
  assert.deepEqual(
    settledBatches({ args: { start: 3n, end: 5n, batch: batchID(b) } }, registered),
    [batchID(b)],
  );
  // No chain: a Batch missing, Batches that do not link, or another commitment.
  assert.equal(settledBatches(event(b, c, d), [b, d]), undefined);
  assert.equal(settledBatches(event(b, c, d), [b, c, onFork]), undefined);
  assert.equal(
    settledBatches({ args: { start: 3n, end: 9n, batch: word(1) } }, registered),
    undefined,
  );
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
    acceptedBatch({ abi, ...l1, transaction, height: 2n, id: batchID(a) }),
    /not a direct acceptRange call/,
  );
});

test("a settlement whose Batches are not registered is not read", async () => {
  const a = manifest(1n, 2n);
  const l1 = chain([[a]]);
  await assert.rejects(
    acceptedBatch({ abi, ...l1, manifests: [], height: 2n, id: batchID(a) }),
    /no registered Batches chain over the range/,
  );
});

test("public values are rebuilt from the settlement's own event and claim", () => {
  const acceptRangeAnchor = [
    abi
      .find((v) => v.type === "function" && v.name === "acceptRange")
      .inputs.find((v) => v.name === "claim")
      .components.find((v) => v.name === "post"),
  ];
  const address = "0x00000000000000000000000000000000000000aa";
  const identity = {
    network: word(1),
    instance: word(2),
    address,
    profile: word(3),
  };
  const config = {
    rollupConfigHash: word(4),
    rangeVkeyCommitment: word(5),
    daVkeyCommitment: word(6),
  };
  const claim = {
    batch: word(7),
    replay: word(8),
    historyCheckpointID: word(9),
    post: anchor(5n),
  };
  const event = { args: { batch: word(7), parent: anchor(2n) } };
  const encoded = settlementPublicValues({
    abi,
    identity,
    config,
    event,
    claim,
  });
  const words = (hex) =>
    hex
      .slice(2)
      .match(/.{64}/g)
      .map((w) => "0x" + w);
  const anchorWords = (a) => words(encodeAbiParameters(acceptRangeAnchor, [a]));
  assert.deepEqual(words(encoded), [
    ...[1, 2, 0xaa, 3, 7, 8, 9, 4, 5, 6].map(word),
    ...anchorWords(event.args.parent),
    ...anchorWords(claim.post),
  ]);
  // Two settlements in one block: the second one's parent is the first one's post-anchor, which the state of
  // the block before does not hold.
  const second = { args: { batch: word(7), parent: claim.post } };
  assert.notEqual(settlementPublicValues({ abi, identity, config, event: second, claim }), encoded);
});
