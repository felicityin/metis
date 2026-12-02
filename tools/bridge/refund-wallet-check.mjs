// Reopen the actual source immediately before refund payment and request both historical target views.
import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import {
  createPublicClient,
  createWalletClient,
  defineChain,
  http,
  parseAbi,
  parseEther,
} from "viem";
import { privateKeyToAccount, generatePrivateKey } from "viem/accounts";
import { businessOwner } from "./accounts.mjs";
import { withWalletFork } from "./wallet-fork.mjs";
const [work, l2RPC] = process.argv.slice(2);
const file = (p) => join(work, p),
  load = (p) => JSON.parse(readFileSync(file(p)));
const cfg = load("bridge.json"),
  source = load("sources.json").el1,
  id = load("asset-result.json").refundedMessage;
const client = createPublicClient({ transport: http(source) });
const abi = parseAbi([
  "event PrincipalRefunded(bytes32 indexed messageID,address indexed refundRecipient,uint256 amount)",
]);
const logs = await client.getLogs({
  address: cfg.l1Dispatcher,
  event: abi[0],
  args: { messageID: id },
  fromBlock: BigInt(cfg.l1HubFromBlock),
  toBlock: "latest",
  strict: true,
});
assert.equal(logs.length, 1);
const receipt = logs[0],
  chainID = await client.getChainId();
await withWalletFork(source, receipt.blockNumber - 1n, chainID, async (rpc, scratch) => {
  const route = join(scratch, "route.json");
  writeFileSync(route, JSON.stringify({ ...cfg, l1RPC: rpc, l2RPC }));
  const wallet = createWalletClient({
    account: privateKeyToAccount(generatePrivateKey()),
    chain: defineChain({
      id: chainID,
      name: "Source refund",
      nativeCurrency: { name: "Ether", symbol: "ETH", decimals: 18 },
      rpcUrls: { default: { http: [rpc] } },
    }),
    transport: http(rpc),
  });
  const fork = createPublicClient({ transport: http(rpc) });
  const gasFunding = await wallet.sendTransaction({
    account: businessOwner,
    to: wallet.account.address,
    value: parseEther("0.02"),
  });
  assert.equal(
    (await fork.waitForTransactionReceipt({ hash: gasFunding, pollingInterval: 100 })).status,
    "success",
  );
  const request = (range, indexed) => {
    const { height, acceptedID } = load(range + ".accepted.json");
    const cmd = ["tools/bridge/prepare-refund.mjs", route, "e2m", id, String(height), acceptedID];
    if (indexed) cmd.push(file("refund-index"));
    return JSON.parse(execFileSync("node", cmd, { encoding: "utf8" }));
  };
  for (const indexed of [true, false])
    assert.deepEqual(request("asset-minted", indexed), {
      status: "no-entitlement-at-anchor",
      messageID: id,
    });
  const plan = request("asset-return", true);
  assert.equal(plan.status, "eligible");
  assert.equal(plan.amount, String(receipt.args.amount));
  assert.equal(plan.recipient.toLowerCase(), receipt.args.refundRecipient.toLowerCase());
  assert.notEqual(wallet.account.address.toLowerCase(), plan.recipient.toLowerCase());
  const send = async () => {
    const hash = await wallet.sendTransaction({
      to: plan.to,
      data: plan.data,
      value: BigInt(plan.value),
      gas: 1000000n,
    });
    return fork.waitForTransactionReceipt({ hash, pollingInterval: 100 });
  };
  const paid = await send();
  assert.equal(paid.status, "success");
  const payments = await fork.getLogs({
    address: cfg.l1Dispatcher,
    event: abi[0],
    args: { messageID: id },
    blockHash: paid.blockHash,
    strict: true,
  });
  assert.equal(payments.length, 1);
  assert.deepEqual(payments[0].args, receipt.args);
  assert.deepEqual(request("asset-return", true), { status: "paid", messageID: id });
  const repeated = await send();
  assert.equal(repeated.status, "reverted");
  writeFileSync(
    file("refund-wallet-result.json"),
    JSON.stringify({
      messageID: id,
      pendingAnchor: load("asset-minted.accepted.json").acceptedID,
      eligibleAnchor: load("asset-return.accepted.json").acceptedID,
      amount: plan.amount,
      recipient: plan.recipient,
      original: receipt.transactionHash,
      paid: paid.transactionHash,
      duplicate: repeated.transactionHash,
    }),
  );
});
