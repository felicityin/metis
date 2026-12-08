// Settle several prepared Batches in one acceptRange call on the development verifier. accept-local.mjs settles
// one Batch per call; this is the multi-Batch settlement its --resume has to recognise. The transaction carries
// only the claim, whose batch commitment is the fold of the BatchIDs.
import { batchID, foldBatch } from "./accepted-batch.mjs";
import { parseProtocolJSON } from "./protocol-json.mjs";
import { publicationCover } from "./publication-cover.mjs";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import {
  createPublicClient,
  createWalletClient,
  defineChain,
  http,
  keccak256,
  stringToHex,
} from "viem";
import { mnemonicToAccount } from "viem/accounts";
const [work, ...names] = process.argv.slice(2);
assert(names.length > 1, "usage: accept-batches-local.mjs <work> <name> <name>...");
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
const inputs = names.map((name) => load(name + ".inputs.json"));
const manifests = inputs.map(({ Prepared }) => Prepared.Manifest);
for (const [i, { Prepared }] of inputs.entries()) assert.equal(batchID(manifests[i]), Prepared.ID);
// The settlement commits to its Batches by the chainDigest of their IDs under BATCHES_TAG.
const batch = inputs.map(({ Prepared }) => Prepared.ID).reduce(foldBatch, undefined);
const { Post, PostOutbox } = inputs.at(-1);
const claim = {
  batch,
  // The development verifier accepts pinned pairs, so the range's replay commitment is a placeholder.
  replay: keccak256(stringToHex("Metis.Dev.RangeReplay")),
  historyCheckpointID: load(names.at(-1) + ".checkpoint.json").id,
  post: {
    consensusHeight: BigInt(Post.H),
    consensusBlockID: Post.BlockID,
    consensusStateRoot: Post.ConsensusRoot,
    executionHeight: BigInt(Post.E),
    executionBlockHash: Post.ExecutionHash,
    executionStateRoot: Post.ExecutionRoot,
    outbox: { ...PostOutbox, count: BigInt(PostOutbox.count) },
  },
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
const configName = keccak256(stringToHex("metis_genesis_proof_config"));
const publicValues = await reader.readContract({
  ...settlement,
  functionName: "proofPublicValues",
  args: [configName, claim],
});
const proof = keccak256(publicValues);
await send({ address: route.rangeVerifier, abi: abi("DevelopmentProofFixtures") }, 0, "pin", [
  publicValues,
  proof,
]);
// The settlement does not check that the Batches are registered and published: a real proof does, in the
// settlement's storage. The development verifier accepts a pinned pair, so this tool checks it in the proof's place.
const read = (functionName, args) => reader.readContract({ ...settlement, functionName, args });
for (const [i, { Prepared }] of inputs.entries()) {
  const publications = await reader.getContractEvents({
    ...settlement,
    eventName: "DAPublished",
    args: { batchID: Prepared.ID },
    fromBlock: BigInt(route.fromBlock),
    toBlock: "latest",
    strict: true,
  });
  assert.equal(
    await read("batchBlobCount", [Prepared.ID]),
    manifests[i].blobVersionedHashes.length,
  );
  const cover = publicationCover(manifests[i].blobVersionedHashes, publications);
  assert.ok(cover, "incomplete canonical publication coverage");
  for (const event of cover)
    assert.equal(await read("publications", [event.args.publicationID]), true);
}
const receipt = await send(settlement, 1, "acceptRange", [configName, claim, proof]);
console.log(JSON.stringify({ transactionHash: receipt.transactionHash, batch }));
