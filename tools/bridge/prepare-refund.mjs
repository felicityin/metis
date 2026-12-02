// Build a permissionless source refund using the specific target finality opening.
import { readFileSync } from "node:fs";
import { execFileSync } from "node:child_process";
import assert from "node:assert/strict";
import {
  createPublicClient,
  decodeAbiParameters,
  decodeFunctionResult,
  encodeAbiParameters,
  encodeFunctionData,
  http,
  isHash,
  keccak256,
  parseAbiParameters,
  stringToHex,
  toHex,
} from "viem";
import { implementationSlot } from "../da/accepted-layout.mjs";

const [routePath, direction, messageID, anchor, arg5, arg6] = process.argv.slice(2);
const inbound = direction === "e2m";
const acceptedID = inbound ? arg5 : undefined;
const indexDir = inbound ? arg6 : arg5;
if (
  !routePath ||
  !(inbound || direction === "m2e") ||
  !isHash(messageID) ||
  (inbound ? !/^\d+$/.test(anchor) || !isHash(acceptedID) : !isHash(anchor))
)
  throw Error(
    "usage: prepare-refund.mjs ROUTE e2m MESSAGE_ID HEIGHT ACCEPTED_ID | ROUTE m2e MESSAGE_ID ORIGIN_ID",
  );
const cfg = JSON.parse(readFileSync(routePath));
const system = JSON.parse(
  readFileSync(new URL("../../genesis/profile.json", import.meta.url)),
).SystemAddresses;
const abi = (name) =>
  JSON.parse(readFileSync(new URL(`../../contracts/out/${name}.sol/${name}.json`, import.meta.url)))
    .abi;
const l1 = createPublicClient({ transport: http(cfg.l1RPC) });
const l2 = createPublicClient({ transport: http(cfg.l2RPC) });
const source = inbound ? l1 : l2,
  target = inbound ? l2 : l1;
