import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readVector, keccak } from "./reference.mjs";

for (const v of readVector("block.json")) {
  const root = Buffer.from(v.header_root, "hex");
  for (const [domainHex, expected] of [
    [v.block_id_domain, v.block_id],
    [v.block_signing_domain, v.sign_digest],
  ]) {
    const domain = Buffer.from(domainHex, "hex");
    const input = Buffer.concat([root, domain]);
    assert.equal(keccak(input), expected, v.name);
    for (const wrong of [
      createHash("sha256").update(input).digest("hex"),
      createHash("sha3-256").update(input).digest("hex"),
      keccak(Buffer.concat([domain, root])),
      keccak(Buffer.concat([Buffer.from(root).reverse(), domain])),
      keccak(Buffer.from(input.toString("hex"))),
      v.header_root,
    ])
      assert.notEqual(wrong, expected, v.name);
  }
}
