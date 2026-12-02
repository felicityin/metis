// Deploy the Generic L1 contracts for a funded local development settlement.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { join } from "node:path";
import {
  createPublicClient,
  createWalletClient,
  defineChain,
  encodeDeployData,
  encodeFunctionData,
  getContractAddress,
  http,
  keccak256,
  parseGwei,
  concatHex,
  stringToHex,
  toHex,
} from "viem";
import { businessOwner as account, upgradeOwner } from "./accounts.mjs";
import { bridgeSourceDomain } from "@metisl2/sdk/bridge";
import { parseProtocolJSON } from "../da/protocol-json.mjs";

const [work, manifestFile, runtimesFile, kind] = process.argv.slice(2);
if (!runtimesFile)
  throw Error("usage: node tools/bridge/deploy-l1.mjs WORK GENESIS_MANIFEST GENESIS_CODE_HASHES");
const json = (p) => parseProtocolJSON(readFileSync(p));
const artifact = (n) => {
  const source = n === "ERC20Adapter" ? "AssetMappingRegistry" : n;
  return json("contracts/out/" + source + ".sol/" + n + ".json");
};
const m = json(manifestFile),
  b = m.GenericBridge;
const route = json(join(work, "route.json"));
const { el0 } = json(join(work, "sources.json"));
const addresses = json("genesis/profile.json").SystemAddresses;
const hashes = json(runtimesFile);
const runtime = (address) => {
  const entry = Object.entries(hashes).find(([a]) => a.toLowerCase() === address.toLowerCase());
  assert(entry);
  return entry[1];
};
const chain = defineChain({
  id: 754157,
  name: "Metis local Ethereum development",
  nativeCurrency: { name: "Ether", symbol: "ETH", decimals: 18 },
  rpcUrls: { default: { http: [el0] } },
});
const reader = createPublicClient({ transport: http(el0) });
const wallet = createWalletClient({ account, chain, transport: http(el0) });
assert.equal(await reader.getChainId(), chain.id);
assert.equal(b.L1ChainID, chain.id);
assert.equal((await reader.getBlock({ blockNumber: 0n })).hash, route.genesisHash);
const e2m = {
  sourceChainId: BigInt(b.L1ChainID),
  sourceNetworkInstanceId: route.genesisHash,
  targetChainId: BigInt(m.ChainID),
  targetNetworkInstanceId: m.Instance,
  outboxInstanceId: b.L1OutboxInstance,
  messageVersion: 1,
  commitmentVersion: 1,
  direction: 0,
};
const m2e = {
  ...e2m,
  sourceChainId: e2m.targetChainId,
  sourceNetworkInstanceId: m.Instance,
  targetChainId: e2m.sourceChainId,
  targetNetworkInstanceId: route.genesisHash,
  outboxInstanceId: b.L2OutboxInstance,
  direction: 1,
};
function transition(t) {
  return t
    ? [t.SuccessorInstance, BigInt(t.SuccessorCapacity), BigInt(t.ActivationBlock)]
    : [toHex(0n, { size: 32 }), 0n, 0n];
}
function instances(descriptor, t) {
  const ids = [descriptor.outboxInstanceId];
  if (t?.ActivationBlock) ids.push(t.SuccessorInstance);
  return ids.map((id) => ({
    id,
    domain: bridgeSourceDomain({ ...descriptor, outboxInstanceId: id }),
  }));
}
const read = (name, address, functionName, args = []) =>
  reader.readContract({ address, abi: artifact(name).abi, functionName, args });
assert.equal(await read("L1Settlement", route.address, "outboxDomain"), bridgeSourceDomain(m2e));
const start = BigInt(
  await reader.getTransactionCount({ address: account.address, blockTag: "pending" }),
);
const predict = (offset) =>
  getContractAddress({ from: account.address, nonce: start + BigInt(offset) });
const deploy = async (name, args, offset) => {
  const a = artifact(name);
  const deployment = { abi: a.abi, bytecode: a.bytecode.object, args, account };
  const estimated = await reader.estimateGas({ account, data: encodeDeployData(deployment) });
  const hash = await wallet.deployContract({ ...deployment, gas: estimated + estimated / 2n });
  const receipt = await reader.waitForTransactionReceipt({
    hash,
    timeout: 240000,
    pollingInterval: 500,
  });
  assert.equal(receipt.status, "success");
  assert.equal(receipt.contractAddress.toLowerCase(), predict(offset).toLowerCase());
  return { address: receipt.contractAddress, fromBlock: receipt.blockNumber };
};
const proxy = async (name, impl, fn, args, offset) =>
  deploy(
    "TransparentUpgradeableProxy",
    [
      impl.address,
      upgradeOwner.address,
      encodeFunctionData({ abi: artifact(name).abi, functionName: fn, args }),
    ],
    offset,
  );