const sourceDispatcher = inbound ? cfg.l1Dispatcher : system.L2BridgeDispatcher;
const targetDispatcher = inbound ? system.L2BridgeDispatcher : cfg.l1Dispatcher;
const sourceABI = abi(inbound ? "L1BridgeDispatcher" : "L2BridgeDispatcher");
const targetABI = abi(inbound ? "L2BridgeDispatcher" : "L1BridgeDispatcher");
const head = await source.getBlock();
const fixed = { blockHash: head.hash, requireCanonical: true };
async function at(address, abi, functionName, args) {
  const data = encodeFunctionData({ abi, functionName, args });
  const raw = await source.request({ method: "eth_call", params: [{ to: address, data }, fixed] });
  return decodeFunctionResult({ abi, functionName, data: raw });
}
if (await at(sourceDispatcher, sourceABI, "refundPaid", [messageID])) {
  console.log(JSON.stringify({ status: "paid", messageID }));
} else {
  let hash, stateRoot, sourceArgs;
  if (inbound) {
    if (
      !(await at(cfg.finality, abi("L1AcceptedFinalityVerifier"), "isAcceptedFinalized", [
        acceptedID,
      ]))
    )
      throw Error("Accepted finality missing");
    const [record, id] = await at(cfg.settlement, abi("L1Settlement"), "readAcceptedRecord", [
      BigInt(anchor),
    ]);
    assert.equal(id, acceptedID);
    hash = record.postAnchor.executionBlockHash;
    stateRoot = record.postAnchor.executionStateRoot;
    sourceArgs = [BigInt(anchor), acceptedID];
  } else {
    const origin = await at(system.L1Origin, abi("L1Origin"), "getOrigin", [anchor]);
    hash = origin.blockHash;
    stateRoot = origin.stateRoot;
    sourceArgs = [anchor];
  }
  const historical = await target.getBlock({ blockHash: hash });
  assert.equal(historical.stateRoot, stateRoot);
  const event = (abi, name) => abi.find((x) => x.type === "event" && x.name === name);
  async function find(client, address, event, args, from, to) {
    for (let end = to; end >= from;) {
      const start = end - from >= 1023n ? end - 1023n : from;
      const logs = await client.getLogs({
        address,
        event,
        args,
        fromBlock: start,
        toBlock: end,
        strict: true,
      });
      if (logs.length) {
        assert.equal(logs.length, 1);
        return logs[0].args;
      }
      end = start - 1n;
    }
  }
  let endow, message;
  if (indexDir) {
    const candidate = JSON.parse(
      execFileSync(
        "go",
        [
          "run",
          "./cmd/metis-executor",
          "refund-candidate",
          "--datadir",
          indexDir,
          "--message-id",
          messageID,
        ],
        { encoding: "utf8" },
      ),
    );
    assert.equal(candidate.messageID, messageID);
    assert.equal(candidate.dispatcher.toLowerCase(), targetDispatcher.toLowerCase());
    if (BigInt(candidate.targetNumber) <= historical.number) {
      const [entitlement] = decodeAbiParameters(
        [event(targetABI, "RefundEntitlementCreated").inputs[1]],
        candidate.eventData,
      );
      endow = { entitlement };
      message = { envelope: candidate.envelope };
    }
  } else {
    endow = await find(
      target,
      targetDispatcher,
      event(targetABI, "RefundEntitlementCreated"),
      { id: messageID },
      BigInt(inbound ? (cfg.l2GenesisBlock ?? 0) : (cfg.l1DispatcherFromBlock ?? 0)),
      historical.number,
    );
    if (endow)
      message = await find(
        source,
        inbound ? cfg.l1Hub : system.L2Outbox,
        event(abi(inbound ? "L1BridgeHub" : "L2Outbox"), "MessageAppended"),
        { messageID },
        BigInt(inbound ? (cfg.l1HubFromBlock ?? 0) : (cfg.l2GenesisBlock ?? 0)),
        head.number,
      );
  }
  if (!endow) {
    console.log(JSON.stringify({ status: "no-entitlement-at-anchor", messageID }));
  } else {
    assert(message, "missing original Envelope");
    const entitlement = endow.entitlement;
    assert.equal(entitlement.messageID, messageID);
    const keys = ["MESSAGE_OUTCOME_SLOT", "REFUND_ENTITLEMENT_SLOT"].map((name) =>
      keccak256(
        encodeAbiParameters(parseAbiParameters("bytes32,bytes32"), [
          keccak256(stringToHex("METIS_" + name + "_V1")),
          messageID,
        ]),
      ),
    );
    const get = (address, slots) =>
      target.request({
        method: "eth_getProof",
        params: [address, slots, { blockHash: hash, requireCanonical: true }],
      });
    const opening = await get(targetDispatcher, inbound ? keys : [implementationSlot, ...keys]);
    const slot = (key) => {
      const s = opening.storageProof.find((x) => BigInt(x.key) === BigInt(key));
      assert(s);
      return s;
    };
    let account = opening.accountProof;
    if (!inbound) {
      const impl = slot(implementationSlot);
      account = {
        proxyAccount: account,
        implementationSlot: impl.proof,
        implementationAccount: (await get(toHex(BigInt(impl.value), { size: 20 }), []))
          .accountProof,
      };
    }
    const args = [
      message.envelope,
      entitlement,
      ...sourceArgs,
      account,
      { terminal: slot(keys[0]).proof, entitlement: slot(keys[1]).proof },
    ];
    const data = encodeFunctionData({ abi: sourceABI, functionName: "refund", args });
    // The source contract checks the storage opening, principal, recipient and paid bit together.
    await source.request({ method: "eth_call", params: [{ to: sourceDispatcher, data }, fixed] });
    console.log(
      JSON.stringify({
        status: "eligible",
        messageID,
        recipient: entitlement.refundRecipient,
        amount: String(entitlement.amount),
        to: sourceDispatcher,
        data,
        value: "0x0",
      }),
    );
  }
}
