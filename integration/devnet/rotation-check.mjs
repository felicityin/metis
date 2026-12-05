// Real public owner request, successor signing key and independently installed source projection.
import { execFileSync } from "node:child_process";
import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, writeFileSync, rmSync } from "node:fs";
import { join } from "node:path";
import { tmpdir } from "node:os";
import {
  concatHex,
  encodeFunctionData,
  keccak256,
  padHex,
  parseAbi,
  stringToHex,
  toHex,
  zeroAddress,
} from "viem";
import { privateKeyToAccount } from "viem/accounts";
import {
  api,
  prepareFixture,
  start,
  stop,
  waitFor,
  publicNodes,
} from "../../tools/devnet/network.mjs";

const root = mkdtempSync(join(tmpdir(), "metis-rotation-"));
const json = (p) => JSON.parse(readFileSync(p));
const anchorMaturitySeconds = 10;
const manifest = json("spec/genesis/manifest.json");
const hub = json("genesis/profile.json").SystemAddresses.L2RequestHub;
const owner = privateKeyToAccount(toHex(3, { size: 32 }));
const newKey = toHex(9, { size: 32 });
const next = privateKeyToAccount(newKey);
const operator =
  (Number(BigInt(next.publicKey) & 1n) ? "0x03" : "0x02") + next.publicKey.slice(4, 68);
