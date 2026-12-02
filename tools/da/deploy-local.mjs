// Deploy the publication route on the isolated, funded Fulu development chain.
import { bridgeSourceDomain } from "@metisl2/sdk/bridge";
import { parseProtocolJSON, stringifyProtocolJSON } from "./protocol-json.mjs";
import { verifySettlementLayout } from "./accepted-layout.mjs";
import { beaconPreset } from "../l1/preset.mjs";
import assert from "node:assert/strict";
import { readFileSync, writeFileSync } from "node:fs";
import { execFileSync } from "node:child_process";
import { join } from "node:path";
import {
  bytesToHex,
  zeroHash,
  createPublicClient,
  createWalletClient,
  defineChain,
  encodeFunctionData,
  encodeAbiParameters,
  parseAbiParameters,
  parseEther,
  http,
  keccak256,
  stringToHex,
} from "viem";
import { mnemonicToAccount } from "viem/accounts";
const [work, manifestPath = join(work, "source/manifest.json")] = process.argv.slice(2);
const json = (p) => JSON.parse(readFileSync(p));
const { bn1, el0, el1 } = json(join(work, "sources.json"));
const sourceProfiles = JSON.parse(
  execFileSync(
    "go",
    ["run", "./cmd/metis-node", "genesis", "source-profiles", "--network", join(work, "source")],
    { encoding: "utf8" },
  ),
);
const manifest = parseProtocolJSON(readFileSync(manifestPath));
const network = manifest.Instance;
const commitments = json(join(work, "source", "commitments.json"));
const anchor = [
  commitments.GenesisBlockID,
  commitments.ConsensusStateRoot,
  commitments.ExecutionBlockHash,
  commitments.ExecutionStateRoot,
];
const account = mnemonicToAccount("test test test test test test test test test test test junk");
const relay = mnemonicToAccount("test test test test test test test test test test test junk", {
  addressIndex: 1,
});
const registrar = mnemonicToAccount("test test test test test test test test test test test junk", {
  addressIndex: 2,
});
const registrationBudget = parseEther("1");
const chain = defineChain({
  id: 754157,
  name: "Replay DA local Fulu",
  nativeCurrency: { name: "ETH", symbol: "ETH", decimals: 18 },
  rpcUrls: { default: { http: [el0] } },
});
const reader = createPublicClient({ chain, transport: http(el0) });
const wallet = createWalletClient({ account, chain, transport: http(el0) });
const artifact = (name) => json("contracts/out/" + name + ".sol/" + name + ".json");
const settlement = artifact("L1Settlement"),
  proxy = artifact("TransparentUpgradeableProxy");
verifySettlementLayout(settlement.storageLayout);
const genesisHash = (await reader.getBlock({ blockNumber: 0n })).hash;
const bridge = manifest.GenericBridge;
const domain = (instance) =>
  bridgeSourceDomain({
    sourceChainId: BigInt(manifest.ChainID),
    sourceNetworkInstanceId: network,
    targetChainId: BigInt(bridge.L1ChainID),
    targetNetworkInstanceId: genesisHash,
    outboxInstanceId: instance,
    messageVersion: 1,
    commitmentVersion: 1,
    direction: 1,
  });
const outboxDomain = bridge ? domain(bridge.L2OutboxInstance) : zeroHash;
const outboxActivationE = bridge?.L2Transition?.ActivationBlock ?? 0;
const successorOutboxDomain = outboxActivationE
  ? domain(bridge.L2Transition.SuccessorInstance)
  : zeroHash;
