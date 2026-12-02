import { readFileSync } from "node:fs";
import { emit, keccak, pair, uintLE } from "./reference.mjs";

const profile = JSON.parse(readFileSync(new URL("../../state/rewards.json", import.meta.url)));
const network = Buffer.alloc(32, 0x36);
const hex = (bytes) => bytes.toString("hex");
function hash(domain, ...fields) {
  const tag = Buffer.alloc(32);
  tag.write(profile.domains[domain]);
  return Buffer.from(keccak(Buffer.concat([tag, ...fields])), "hex");
}
function amount(n) {
  return Buffer.from(BigInt(n).toString(16).padStart(64, "0"), "hex").reverse();
}
const empty = [hash("empty", network)];
for (let h = 1; h <= 256; h++) empty.push(hash("node", empty[h - 1], empty[h - 1]));
const keys = [
  [1, 0, "11"],
  [2, 7, "11"],
  [2, 7, "22"],
  [1, 0, "33"],
  [2, 9, "44"],
].map(([kind, index, byte]) => {
  const address = byte.repeat(20);
  const identity = Buffer.concat([
    kind === 2 ? uintLE(index, 8) : Buffer.alloc(0),
    Buffer.from(address, "hex"),
  ]);
  const digest = hash("key", network, uintLE(kind, 2), identity);
  return { kind, index, address, identity: hex(identity), key: hex(digest) };
});
function leaf(i, [total, reserved]) {
  const schema = profile.namespaces.find((entry) => entry.namespaceU16 === keys[i].kind);
  const value = Buffer.concat([amount(total), amount(reserved)]);
  const root = pair(value.subarray(0, 32), value.subarray(32));
  const digest = hash(
    "leaf",
    Buffer.from(keys[i].key, "hex"),
    uintLE(schema.valueTypeU16, 2),
    uintLE(schema.schemaU16, 2),
    root,
  );
  return { value: hex(value), valueRoot: hex(root), leaf: hex(digest) };
}
// Level maps use numeric node indices, independent of the path traversal in Go and Rust.
function levels(entries) {
  const rows = [
    new Map(
      entries.map(([i, t, r]) => [
        BigInt("0x" + keys[i].key),
        Buffer.from(leaf(i, [t, r]).leaf, "hex"),
      ]),
    ),
  ];
  for (let h = 0; h < 256; h++) {
    const row = rows[h],
      parents = new Map();
    for (const p of new Set([...row.keys()].map((k) => k >> 1n))) {
      parents.set(p, hash("node", row.get(2n * p) ?? empty[h], row.get(2n * p + 1n) ?? empty[h]));
    }
    rows.push(parents);
  }
  return rows;
}
const initial = [
  [0, 100, 10],
  [1, 50, 0],
  [3, 0, 0],
  [4, 8, 3],
];
const rows = levels(initial);
const root = (entries) => hex(levels(entries)[256].get(0n) ?? empty[256]);
function record(i) {
  const row = initial.find(([k]) => k === i);
  return row ? Buffer.from("01" + leaf(i, row.slice(1)).value, "hex") : Buffer.from([0]);
}
function compressed(slots) {
  const bits = Buffer.alloc(Math.ceil(slots.length / 8)),
    hashes = [];
  slots.forEach(([h, p], i) => {
    const node = rows[h].get(p);
    if (node) {
      bits[i >> 3] |= 1 << (i % 8);
      hashes.push(node);
    }
  });
  return Buffer.concat([bits, ...hashes]);
}
const singles = keys.map(({ key }, i) => {
  const k = BigInt("0x" + key);
  return hex(
    Buffer.concat([
      record(i),
      compressed(Array.from({ length: 256 }, (_, h) => [h, (k >> BigInt(h)) ^ 1n])),
    ]),
  );
});
const ops = [
  ["read", 0, 0],
  ["reserve", 1, 40],
  ["pay", 1, 25],
  ["credit", 2, 60],
  ["reserve", 2, 60],
  ["delete", 3, 0],
  ["credit", 3, 9],
  ["read", 0, 0],
].map(([action, key, amount]) => ({ action, key, amount: String(amount) }));
function batchProof(indices) {
  const ordered = [...new Set(indices)].sort((a, b) =>
    Buffer.compare(Buffer.from(keys[a].key, "hex"), Buffer.from(keys[b].key, "hex")),
  );
  const slots = [];
  function frontier(h, p, ids) {
    if (!ids.length) {
      slots.push([h, p]);
      return;
    }
    if (!h) return;
    for (const bit of [0n, 1n])
      frontier(
        h - 1,
        2n * p + bit,
        ids.filter((k) => ((k >> BigInt(h - 1)) & 1n) === bit),
      );
  }
  frontier(
    256,
    0n,
    ordered.map((i) => BigInt("0x" + keys[i].key)),
  );
  return {
    bytes: hex(
      Buffer.concat([
        ...ordered.flatMap((i) => [Buffer.from(keys[i].key, "hex"), record(i)]),
        compressed(slots),
      ]),
    ),
    slots: slots.length,
  };
}
// Reconstruct the first member against the same actual siblings using common incompatible encodings.
function incompatibleRoot(type, version, reversed, flatKeccak) {
  const path = Buffer.from(keys[0].key, "hex");
  const index = BigInt("0x" + keys[0].key);
  const rec = leaf(0, initial[0].slice(1));
  const valueRoot = flatKeccak ? keccak(Buffer.from(rec.value, "hex")) : rec.valueRoot;
  let digest = hash(
    "leaf",
    path,
    uintLE(type, 2),
    uintLE(version, 2),
    Buffer.from(valueRoot, "hex"),
  );
  for (let h = 0; h < 256; h++) {
    const sibling = rows[h].get((index >> BigInt(h)) ^ 1n) ?? empty[h];
    const right = (index >> BigInt(reversed ? 255 - h : h)) & 1n;
    digest = right ? hash("node", sibling, digest) : hash("node", digest, sibling);
  }
  return hex(digest);
}
const wrongRoots = {
  wrongType: incompatibleRoot(2, 1, false, false),
  wrongSchema: incompatibleRoot(1, 2, false, false),
  wrongPath: incompatibleRoot(1, 1, true, false),
  wrongValueHash: incompatibleRoot(1, 1, false, true),
};
const batch = batchProof(ops.map((o) => o.key));
emit({
  network: hex(network),
  keys,
  initial,
  records: initial.map(([i, t, r]) => leaf(i, [t, r])),
  emptyRoot: hex(empty[256]),
  singleLeafRoot: root([initial[0]]),
  zeroLeafRoot: root([initial[2]]),
  oldRoot: root(initial),
  wrongRoots,
  singles,
  ops,
  batch: batch.bytes,
  batchSlots: batch.slots,
  readOnlyBatch: batchProof([0]).bytes,
  newRoot: root([
    [0, 100, 10],
    [1, 25, 15],
    [2, 60, 60],
    [3, 9, 0],
    [4, 8, 3],
  ]),
});
