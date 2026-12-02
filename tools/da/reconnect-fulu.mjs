// Deliver signed winning-branch blocks missed during the partition to Prysm's
// consensus-validated Beacon API in parent order. Prysm applies fork choice.
import assert from "node:assert/strict";
const [from, to, first] = process.argv.slice(2);
const head = await (await fetch(from + "/eth/v1/beacon/headers/head")).json();
for (let slot = BigInt(first); slot <= BigInt(head.data.header.message.slot); slot++) {
  const res = await fetch(from + "/eth/v2/beacon/blocks/" + slot);
  if (res.status === 404) continue;
  assert.ok(res.ok, "winning branch block unavailable at " + slot);
  const signed = await res.json();
  assert.equal(signed.version.toLowerCase(), "fulu");
  assert.equal(signed.execution_optimistic, false);
  assert.equal(signed.data.message.body.blob_kzg_commitments.length, 0);
  const submitted = await fetch(to + "/eth/v2/beacon/blocks", {
    method: "POST",
    headers: { "Content-Type": "application/json", "Eth-Consensus-Version": "fulu" },
    body: JSON.stringify({ signed_block: signed.data, kzg_proofs: [], blobs: [] }),
  });
  if (!submitted.ok) {
    const msg = await submitted.text();
    // Once the validated branch becomes head, Prysm may enter initial sync
    // and suspend block submissions while downloading its remaining prefix.
    if (submitted.status === 503 && msg.includes("currently syncing")) break;
    throw Error("signed block at " + slot + ": " + msg);
  }
}
