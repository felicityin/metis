// Local bridge orchestration keeps signed Metis history and the settlement reader in separate databases.
import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, readFileSync, renameSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { setTimeout as delay } from "node:timers/promises";
import {
  createPublicClient,
  createWalletClient,
  defineChain,
  zeroHash,
  getAddress,
  http,
  keccak256,
  parseAbi,
  parseEther,
  parseGwei,
  serializeTransaction,
  toHex,
} from "viem";
import { privateKeyToAccount } from "viem/accounts";
import { bridgeTreeID } from "@metisl2/sdk/static-execution";
import { businessOwner } from "../bridge/accounts.mjs";
import { parseProtocolJSON, stringifyProtocolJSON } from "../da/protocol-json.mjs";
import { api, prepare, start, writeArchiveRecord } from "./network.mjs";

const [work, action, arg] = process.argv.slice(2);
const path = (name) => join(work, name);
const load = (name) => parseProtocolJSON(readFileSync(path(name)));
const save = (name, value) => {
  writeFileSync(path(name + ".tmp"), stringifyProtocolJSON(value), { mode: 0o600 });
  renameSync(path(name + ".tmp"), path(name));
};
const run = (cmd, args, opts = {}) => {
  const result = spawnSync(cmd, args, {
    encoding: "utf8",
    stdio: ["ignore", "pipe", "inherit"],
    ...opts,
  });
  if (result.error) throw result.error;
  if (result.status !== 0) throw Error(cmd + " exited with " + result.status);
  return result.stdout;
};
const suite = load("bridge.json"),
  m = load("source/manifest.json"),
  sources = load("sources.json");
const route = load("route.json"),
  genesis = load("source/commitments.json");
const roles = ["validator", "sequencer-a", "sequencer-b"];
const system = JSON.parse(readFileSync("genesis/profile.json")).SystemAddresses;
const endpoint = (name) => "http://127.0.0.1:" + load(name + "/network.json").RPC.HTTPPort;
// Status may need a Dispatcher storage opening at an older installed L1 origin.
const l1 = createPublicClient({ transport: http(action === "status" ? sources.el1 : sources.el0) });
const l2 =
  action === "init" ? null : createPublicClient({ transport: http(endpoint("sequencer-a")) });
const chain = (id, name, url) =>
  defineChain({
    id,
    name,
    nativeCurrency: { name, symbol: name, decimals: 18 },
    rpcUrls: { default: { http: [url] } },
  });
const recipient = privateKeyToAccount(toHex(3n, { size: 32 }));
const ethWallet = createWalletClient({
  chain: chain(m.GenericBridge.L1ChainID, "ETH", sources.el0),
  account: businessOwner,
  transport: http(sources.el0),
});
const erc20 = parseAbi([
  "function transfer(address,uint256) returns (bool)",
  "function balanceOf(address) view returns(uint256)",
]);
async function confirm(client, hash) {
  const receipt = await client.waitForTransactionReceipt({
    hash,
    timeout: 180000,
    pollingInterval: 500,
  });
  assert.equal(receipt.status, "success", "transaction reverted: " + hash);
  return receipt;
}
async function submitRaw(raw) {
  const hash = keccak256(raw);
  if (!(await l2.getTransaction({ hash }).catch(() => null))) {
    await l2.sendRawTransaction({ serializedTransaction: raw });
  }
  return confirm(l2, hash);
}

