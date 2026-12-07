// Settle several prepared Batches in one acceptRange call on the development verifier. accept-local.mjs settles
// one Batch per call; this is the multi-Batch settlement its --resume has to recognise.
import { batchID } from "./accepted-batch.mjs";
import { parseProtocolJSON } from "./protocol-json.mjs";
import { publicationCover } from "./publication-cover.mjs";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import {
  createPublicClient,
  createWalletClient,
  defineChain,
  encodeAbiParameters,
  http,
  keccak256,
  parseAbiParameters,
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
for (const [i, { Prepared }] of inputs.entries())
  assert.equal(batchID(settlement.abi, manifests[i]), Prepared.ID);
// The settlement commits to its Batches by the chainDigest of their IDs under BATCHES_TAG.
const tag = keccak256(stringToHex("METIS_BATCHES_V1"));
const batch = inputs
  .map(({ Prepared }) => Prepared.ID)
  .reduce((previous, next) =>
    keccak256(
      encodeAbiParameters(parseAbiParameters("bytes32,bytes32,bytes32"), [tag, previous, next]),
    ),
  );
const { Post, PostOutbox } = inputs.at(-1);
const claim = {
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
  args: [configName, batch, claim],
});
const proof = keccak256(publicValues);
await send({ address: route.rangeVerifier, abi: abi("DevelopmentProofFixtures") }, 0, "pin", [
  publicValues,
  proof,
]);
const lengths = [];
for (const [i, { Prepared }] of inputs.entries()) {
  const publications = await reader.getContractEvents({
    ...settlement,
    eventName: "DAPublished",
    args: { batchID: Prepared.ID },
    fromBlock: BigInt(route.fromBlock),
    toBlock: "latest",
    strict: true,
  });
  const cover = publicationCover(manifests[i].blobVersionedHashes, publications);
  assert.ok(cover, "incomplete canonical publication coverage");
  lengths.push(cover.map((event) => event.args.versionedHashes.length));
}
const receipt = await send(settlement, 1, "acceptRange", [
  configName,
  manifests,
  lengths,
  claim,
  proof,
]);
console.log(JSON.stringify({ transactionHash: receipt.transactionHash, batch }));
