// Independent public-network identity for the development profile.
import { readFileSync } from "node:fs";
import { privateKeyToAccount } from "viem/accounts";
import { emit, keccak, uintLE, readVector } from "./reference.mjs";

const { Instance: instance, ChainID: chainId } = JSON.parse(
  readFileSync("spec/genesis/manifest.json"),
);
const genesis = JSON.parse(readFileSync("spec/genesis/commitments.json"));
const signer = privateKeyToAccount("0x" + "3".padStart(64, "0"));
const envelope = await signer.signTransaction({
  chainId,
  nonce: 1,
  type: "eip1559",
  gas: 5000000n,
  maxPriorityFeePerGas: 6n,
  maxFeePerGas: 3000000000n,
  value: 17n,
  to: "0x0000000000000000000000000000000000001234",
});
const raw = Buffer.from(envelope.slice(2), "hex");
const topic =
  "/metis/" +
  [instance, genesis.GenesisBlockID, genesis.ExecutionBlockHash].map((x) => x.slice(2)).join("/") +
  "/dev/1/public/tx/1";
const domain = Buffer.alloc(32);
domain.write("METIS_GOSSIP_MESSAGE");
const notice = readVector("recovery_notice.json").valid[0].fields;
const auction = "0x" + Buffer.from(notice.AuctionId).toString("hex");
const selection = "0x" + Buffer.from(notice.SelectionId).toString("hex");
const ref = Buffer.concat([
  uintLE(notice.H, 8),
  Buffer.from(notice.AuctionId),
  Buffer.from(notice.SelectionId),
  uintLE(notice.RecoveryRound, 8),
]);
const recoveryRoot = readVector("decision_recovery.json").valid.find(
  (v) => v.name === "first",
).root;
const inventory = Buffer.concat([Buffer.from(recoveryRoot, "hex"), uintLE(36, 4), ref]);
const auctionTopic = topic.replace("/tx/1", "/auction/1");
function messageID(name, data) {
  return (
    "0x" +
    keccak(
      Buffer.concat([
        domain,
        Buffer.from(instance.slice(2), "hex"),
        uintLE(Buffer.byteLength(name), 4),
        Buffer.from(name),
        data,
      ]),
    )
  );
}
// Header page starts at H1. Only the first and last witnesses remain.
const served = [1, 16];
const mask = served.reduce((bits, height) => bits | (1 << (height - 1)), 0);
emit({
  historyPage: {
    start: 1,
    count: 16,
    retained: served,
    witnessMaskSSZ: "0x" + uintLE(mask, 2).toString("hex"),
  },
  instance,
  topic,
  envelope,
  transactionHash: "0x" + keccak(raw),
  messageID: messageID(topic, raw),
  active: {
    height: notice.H,
    auction,
    selection,
    round: notice.RecoveryRound,
    ssz: "0x" + ref.toString("hex"),
    recoveryRoot: "0x" + recoveryRoot,
    inventorySSZ: "0x" + inventory.toString("hex"),
    topic: auctionTopic,
    messageID: messageID(auctionTopic, ref),
  },
});
