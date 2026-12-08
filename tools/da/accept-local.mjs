import { beaconPreset } from "../l1/preset.mjs";
// Pin a native replay result on the isolated development verifier, then submit as the separate Prover.
import { parseProtocolJSON, stringifyProtocolJSON } from "./protocol-json.mjs";
import { acceptedBatch, manifestType, settlementPublicValues } from "./accepted-batch.mjs";
import { publicationCover } from "./publication-cover.mjs";
import { verifyRangeHistory } from "./range-history.mjs";
import { saveTask } from "../genesis/registration-task.mjs";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import {
  createPublicClient,
  createWalletClient,
  decodeAbiParameters,
  defineChain,
  encodeAbiParameters,
  http,
  keccak256,
  parseAbiParameters,
  stringToHex,
} from "viem";
import { mnemonicToAccount } from "viem/accounts";
const [work, name, fork = name, resume] = process.argv.slice(2);
const json = (p) => parseProtocolJSON(readFileSync(p));
const load = (p) => json(join(work, p));
const { el0 } = json(process.env.METIS_L1_SOURCES ?? join(work, "sources.json"));
const route = load("route.json");
const chain = defineChain({
  id: 754157,
  name: "Settlement development",
  nativeCurrency: { name: "ETH", symbol: "ETH", decimals: 18 },
  rpcUrls: { default: { http: [el0] } },
});
const reader = createPublicClient({ chain, transport: http(el0) });
const wallet = createWalletClient({ chain, transport: http(el0) });
const account = (i) =>
  mnemonicToAccount("test test test test test test test test test test test junk", {
    addressIndex: i,
  });
const abi = (n) => json("contracts/out/" + n + ".sol/" + n + ".json").abi;
const settlement = { address: route.address, abi: abi("L1Settlement") };
const { Prepared, Parent, Post, ParentOutbox, PostOutbox } = load(name + ".inputs.json");
const m = Prepared.Manifest;
const anchor = (h, outbox) => ({
  consensusHeight: BigInt(h.H),
  consensusBlockID: h.BlockID,
  consensusStateRoot: h.ConsensusRoot,
  executionHeight: BigInt(h.E),
  executionBlockHash: h.ExecutionHash,
  executionStateRoot: h.ExecutionRoot,
  outbox: { ...outbox, count: BigInt(outbox.count) },
});
const read = (functionName, args = []) =>
  reader.readContract({ ...settlement, functionName, args });
const registration = load(
  resume === "--resume" ? name + ".checkpoint.json" : "window/settlement-" + fork + ".json",
);
await verifyRangeHistory(work, name, load(name + ".inputs.json").Facts, registration);
const checkpoint = registration.id;
const domain = (s) => keccak256(stringToHex(s));
const values = {
  network: m.networkInstanceId,
  instance: route.instance,
  address: route.address,
  profile: m.settlementProfileId,
  batch: Prepared.ID,
  replay: m.replayCommitment,
  historyCheckpointID: checkpoint,
  parent: anchor(Parent, ParentOutbox),
  post: anchor(Post, PostOutbox),
};
// On resume, latestAcceptedHeight reaching this Batch's end only ends the retries: some settlement covers the
// height. The Batch counts as accepted only if that settlement committed to it. A settlement emits the fold of
// its Batches' IDs and its transaction does not name them, so they are found among the registered Batches: the
// chain over its range that folds to its commitment.
const end = BigInt(m.endHeight);
const previous =
  resume === "--resume" && (await read("latestAcceptedHeight")) >= end
    ? await acceptedBatch({
        abi: settlement.abi,
        events: await reader.getContractEvents({
          ...settlement,
          eventName: "RangeAccepted",
          fromBlock: BigInt(route.fromBlock),
          strict: true,
        }),
        height: end,
        id: Prepared.ID,
        transaction: (hash) => reader.getTransaction({ hash }),
        manifests: (
          await reader.getContractEvents({
            ...settlement,
            eventName: "BatchRegistered",
            fromBlock: BigInt(route.fromBlock),
            strict: true,
          })
        ).map((event) => decodeAbiParameters([manifestType], event.args.manifest)[0]),
      })
    : undefined;
if (!previous) assert.deepEqual(await read("currentAnchor"), values.parent);
const anchorType = settlement.abi
  .find((v) => v.name === "acceptRange")
  .inputs.find((v) => v.name === "claim")
  .components.find((v) => v.name === "post");