const escrowImpl = await deploy("L1BridgeEscrow", [predict(3), predict(6), predict(11)], 0);
const escrow = await proxy("L1BridgeEscrow", escrowImpl, "hub", [], 1);
const hubImpl = await deploy(
  "L1BridgeHub",
  [
    e2m,
    {
      registry: predict(8),
      escrow: escrow.address,
      finality: route.finality,
      receiver: addresses.L2BridgeDispatcher,
      genesisExecutionHeight: BigInt(m.ExecutionGenesisHeight ?? 0),
      maxTargetGas: BigInt(b.MaxTargetGas),
      maxDataBytes: BigInt(b.MaxDataBytes),
    },
    transition(b.L1Transition),
  ],
  2,
);
// The local ETH tariff charges one wei base plus one wei per canonical byte and service gas unit.
const hub = await proxy(
  "L1BridgeHub",
  hubImpl,
  "initialize",
  [account.address, BigInt(b.EpochCapacity), 1n, 1n, 1n, runtime(addresses.L2BridgeDispatcher)],
  3,
);
const factory = await deploy("GenericCallerFactory", [predict(6)], 4);
const receiverImpl = await deploy(
  "L1BridgeDispatcher",
  [
    m2e,
    BigInt(b.EpochCapacity),
    factory.address,
    route.finality,
    BigInt(m.ExecutionGenesisHeight ?? 0),
    predict(8),
    hub.address,
    addresses.L2Outbox,
    transition(b.L2Transition),
  ],
  5,
);
const receiver = await proxy(
  "L1BridgeDispatcher",
  receiverImpl,
  "initialize",
  [account.address, m2e, runtime(addresses.L2Outbox)],
  6,
);
const registryImpl = await deploy(
  "AssetMappingRegistry",
  [
    account.address,
    e2m.sourceNetworkInstanceId,
    e2m.targetNetworkInstanceId,
    true,
    predict(11),
    hub.address,
    receiver.address,
  ],
  7,
);
const registry = await proxy(
  "AssetMappingRegistry",
  registryImpl,
  "initialize",
  [account.address],
  8,
);
const adapter = await deploy("ERC20Adapter", [registry.address], 9);
const asset = await deploy("DevelopmentERC20", ["Development USD", "DUSD", account.address], 10);
const issuance = parseGwei(String(m.ReserveGwei));
const metis = await deploy("DevelopmentMETIS", [account.address, issuance], 11);
assert.equal(await read("DevelopmentMETIS", metis.address, "totalSupply"), issuance);
const factory7997 = "0x4e59b44847b379578588920cA78FbF26c0B4956C";
const forwarder = artifact("NativeTransfer");
const salt = keccak256(stringToHex("Metis.NativeTransfer.v1"));
const nativeTransfer = getContractAddress({
  opcode: "CREATE2",
  from: factory7997,
  salt,
  bytecode: forwarder.bytecode.object,
});
assert.equal(keccak256(await reader.getCode({ address: factory7997 })), runtime(factory7997));
const submit = async (tx) => {
  const hash = await wallet.sendTransaction(tx);
  const receipt = await reader.waitForTransactionReceipt({
    hash,
    timeout: 240000,
    pollingInterval: 500,
  });
  assert.equal(receipt.status, "success");
  return receipt;
};
if (!(await reader.getCode({ address: nativeTransfer }))) {
  await submit({ to: factory7997, data: concatHex([salt, forwarder.bytecode.object]) });
}
assert.equal(await reader.getCode({ address: nativeTransfer }), forwarder.deployedBytecode.object);
await submit({ to: upgradeOwner.address, value: parseGwei("10000000") });
let backing = 0n,
  funding;
if (kind === "metis") {
  backing = parseGwei(String(BigInt(m.SupplyGwei) - BigInt(m.ReserveGwei)));
  assert(issuance >= backing, "fixed METIS issuance cannot support Genesis circulation");
  funding = await submit({
    to: metis.address,
    data: encodeFunctionData({
      abi: artifact("DevelopmentMETIS").abi,
      functionName: "transfer",
      args: [escrow.address, backing],
    }),
  });
  assert.equal(
    await read("DevelopmentMETIS", metis.address, "balanceOf", [escrow.address]),
    backing,
  );
}
assert.equal(await read("L1BridgeHub", hub.address, "sourceDomain"), bridgeSourceDomain(e2m));
assert.equal(await read("L1BridgeHub", hub.address, "sendEnabled"), false);
assert.equal(
  await read("L1BridgeDispatcher", receiver.address, "receivePrepared", [bridgeSourceDomain(m2e)]),
  false,
);
const binding = async (address) => ({
  Account: address,
  CodeHash: keccak256(await reader.getCode({ address })),
});
const approved = async (deployed, implementation) => ({
  Proxy: await binding(deployed.address),
  Implementation: await binding(implementation.address),
});
console.log(
  JSON.stringify({
    nativeTransfer,
    metisBackingWei: backing.toString(),
    metisFundingBlockHash: funding?.blockHash,
    upgradeOwner: upgradeOwner.address,
    l1Hub: hub.address,
    l1Registry: registry.address,
    l1Adapter: adapter.address,
    l1Token: asset.address,
    l1MetisToken: metis.address,
    l1HubFromBlock: hub.fromBlock.toString(),
    l1Dispatcher: receiver.address,
    l1Escrow: escrow.address,
    l1Factory: factory.address,
    settlement: route.address,
    finality: route.finality,
    epochCapacity: b.EpochCapacity,
    outboxInstances: { e2m: instances(e2m, b.L1Transition), m2e: instances(m2e, b.L2Transition) },
    l1OutboxInstance: b.L1OutboxInstance,
    l2OutboxInstance: b.L2OutboxInstance,
    Hub: await approved(hub, hubImpl),
    Receiver: await approved(receiver, receiverImpl),
  }),
);
