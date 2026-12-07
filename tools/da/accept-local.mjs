import { beaconPreset } from "../l1/preset.mjs";
// Pin a native replay result on the isolated development verifier, then submit as the separate Prover.
import { parseProtocolJSON, stringifyProtocolJSON } from "./protocol-json.mjs";
import { publicationCover } from "./publication-cover.mjs";
import { verifyRangeHistory } from "./range-history.mjs";
import { saveTask } from "../genesis/registration-task.mjs";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import {
  createPublicClient,
  createWalletClient,
  defineChain,
  decodeFunctionData,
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
  profile: m.settlementProfileId,
  batch: Prepared.ID,
  replay: m.replayCommitment,
  historyCheckpointID: checkpoint,
  parent: anchor(Parent, ParentOutbox),
  post: anchor(Post, PostOutbox),
};
const previous =
  resume === "--resume"
    ? await reader.getContractEvents({
        ...settlement,
        eventName: "RangeAccepted",
        args: { batch: Prepared.ID },
        fromBlock: BigInt(route.fromBlock),
        strict: true,
      })
    : [];
assert(previous.length <= 1);
if (!previous.length) assert.deepEqual(await read("currentAnchor"), values.parent);
const types = settlement.abi.find((v) => v.name === "acceptRange").inputs;
// The prover submits only what the settlement cannot derive from its own state.
const claim = {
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
// The proof commits the settlement's own identity and current anchor, the Batch, the claim, and the rollup
// configuration and program key commitments of the proof configuration it names: the one the settlement was
// initialized with. One Batch per local settlement, so batch and replay are that Batch's own values.
const configName = keccak256(stringToHex("metis_genesis_proof_config"));
// The settlement builds these bytes from its current anchor, so they are only read before it accepts the range.
const publicValues = previous.length
  ? null
  : await read("proofPublicValues", [configName, values.batch, claim]);
const proof = previous.length ? null : keccak256(publicValues);
if (!previous.length)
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
const cover = publicationCover(m.blobVersionedHashes, publications);
assert.ok(cover, "incomplete canonical publication coverage");
// One Batch per local settlement, so batch and replay are that Batch's own values.
const receipt = previous.length
  ? await reader.getTransactionReceipt({ hash: previous[0].transactionHash })
  : await send(settlement, 1, "acceptRange", [
      configName,
      [m],
      [cover.map((event) => event.args.versionedHashes.length)],
      claim,
      proof,
    ]);
if (previous.length) {
  const included = await reader.getTransaction({ hash: receipt.transactionHash });
  const call = decodeFunctionData({ abi: settlement.abi, data: included.input });
  assert.equal(call.functionName, "acceptRange");
  assert.equal(
    encodeAbiParameters([types[3]], [call.args[3]]),
    encodeAbiParameters([types[3]], [claim]),
  );
}
const [record, id] = await read("readAcceptedRecord", [m.endHeight]);
assert.deepEqual(record.postAnchor, values.post);
const acceptedID = keccak256(
  encodeAbiParameters(
    [...parseAbiParameters("bytes32,bytes32,bytes32,bytes32,bytes32"), types[3].components.at(-1)],
    [
      domain("METIS_ACCEPTED_V1"),
      values.network,
      values.instance,
      Prepared.ID,
      values.profile,
      values.post,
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
    checkpoint,
    blockHash: block.hash,
    transactionHash: receipt.transactionHash,
    nonce: (await reader.getTransaction({ hash: receipt.transactionHash })).nonce,
    gasUsed: receipt.gasUsed,
    blockGasLimit: block.gasLimit,
    blobCount: m.blobVersionedHashes.length,
    publicationCount: cover.length,
    slot: String(slot),
    height: m.endHeight,
  },
  stringifyProtocolJSON,
);