// The prover submits only what the settlement cannot derive from its own state.
const claim = {
  batch: values.batch,
  replay: values.replay,
  historyCheckpointID: values.historyCheckpointID,
  post: values.post,
};
async function send(contract, signer, functionName, args) {
  const hash = await wallet.writeContract({
    ...contract,
    account: account(signer),
    functionName,
    args,
  });
  const receipt = await reader.waitForTransactionReceipt({
    hash,
    pollingInterval: 500,
    timeout: 120000,
  });
  assert.equal(receipt.status, "success");
  return receipt;
}
// The proof commits the settlement's own identity, address and current anchor, the claim, and the rollup
// configuration and program key commitments of the proof configuration it names: the one the settlement was
// initialized with. One Batch per local settlement, so batch and replay are that Batch's own values.
const configName = keccak256(stringToHex("metis_genesis_proof_config"));
// The configuration as approved: a retired one no longer reads from proofConfigs.
const approved = async (name) => {
  const [event] = await reader.getContractEvents({
    ...settlement,
    eventName: "ProofConfigApproved",
    args: { configName: name },
    fromBlock: BigInt(route.fromBlock),
    strict: true,
  });
  assert.ok(event, "proof configuration " + name + " was never approved");
  return event.args.config;
};
// What a settlement found on resume submitted.
const settled = previous && {
  configName: previous.call.args[0],
  claim: previous.claim,
};
// The settlement builds these bytes from its current anchor. For a settlement found on resume they are rebuilt
// from its own event, transaction and configuration: its block may hold another settlement before it, so the
// anchor of the block before is not always its parent.
const rebuilt = async (configName, event, claim) =>
  settlementPublicValues({
    abi: settlement.abi,
    identity: values,
    config: await approved(configName),
    event,
    claim,
  });
const publicValues = previous
  ? await rebuilt(settled.configName, previous.event, settled.claim)
  : await read("proofPublicValues", [configName, claim]);
// The rebuilt bytes are the settlement's own.
if (!previous)
  assert.equal(
    await rebuilt(configName, { args: { batch: values.batch, parent: values.parent } }, claim),
    publicValues,
  );
const proof = previous ? previous.call.args[2] : keccak256(publicValues);
if (!previous)
  await send({ address: route.rangeVerifier, abi: abi("DevelopmentProofFixtures") }, 0, "pin", [
    publicValues,
    proof,
  ]);
const publications = await reader.getContractEvents({
  ...settlement,
  eventName: "DAPublished",
  args: { batchID: Prepared.ID },
  fromBlock: BigInt(route.fromBlock),
  toBlock: "latest",
  strict: true,
});
// The settlement does not check that the Batch is registered and published: a real proof does, in the
// settlement's storage. The development verifier accepts a pinned pair, so this tool checks it in the proof's place.
assert.equal(await read("batchBlobCount", [Prepared.ID]), m.blobVersionedHashes.length);
const cover = publicationCover(m.blobVersionedHashes, publications);
assert.ok(cover, "incomplete canonical publication coverage");
for (const event of cover)
  assert.equal(await read("publications", [event.args.publicationID]), true);
// One Batch per local settlement, so batch and replay are that Batch's own values.
const receipt = previous
  ? await reader.getTransactionReceipt({ hash: previous.event.transactionHash })
  : await send(settlement, 1, "acceptRange", [configName, claim, proof]);
// The Accepted record is at the end of the settlement and commits to all its Batches. A settlement found on
// resume may hold other Batches too: then its record is not at this Batch's end and its claim is the range's.
const accepted = previous
  ? {
      height: previous.event.args.end,
      batch: previous.event.args.batch,
      post: previous.event.args.post,
    }
  : { height: end, batch: Prepared.ID, post: values.post };
if (previous && previous.ids.length === 1) {
  assert.equal(accepted.batch, Prepared.ID);
  // Its checkpoint can be another one than this Batch was prepared with.
  assert.equal(settled.claim.replay, claim.replay);
  assert.deepEqual(settled.claim.post, claim.post);
}
const [record, id] = await read("readAcceptedRecord", [accepted.height]);
assert.deepEqual(record.postAnchor, accepted.post);
const acceptedID = keccak256(
  encodeAbiParameters(
    [...parseAbiParameters("bytes32,bytes32,bytes32,bytes32,bytes32"), anchorType],
    [
      domain("METIS_ACCEPTED_V1"),
      values.network,
      values.instance,
      accepted.batch,
      values.profile,
      accepted.post,
    ],
  ),
);
assert.equal(id, acceptedID);
const block = await reader.getBlock({ blockHash: receipt.blockHash });
const authority = load("source/authority.json");
const slot =
  (block.timestamp - BigInt(authority.beaconGenesis.genesis_time)) / BigInt(authority.slotSeconds);
assert.equal(
  slot >= BigInt(beaconPreset(authority.preset).slotsPerEpoch) * BigInt(authority.gloasEpoch),
  fork === "gloas",
);
saveTask(
  join(work, name + ".accepted.json"),
  {
    acceptedID,
    publicValues,
    publications: cover.map(({ args, blockHash, transactionHash }) => ({
      ...args,
      blockHash,
      transactionHash,
    })),
    proof,
    // The checkpoint the proof committed: that of the settlement's claim, which for a settlement found on resume
    // can differ from the one this Batch was prepared with.
    checkpoint: settled ? settled.claim.historyCheckpointID : checkpoint,
    blockHash: block.hash,
    transactionHash: receipt.transactionHash,
    nonce: (await reader.getTransaction({ hash: receipt.transactionHash })).nonce,
    gasUsed: receipt.gasUsed,
    blockGasLimit: block.gasLimit,
    blobCount: m.blobVersionedHashes.length,
    publicationCount: cover.length,
    slot: String(slot),
    height: accepted.height,
  },
  stringifyProtocolJSON,
);
