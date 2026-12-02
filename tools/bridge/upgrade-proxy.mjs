// Upgrade the L1 source or receiver while a real message from its previous deployment is outstanding.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import {
  concatHex,
  createPublicClient,
  createWalletClient,
  defineChain,
  getAddress,
  getContractAddress,
  http,
  keccak256,
  size,
  slice,
  stringToHex,
  toHex,
} from "viem";
import { businessOwner as account, upgradeOwner } from "./accounts.mjs";
import { implementationSlot } from "../da/accepted-layout.mjs";
import { parseProtocolJSON, stringifyProtocolJSON } from "../da/protocol-json.mjs";

const work = resolve(process.argv[2]);
const json = (dir, name) => parseProtocolJSON(readFileSync(join(dir, name)));
const cfg = json(work, "bridge.json");
const { el0, el1 } = json(work, "sources.json");
const manifest = json(work, "source/manifest.json");
const chain = defineChain({
  id: manifest.GenericBridge.L1ChainID,
  name: "Development",
  nativeCurrency: { name: "Ether", symbol: "ETH", decimals: 18 },
  rpcUrls: { default: { http: [el0] } },
});
const client = createPublicClient({ chain, transport: http(el1) });
const wallet = createWalletClient({ account, chain, transport: http(el0) });
const role = process.argv[3] ?? "dispatcher";
assert(["hub", "dispatcher"].includes(role));
const source = role === "hub";
const contract = source ? "L1BridgeHub" : "L1BridgeDispatcher";
const proxy = source ? cfg.l1Hub : cfg.l1Dispatcher;
const old = (source ? cfg.Hub : cfg.Receiver).Implementation;
const adminSlot = toHex(BigInt(keccak256(stringToHex("eip1967.proxy.admin"))) - 1n, { size: 32 });
const slotAddress = async (slot, blockNumber) =>
  getAddress(slice(await client.getStorageAt({ address: proxy, slot, blockNumber }), 12));
assert.equal(await slotAddress(implementationSlot), getAddress(old.Account));
assert.equal(keccak256(await client.getCode({ address: old.Account })), old.CodeHash);
const admin = await slotAddress(adminSlot);
const adminABI = json("contracts/out", "ProxyAdmin.sol/ProxyAdmin.json").abi;
assert.equal(
  await client.readContract({ address: admin, abi: adminABI, functionName: "owner" }),
  upgradeOwner.address,
);
const accepted = json(work, source ? "asset-enabled.accepted.json" : "asset-return.accepted.json");
if (source) {
  const origin = json(work, "current-origin.json");
  const block = await client.getBlock({ blockHash: json(work, "asset-locked.json").block });
  assert(block.number <= BigInt(origin.Number));
  assert.equal(
    await slotAddress(implementationSlot, BigInt(origin.Number)),
    getAddress(old.Account),
  );
}
const setABI = json("contracts/out", "L1Settlement.sol/L1Settlement.json").abi;
const [, acceptedID] = await client.readContract({
  address: cfg.settlement,
  abi: setABI,
  functionName: "readAcceptedRecord",
  args: [BigInt(accepted.height)],
});
assert.equal(acceptedID, accepted.acceptedID);

// Read the actual creation transaction to retain every immutable constructor dependency.
let lo = 0n,
  hi = await client.getBlockNumber();
while (lo < hi) {
  const mid = (lo + hi) / 2n;
  if (await client.getCode({ address: old.Account, blockNumber: mid })) hi = mid;
  else lo = mid + 1n;
}
const deployment = await client.getBlock({ blockNumber: lo, includeTransactions: true });
const original = deployment.transactions.find(
  (tx) =>
    tx.to === null &&
    getContractAddress({ from: tx.from, nonce: BigInt(tx.nonce) }) === getAddress(old.Account),
);
assert(original, "implementation deployment transaction missing");
const artifact = `${contract}.sol/${contract}.json`;
const previous = json("contracts/out", artifact);
assert(original.input.startsWith(previous.bytecode.object));
const out = join(work, "upgrade-out");
execFileSync(
  "forge",
  [
    "build",
    `contracts/l1/${contract}.sol`,
    ...(source ? [] : ["--via-ir"]),
    "--optimizer-runs",
    source ? "1" : "50",
    "--out",
    out,
    "--cache-path",
    join(work, "upgrade-cache"),
  ],
  {
    cwd: "contracts",
    stdio: "inherit",
    env: {
      ...process.env,
      FOUNDRY_COMPILATION_RESTRICTIONS: "[]",
      FOUNDRY_ADDITIONAL_COMPILER_PROFILES: "[]",
    },
  },
);
const next = json(out, artifact);
// Solc AST identifiers change when compiling a different set of entry points.
function layout({ storage, types }) {
  const field = ({ label, slot, offset, type }) => ({ label, slot, offset, type: describe(type) });
  const describe = (id) => {
    const { label, encoding, numberOfBytes, key, value, base, members } = types[id];
    return {
      label,
      encoding,
      numberOfBytes,
      key: key && describe(key),
      value: value && describe(value),
      base: base && describe(base),
      members: members?.map(field),
    };
  };
  return storage.map(field);
}
assert.deepEqual(layout(next.storageLayout), layout(previous.storageLayout));
assert.notEqual(
  next.deployedBytecode.object,
  previous.deployedBytecode.object,
  "identical upgrade runtime",
);
const receipt = async (hash) => {
  const r = await client.waitForTransactionReceipt({ hash, pollingInterval: 500 });
  assert.equal(r.status, "success");
  return r;
};
const init = concatHex([
  next.bytecode.object,
  slice(original.input, size(previous.bytecode.object)),
]);
const { contractAddress: implementation } = await receipt(
  await wallet.sendTransaction({ data: init }),
);
const newCodeHash = keccak256(await client.getCode({ address: implementation }));
assert.notEqual(newCodeHash, old.CodeHash);
const upgrade = {
  address: admin,
  abi: adminABI,
  functionName: "upgradeAndCall",
  args: [proxy, implementation, "0x"],
};
assert.notEqual(account.address, upgradeOwner.address);
assert.equal(
  await client.readContract({ address: proxy, abi: previous.abi, functionName: "owner" }),
  account.address,
);
await assert.rejects(client.simulateContract({ ...upgrade, account }), (error) => {
  const revert = error.walk((e) => e.data?.errorName === "OwnableUnauthorizedAccount");
  return revert?.data?.args[0] === account.address;
});
const change = await receipt(await wallet.writeContract({ ...upgrade, account: upgradeOwner }));
assert.equal(
  await slotAddress(implementationSlot, change.blockNumber - 1n),
  getAddress(old.Account),
);
assert.equal(await slotAddress(implementationSlot, change.blockNumber), getAddress(implementation));
writeFileSync(
  join(work, role + "-upgrade.json"),
  stringifyProtocolJSON({
    acceptedID,
    proxy,
    admin,
    businessOwner: account.address,
    upgradeOwner: upgradeOwner.address,
    previous: old,
    implementation,
    newCodeHash,
    transactionHash: change.transactionHash,
    blockHash: change.blockHash,
    blockNumber: change.blockNumber,
  }),
);