if (action === "init") {
  prepare(resolve(work), Number(process.env.BRIDGE_BASE_PORT ?? 25100));
  for (const role of roles) {
    const name = role + "/operator.json";
    save(name, { ...load(name), L1References: "../sources.json" });
  }
  // Persistent histories take longer to reopen than a fresh core-network fixture.
  const startMember = (name) => start(resolve(work), name, resolve(path("source")), 0, 300_000);
  await Promise.all(["relay-a", "relay-b"].map(startMember));
  await Promise.all(roles.map(startMember));
} else if (action === "stage") {
  const receipts = "bootstrap-" + arg + "-" + (process.env.METIS_BRIDGE_ASSET ?? "shared");
  if (!existsSync(path(receipts + ".signed.json"))) {
    const raw = run("node", ["tools/bridge/live-step.mjs", work, endpoint("sequencer-a"), arg], {
      env: { ...process.env, METIS_BRIDGE_CEREMONY: receipts },
    });
    save(receipts + ".signed.json", JSON.parse(raw));
  }
  for (const raw of load(receipts + ".signed.json")) await submitRaw(raw);
} else if (action === "sync") {
  const index = existsSync(path("origin-cursor.json")) ? load("origin-cursor.json") : 0;
  const name = "observations/" + String(index + 1).padStart(6, "0") + ".history.json";
  if (!existsSync(path(name))) process.exit(0);
  const history = load(name);
  const anchor = history.Beacon.at(-1).slot ?? history.Beacon.at(-1).Slot;
  const block = history.Execution.at(-1);
  const blockNumber = BigInt(block.number);
  const clients = roles
    .slice(1)
    .map((name) => createPublicClient({ transport: http(endpoint(name)) }));
  const number = async (client) =>
    BigInt((await client.request({ method: "metis_getAppliedOrigin" })).BlockNumber);
  for (const role of [...roles.slice(1), roles[0]]) {
    try {
      await api(resolve(work), role, "/source", history);
    } catch (error) {
      if (!error.message.endsWith("HTTP 409: UPDATE must advance the finalized anchor"))
        throw error;
      // A crash can leave the CL publication ahead of the EL projection or the last persisted cursor.
      const response = await fetch(
        "http://127.0.0.1:" + load(role + "/network.json").AdminPort + "/metrics",
      );
      if (!response.ok) throw error;
      const published = /^metis_l1_published_slot (\d+)$/m.exec(await response.text());
      if (!published || BigInt(published[1]) < BigInt(anchor)) throw error;
    }
  }
  for (const client of clients) {
    while ((await number(client)) < blockNumber) await delay(750);
  }
  save("current-origin.json", { Number: Number(blockNumber), BeaconSlot: Number(anchor) });
  save("origin-cursor.json", index + 1);
} else if (action === "export") {
  const through = Number(arg),
    history = path("history");
  mkdirSync(history, { recursive: true });
  const start = existsSync(path("head.json")) ? load("head.json").H + 1 : 1;
  for (let h = start; h <= through; h++) {
    const block = await api(resolve(work), "validator", "/archive/" + h);
    assert.equal(block.GenesisBlockID, genesis.GenesisBlockID);
    writeArchiveRecord(history, h, block);
    save("head.json", block.Head);
  }
} else if (action === "faucet" || action === "fund") {
  // A Geth account with pending blobs cannot simultaneously enter the regular transaction pool.
  const bank = privateKeyToAccount(toHex(23, { size: 32 }));
  const to = action === "faucet" ? bank.address : getAddress(arg);
  const sender = action === "faucet" ? businessOwner : bank;
  const reserve = action === "faucet";
  const tokens = [
    [suite.l1Token, (reserve ? 25000n : 100n) * 10n ** 6n],
    [suite.l1MetisToken, parseEther(reserve ? "0.12" : "0.005")],
  ];
  const wallet = createWalletClient({
    chain: chain(m.ChainID, "METIS", endpoint("sequencer-a")),
    account: recipient,
    transport: http(endpoint("sequencer-a")),
  });
  const l2TopUp = parseEther("0.005") - (await l2.getBalance({ address: to }));
  if (!reserve && l2TopUp > 0n) {
    const tx = { to, value: l2TopUp, maxFeePerGas: parseGwei("2"), maxPriorityFeePerGas: 1n };
    const gas = await l2.estimateGas({ ...tx, account: recipient.address });
    await confirm(l2, await wallet.sendTransaction({ ...tx, gas }));
  }
  for (const [address, amount] of tokens) {
    const balance = await l1.readContract({
      address,
      abi: erc20,
      functionName: "balanceOf",
      args: [to],
    });
    if (balance < amount)
      await confirm(
        l1,
        await ethWallet.writeContract({
          account: sender,
          address,
          abi: erc20,
          functionName: "transfer",
          args: [to, amount - balance],
        }),
      );
  }
  const ethTopUp = parseEther(reserve ? "5" : "0.1") - (await l1.getBalance({ address: to }));
  if (ethTopUp > 0n)
    await confirm(l1, await ethWallet.sendTransaction({ account: sender, to, value: ethTopUp }));
  console.log("Funded " + to);
  if (reserve) save("faucet.json", { address: bank.address });
} else if (action === "executor") {
  const worker = privateKeyToAccount(toHex(9, { size: 32 }));
  assert.equal(worker.address.toLowerCase(), m.Operator.toLowerCase());
  const tx = serializeTransaction(
    {
      chainId: m.ChainID,
      nonce: await l2.getTransactionCount({ address: worker.address }),
      to: worker.address,
      gas: 21000n,
      maxFeePerGas: parseGwei("2"),
      maxPriorityFeePerGas: 1n,
      type: "eip1559",
    },
    { r: zeroHash, s: zeroHash, yParity: 0 },
  );
  const estimate = await l2.request({
    method: "metis_estimateTransactionFees",
    params: [worker.address, tx],
  });
  const keyFile = "operator-keystore/executor";
  if (!existsSync(path(keyFile))) {
    run("cast", [
      "wallet",
      "import",
      "--keystore-dir",
      path("operator-keystore"),
      "--private-key",
      toHex(9, { size: 32 }),
      "--unsafe-password",
      "bridge-development",
      "executor",
    ]);
  }
  if (!existsSync(path("operator.password")))
    writeFileSync(path("operator.password"), "bridge-development", { mode: 0o600 });
  // geth indexes the address field when opening a V3 keystore directory.
  const key = load(keyFile);
  if (!key.address) save(keyFile, { ...key, address: worker.address.slice(2).toLowerCase() });
  const config = "worker.json";
  const first = existsSync(path(config))
    ? load(config).Domain.FirstNonce
    : await l2.getTransactionCount({ address: worker.address });
  save(config, {
    RPC: endpoint("sequencer-a"),
    Journal: path("worker-nonces"),
    DispatcherArtifact: "contracts/out/L2BridgeDispatcher.sol/L2BridgeDispatcher.json",
    Domain: {
      GenesisHeight: m.ExecutionGenesisHeight ?? 0,
      Genesis: genesis.ExecutionBlockHash,
      ChainID: m.ChainID,
      Sender: worker.address,
      FirstNonce: first,
    },
    Source: {
      SourceChainId: m.GenericBridge.L1ChainID,
      TargetChainId: m.ChainID,
      SourceNetworkInstanceId: route.genesisHash,
      TargetNetworkInstanceId: m.Instance,
      OutboxInstanceId: m.GenericBridge.L1OutboxInstance,
      MessageVersion: 1,
      CommitmentVersion: 1,
      Direction: 0,
    },
    Dispatcher: system.L2BridgeDispatcher,
    DispatcherCodeHash: keccak256(await l2.getCode({ address: system.L2BridgeDispatcher })),
    FeeLedger: system.L2FeeLedger,
    ProtocolProfile: estimate.protocolProfileId,
    KeystoreDirectory: path("operator-keystore"),
    PasswordFile: path("operator.password"),
    MinBalanceWei: 0,
    DailyBudgetWei: parseEther("1"),
    MaxRetrySeconds: 60,
    ReserveDirectory: path("incidents"),
    Indexed: {
      Directory: path("worker-index"),
      Queue: path("worker-schedule"),
      Network: path("source"),
      Contracts: "contracts/out",
      EthereumRPC: sources.el1,
      BeaconURL: sources.bn1,
      ScanLimit: 32,
      RetrySeconds: 1,
    },
  });
  save("permission.json", {
    Indexed: true,
    Authorization: toHex(1, { size: 32 }),
    Expires: "2100-01-01T00:00:00Z",
    AcceptUnboundedDA: true,
    CumulativeBudgetWei: parseEther("1"),
    MaxNetworkFeeWei: parseEther("0.02"),
    FeeCapWei: parseGwei("2"),
    TipCapWei: 1,
    GasLimit: 8000000,
  });
  const stores = load("stores.json");
  save("executor.json", {
    Execution: { Config: path(config), Permission: path("permission.json") },
    Proof: {
      Database: path("proof-index"),
      Inbox: path("publication-inbox"),
      EvidenceWork: work,
      Network: path("source"),
      Contracts: "contracts/out",
      RPC: endpoint("sequencer-a"),
      CollectSeconds: 0,
      Stores: { Region: "us-east-1", Endpoints: stores, Buckets: ["metis-bridge", "metis-bridge"] },
    },
  });
} else if (action === "height") {
  console.log((await api(resolve(work), "validator", "/head")).H);
} else if (action === "status") {
  const dispatcher = JSON.parse(
    readFileSync("contracts/out/L2BridgeDispatcher.sol/L2BridgeDispatcher.json"),
  );
  const settlement = JSON.parse(readFileSync("contracts/out/L1Settlement.sol/L1Settlement.json"));
  const [ethHead, metisHead, accepted, logs, checkpoint] = await Promise.all([
    l1.getBlockNumber(),
    api(resolve(work), "validator", "/head"),
    l1.readContract({
      address: suite.settlement,
      abi: settlement.abi,
      functionName: "currentAnchor",
    }),
    l2.getContractEvents({
      address: system.L2BridgeDispatcher,
      abi: dispatcher.abi,
      eventName: "MessageExecuted",
      fromBlock: BigInt(m.ExecutionGenesisHeight ?? 0),
      toBlock: "latest",
      strict: true,
    }),
    l2.readContract({
      address: system.L2Outbox,
      abi: parseAbi(["function checkpoint() view returns(bytes32,uint64)"]),
      functionName: "checkpoint",
    }),
  ]);
  const last = logs.at(-1);
  const status = {
    ethereum: ethHead,
    metis: metisHead.H,
    accepted: accepted.consensusHeight,
    e2m: {
      delivered: logs.length,
      lastMessage: last?.args.messageID,
      transaction: last?.transactionHash,
    },
    m2e: { outboxCount: checkpoint[1] },
    routesReady: existsSync(path("routes-ready")),
  };
  if (checkpoint[1] > 0n && existsSync(path("stores.json"))) {
    const instance = suite.outboxInstances.m2e[0],
      capacity = BigInt(m.GenericBridge.EpochCapacity);
    const tree = bridgeTreeID({
      sourceDomain: instance.domain,
      outboxInstanceId: instance.id,
      commitmentVersion: 1,
      epochCapacity: capacity,
    });
    const origin = load("stores.json")[0];
    try {
      // New messages can open an epoch before its first authenticated root is visible.
      for (let epoch = (checkpoint[1] - 1n) / capacity; epoch >= 0n; epoch--) {
        const res = await fetch(
          origin + "/metis-bridge/v1/trees/" + tree + "/epochs/" + epoch + "/latest.json",
          { signal: AbortSignal.timeout(5000) },
        );
        if (res.status === 404) continue;
        if (!res.ok) throw Error("mirror returned " + res.status);
        status.m2e.latestPublication = { ...(await res.json()), epoch };
        break;
      }
    } catch (error) {
      status.m2e.publicationError = error.message;
    }
  }
  for (const [key, file] of [
    ["worker", "worker-nonces.status.json"],
    ["proof", "proof-index.status.json"],
  ]) {
    if (existsSync(path(file))) {
      const monitor = load(file);
      status[key] = {
        updatedAt: monitor.updatedAt,
        error: monitor.lastError,
        head: monitor.head?.H ?? monitor.metis?.Head.H,
      };
    }
  }
  status.observer = {
    ...(existsSync(path("observe.status.json")) && load("observe.status.json")),
    running:
      run("node", ["tools/devnet/bridge-process.mjs", "status", work, "observe"]).trim() ===
      "running",
  };
  if (arg) {
    const { messageStatus } = await import("./bridge-message.mjs");
    const pair = load("site/bridge-config.json").pairs[0];
    status.message = await messageStatus(arg, pair, l1, l2, accepted.executionHeight);
  }
  console.log(stringifyProtocolJSON(status));
} else if (action === "pending") {
  const previous = existsSync(path("last-settlement.json"))
    ? load("last-settlement.json")
    : {
        height: load("asset-enabled.accepted.json").height,
        execution: load("asset-enabled.inputs.json").Post.E,
        count: 0,
      };
  const head = await api(resolve(work), "sequencer-a", "/head");
  if (head.H <= previous.height) process.exit(0);
  const blockNumber = BigInt(head.E);
  const [, count] = await l2.readContract({
    address: system.L2Outbox,
    abi: parseAbi(["function checkpoint() view returns(bytes32,uint64)"]),
    functionName: "checkpoint",
    blockNumber,
  });
  const abi = JSON.parse(
    readFileSync("contracts/out/L2BridgeDispatcher.sol/L2BridgeDispatcher.json"),
  ).abi;
  const refunds =
    head.E > previous.execution
      ? await l2.getContractEvents({
          address: system.L2BridgeDispatcher,
          abi,
          eventName: "RefundEntitlementCreated",
          fromBlock: BigInt(previous.execution) + 1n,
          toBlock: blockNumber,
          strict: true,
        })
      : [];
  if (count > BigInt(previous.count) || refunds.length || head.H - previous.height >= 256) {
    save("pending-settlement.json", {
      height: head.H,
      execution: head.E,
      count,
      publish: count > BigInt(previous.count),
      refund: refunds.length > 0,
    });
  }
} else throw Error("unknown devnet action " + action);
