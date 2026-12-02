import { readFileSync } from "node:fs";
import { strict as assert } from "node:assert";
import { test } from "node:test";
import { concatHex, keccak256, toHex, zeroHash, type Hash } from "viem";
import { tileProof, tileRangeProof, verifyProof } from "./imt.ts";

test("historical roots from stable tile prefixes", () => {
  const cases = JSON.parse(
    readFileSync(new URL("../spec/testvectors/imt/epoch.json", import.meta.url), "utf8"),
  ) as { count: number; root: Hash }[];
  const leaves = Array.from({ length: 300 }, (_, i) => toHex(i + 1, { size: 32 }));
  let row = leaves.slice(0, 256);
  while (row.length > 1)
    row = Array.from({ length: row.length / 2 }, (_, i) =>
      keccak256(concatHex([row[2 * i], row[2 * i + 1]])),
    );
  for (const { count, root } of cases) {
    if (count === 0) continue;
    // Cache may contain a later width; the authenticated count selects the prefix.
    for (const index of [0n, BigInt(count - 1)]) {
      const proof = tileProof(BigInt(count), index, zeroHash, (l, i) =>
        l === 8 ? row : leaves.slice(Number(i) * 256, (Number(i) + 1) * 256),
      );
      assert.equal(verifyProof(root, leaves[Number(index)], BigInt(count), index, proof), true);
      assert.equal(verifyProof(root, zeroHash, BigInt(count), index, proof), false);
    }
  }
  assert.throws(() => tileProof(257n, 0n, zeroHash, () => []), /width/);
});

test("range boundary nodes match the Solidity opening for positions 1 through 3", () => {
  const leaves = Array.from({ length: 7 }, (_, i) => toHex(i + 1, { size: 32 }));
  const read = () => leaves;
  const aux = tileRangeProof(5n, 1n, 3n, zeroHash, read);
  assert.equal(aux.length, 31);
  assert.equal(
    keccak256(concatHex(aux)),
    "0x8fd3daf3e5b187a5d6324a28260fdb628dfdcf8559f8a82c0f5e52a491838129",
  );
  assert.throws(() => tileRangeProof(5n, 3n, 3n, zeroHash, read), RangeError);
  assert.throws(() => tileRangeProof(5n, 1n, 0n, zeroHash, read), RangeError);
});

test("last opening in a full epoch uses all four physical layers", () => {
  const count = 1n << 32n;
  const empty: Hash[] = [zeroHash];
  for (let i = 1; i < 32; i++) empty.push(keccak256(concatHex([empty[i - 1], empty[i - 1]])));
  const levels: number[] = [];
  const aux = tileProof(count, count - 1n, zeroHash, (level, index) => {
    levels.push(level);
    assert.equal(index, (count >> BigInt(level)) / 256n - 1n);
    return Array(256).fill(empty[level]);
  });
  assert.deepEqual(levels, [0, 8, 16, 24]);
  assert(
    verifyProof(
      "0x2b9039372c4045ca0acb192c060723178377cb83a6f07d845c612f6423773cab",
      toHex(1, { size: 32 }),
      count,
      count - 1n,
      aux,
    ),
  );
});