const mined = async (hash) => {
  const r = await reader.waitForTransactionReceipt({ hash, timeout: 240000, pollingInterval: 500 });
  assert.equal(r.status, "success");
  return r;
};
// The execution-only Anvil fixture has no Beacon authority or scheduled fork.
const authority = bn1 ? json(join(work, "source", "authority.json")) : undefined;
const history = artifact("HistoryRegistry");
const fixture = artifact("DevelopmentProofFixtures");
const { contractAddress: registry } = await mined(
  await wallet.deployContract({
    abi: history.abi,
    bytecode: history.bytecode.object,
    args: [
      genesisHash,
      keccak256(stringToHex("Metis.Dev.HistoryRegistry")),
      keccak256(stringToHex("Metis.Dev.HistoryProfile")),
      authority ? BigInt(authority.gloasEpoch) : 2n ** 64n - 1n,
      BigInt(beaconPreset(authority?.preset).slotsPerEpoch),
    ],
  }),
);
const { contractAddress: rangeVerifier } = await mined(
  await wallet.deployContract({
    abi: fixture.abi,
    bytecode: fixture.bytecode.object,
    args: [],
  }),
);
const implementation = await mined(
  await wallet.deployContract({
    abi: settlement.abi,
    bytecode: settlement.bytecode.object,
    args: [registry, rangeVerifier, outboxDomain, successorOutboxDomain, BigInt(outboxActivationE)],
  }),
);
const settlementProfile = keccak256(stringToHex("Metis.ReplayDA.Fulu.Development"));
const instance = keccak256(
  encodeAbiParameters(parseAbiParameters("bytes32, address"), [
    genesisHash,
    implementation.contractAddress,
  ]),
);
const data = encodeFunctionData({
  abi: settlement.abi,
  functionName: "initialize",
  args: [account.address, network, instance, settlementProfile, sourceProfiles, anchor],
});
const { contractAddress: address, blockNumber } = await mined(
  await wallet.deployContract({
    abi: proxy.abi,
    bytecode: proxy.bytecode.object,
    args: [implementation.contractAddress, account.address, data],
  }),
);
await mined(
  await wallet.writeContract({
    address,
    abi: settlement.abi,
    functionName: "setDAPublisher",
    args: [account.address, true],
  }),
);
await mined(await wallet.sendTransaction({ to: relay.address, value: 10n ** 18n }));
await mined(
  await wallet.writeContract({
    address,
    abi: settlement.abi,
    functionName: "setDAPublisher",
    args: [relay.address, true],
  }),
);
await mined(
  await wallet.writeContract({
    address,
    abi: settlement.abi,
    functionName: "setProver",
    args: [relay.address, true],
  }),
);
const finalityVerifier = (
  await mined(await wallet.deployContract({ abi: fixture.abi, bytecode: fixture.bytecode.object }))
).contractAddress;
const finalityArtifact = artifact("L1AcceptedFinalityVerifier");
const finality = (
  await mined(
    await wallet.deployContract({
      abi: finalityArtifact.abi,
      bytecode: finalityArtifact.bytecode.object,
      args: [address, finalityVerifier],
    }),
  )
).contractAddress;
await mined(await wallet.sendTransaction({ to: registrar.address, value: registrationBudget }));
writeFileSync(join(work, "registrar.key"), bytesToHex(registrar.getHdKey().privateKey), {
  mode: 0o600,
});
writeFileSync(join(work, "relay.key"), bytesToHex(relay.getHdKey().privateKey).slice(2), {
  mode: 0o600,
});
writeFileSync(join(work, "publisher.key"), bytesToHex(account.getHdKey().privateKey).slice(2), {
  mode: 0o600,
});
writeFileSync(
  join(work, "route.json"),
  stringifyProtocolJSON({
    execution: el1,
    beacon: bn1,
    address,
    genesisHash,
    settlementProfile,
    outboxDomain,
    successorOutboxDomain,
    outboxActivationE,
    registry,
    registrar: registrar.address,
    registrationBudgetWei: String(registrationBudget),
    rangeVerifier,
    finality,
    finalityVerifier,
    implementation: implementation.contractAddress,
    instance,
    network,
    proxyCodeHash: keccak256(await reader.getCode({ address })),
    implementationCodeHash: keccak256(
      await reader.getCode({ address: implementation.contractAddress }),
    ),
    fromBlock: blockNumber.toString(),
  }),
);