const abi = parseAbi([
  "function setSequencerKey(uint64,bytes,bytes) returns(uint64)",
  "function requestSchema() view returns(bytes32)",
]);
const rpc = async (name, method, ...params) => {
  const r = await api(root, name, "/", { jsonrpc: "2.0", id: 1, method, params });
  if (r.error) throw Error(method + ": " + r.error.message);
  return r.result;
};
const role = () => rpc("full", "metis_getSequencer", "0x1");
const failures = [];
try {
  prepareFixture(root, "25600", true);
  const validatorConfig = join(root, "validator", "operator.json");
  writeFileSync(
    validatorConfig,
    JSON.stringify({ ...json(validatorConfig), L1AnchorMaturity: `${anchorMaturitySeconds}s` }),
  );
  for (const name of ["relay-a", "relay-b", "archive", "full", "validator"])
    await start(root, name, join(root, "source"), 1);
  await waitFor(
    async () => (await api(root, "full", "/head")).H === 1,
    "Full installs archived prefix",
  );
  const history = json(join(root, "source", "2.history.json"));
  const initialSource = (await api(root, "full", "/status")).L1Source;
  assert.ok(initialSource.ExecutionNumber < Number(BigInt(history.Evidence.header.number)));
  await stop(root, "validator");
  execFileSync("go", [
    "run",
    "./cmd/metis-l1-history",
    "--source",
    join(root, "source"),
    "--archive",
    join(root, "validator", "genesis", "cl"),
    "--seed-source-anchor",
    "--import",
    join(root, "source", "1.history.json") + "," + join(root, "source", "2.history.json"),
  ]);
  for (const name of ["sequencer-a", "sequencer-b"]) {
    await start(root, name);
    await waitFor(
      async () => (await api(root, name, "/head")).H === 1,
      "sequencer installs prefix",
    );
  }
  const before = await role();
  assert.equal(before.owner.toLowerCase(), owner.address.toLowerCase());
  assert.equal(before.operator, manifest.Sequencers[0].Key);
  assert.equal(await rpc("full", "metis_getSequencer", "0x0"), null);
  const custody = await rpc("full", "metis_getCustody");
  assert.deepEqual(custody.head, before.head);
  const other = await rpc("full", "metis_getSequencer", "0x2");
  assert.equal(BigInt(custody.bondGwei), BigInt(before.activeGwei) + BigInt(other.activeGwei));
  const schema = await rpc(
    "full",
    "eth_call",
    { to: hub, data: encodeFunctionData({ abi, functionName: "requestSchema" }) },
    "latest",
  );
  const digest = keccak256(
    concatHex([
      padHex(stringToHex("METIS_OPERATOR_POP"), { size: 32, dir: "right" }),
      manifest.Instance,
      hub,
      schema,
      "0x0c",
      "0x0100000000000000",
      owner.address,
      zeroAddress,
      zeroAddress,
      "0x0000000000000000",
      operator,
    ]),
  );
  const sig = await next.sign({ hash: digest });
  const pop = concatHex([
    sig.slice(0, -2),
    toHex(Number.parseInt(sig.slice(-2), 16) - 27, { size: 1 }),
  ]);
  const nonce = Number(
    BigInt(await rpc("full", "eth_getTransactionCount", owner.address, "latest")),
  );
  const data = encodeFunctionData({
    abi,
    functionName: "setSequencerKey",
    args: [1n, operator, pop],
  });
  const tx = await owner.signTransaction({
    chainId: manifest.ChainID,
    type: "eip1559",
    nonce,
    gas: BigInt(await rpc("full", "eth_estimateGas", { from: owner.address, to: hub, data })),
    maxFeePerGas: 3_000_000_000n,
    maxPriorityFeePerGas: 6n,
    to: hub,
    data,
  });
  const hash = await rpc("full", "eth_sendRawTransaction", tx);
  await start(root, "validator", join(root, "source"), 1);
  const receipt = await waitFor(
    () => rpc("full", "eth_getTransactionReceipt", hash),
    "mined key rotation",
  );
  assert.equal(receipt.status, "0x1");
  assert.deepEqual(await rpc("full", "metis_getSequencer", "0x1", "0x1"), before);
  assert.deepEqual(await rpc("full", "metis_getCustody", "0x1"), custody);
  await waitFor(async () => (await role()).operator === operator, "rotated public operator");
  const projection = await waitFor(
    async () => {
      const s = await api(root, "full", "/status");
      return (
        s.L1Source.ExecutionNumber === Number(BigInt(history.Evidence.header.number)) &&
        s.L1Source.Applied === s.L1Source.Published &&
        s
      );
    },
    "successor NORMAL applies updated L1 projection",
    120_000,
  );
  const key = history.Evidence.header.hash;
  const selection = readFileSync(join(root, "validator", "node.log"), "utf8")
    .split("\n")
    .find(
      (line) =>
        line.includes('msg="L1 UPDATE selected"') &&
        line.includes(` execution_number=${projection.L1Source.ExecutionNumber} `),
    );
  assert.ok(selection, "Validator selected the projected Anchor");
  const candidateAgeSeconds = Number(/candidate_age_seconds=(\S+)/.exec(selection)?.[1]);
  const candidateMaturitySeconds = Number(/candidate_maturity_seconds=(\S+)/.exec(selection)?.[1]);
  assert.equal(candidateMaturitySeconds, anchorMaturitySeconds);
  assert.ok(candidateAgeSeconds >= anchorMaturitySeconds);
  const installed = await rpc("full", "metis_getPublishedAnchor", toHex(projection.Head.H), key);
  assert.deepEqual(installed.Head, projection.Head);
  assert.equal(installed.ExecutionNumber, projection.L1Source.ExecutionNumber);
  assert.equal(installed.StateRoot, history.Evidence.header.stateRoot);
  assert.equal(await rpc("full", "metis_getPublishedAnchor", "0x1", key), null);
  // Submit consecutive nonces around the route change and late archive replay.
  const transferGas = BigInt(
    await rpc("full", "eth_estimateGas", {
      from: owner.address,
      to: next.address,
      value: "0x1",
    }),
  );
  let nextNonce = nonce + 1;
  let peakOutstanding = 0;
  const started = performance.now();
  const pendingTransfers = [];
  const enqueueTransfers = async () => {
    for (let i = 0; i < 3; i++) {
      const raw = await owner.signTransaction({
        chainId: manifest.ChainID,
        type: "eip1559",
        nonce: nextNonce++,
        gas: transferGas,
        maxFeePerGas: 3000000000n,
        maxPriorityFeePerGas: 6n,
        to: next.address,
        value: 1n,
      });
      const id = await rpc("full", "eth_sendRawTransaction", raw);
      assert.equal(id, keccak256(raw));
      pendingTransfers.push(id);
    }
    const installedNonce = Number(
      BigInt(await rpc("full", "eth_getTransactionCount", owner.address, "latest")),
    );
    peakOutstanding = Math.max(peakOutstanding, nextNonce - installedNonce);
  };
  await enqueueTransfers();
  await stop(root, "relay-a");
  await stop(root, "sequencer-a");
  const member = join(root, "sequencer-a");
  const configPath = join(member, "operator.json");
  const config = json(configPath);
  execFileSync(
    "cast",
    [
      "wallet",
      "import",
      "successor",
      "--keystore-dir",
      join(member, config.KeystoreDirectory),
      "--private-key",
      newKey,
    ],
    {
      env: {
        ...process.env,
        CAST_UNSAFE_PASSWORD: readFileSync(join(member, config.PasswordFile), "utf8").trimEnd(),
      },
    },
  );
  // geth indexes V3 keyfiles by their address. Cast emits only the encrypted key.
  const keyfile = join(member, config.KeystoreDirectory, "successor");
  writeFileSync(keyfile, JSON.stringify({ ...json(keyfile), address: next.address.slice(2) }));
  writeFileSync(configPath, JSON.stringify({ ...config, PublicKey: operator }), { mode: 0o600 });
  await start(root, "sequencer-a");
  await enqueueTransfers();
  const boundary = await api(root, "full", "/head");
  // An outstanding selection must still be deliverable by its original winner.
  // Scan every installed execution block so a fast successor cannot hide the rotation.
  let cursor = boundary.E;
  const rotatedBlock = await waitFor(async () => {
    const latest = (await api(root, "full", "/head")).E;
    while (cursor < latest) {
      const block = await rpc("full", "eth_getBlockByNumber", toHex(++cursor), false);
      if (block.miner.toLowerCase() === next.address.toLowerCase()) return block;
    }
    return false;
  }, "replacement operator produces NORMAL through secondary relay");
  await start(root, "archive-b");
  await enqueueTransfers();
  // Restore the primary path before taking the backup offline.
  await start(root, "relay-a");
  const restoredAt = (await api(root, "full", "/head")).H;
  await waitFor(
    async () => (await api(root, "relay-a", "/head")).H >= restoredAt,
    "restored Gateway catches up",
  );
  await stop(root, "relay-b");
  await enqueueTransfers();
  for (const id of pendingTransfers) {
    const mined = await waitFor(
      () => rpc("full", "eth_getTransactionReceipt", id),
      "public transaction after relay change",
    );
    assert.equal(mined.status, "0x1");
  }
  const seconds = (performance.now() - started) / 1000;
  const h = await api(root, "full", "/head");
  await waitFor(
    async () => (await api(root, "archive-b", "/head")).H >= h.H,
    "new Archive catches live network",
  );
  for (let height = 1; height <= h.H; height++) {
    const [primary, replica] = await Promise.all(
      ["full", "archive-b"].map((name) => api(root, name, "/archive/" + height)),
    );
    assert.deepEqual(replica.Head, primary.Head);
  }
  const finalSource = await rpc("full", "metis_getPublishedAnchor", toHex(h.H), key);
  assert.equal(finalSource.AnchorRoot, installed.AnchorRoot);
  assert.equal(
    await rpc("full", "eth_getTransactionCount", owner.address, "latest"),
    toHex(nextNonce),
  );
  assert.equal((await role()).operator, operator);
  console.log(
    JSON.stringify({
      rotation: hash,
      confirmedTransfers: pendingTransfers.length,
      peakOutstanding,
      finalOutstanding: 0,
      confirmedPerSecond: Number((pendingTransfers.length / seconds).toFixed(3)),
      applied: projection.L1Source.ExecutionNumber,
      anchorMaturitySeconds,
      candidateAgeSeconds,
      replayedHeight: h.H,
      replacementExecution: rotatedBlock.number,
    }),
  );
} catch (err) {
  failures.push(err);
}
for (const result of await Promise.allSettled(publicNodes.map((n) => stop(root, n))))
  if (result.status === "rejected") failures.push(result.reason);
if (failures.length) throw new AggregateError(failures, "rotation acceptance: " + root);
rmSync(root, { recursive: true, force: true });
