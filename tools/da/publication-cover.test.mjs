import assert from "node:assert/strict";
import test from "node:test";
import { coveredAtSlot } from "./publication-cover.mjs";

const hashes = ["0xa", "0xb", "0xc"];
const publication = (blobOffset, count) => ({
  args: { blobOffset, versionedHashes: hashes.slice(blobOffset, blobOffset + count) },
});

test("the manifest is covered at the slot of the last publication of the earliest cover", () => {
  const publications = [publication(2, 1), publication(0, 2), publication(0, 3)];
  assert.equal(coveredAtSlot(hashes, publications, [7n, 5n, 9n]), 7n);
  // One later publication of all blobs covers sooner than the two parts.
  assert.equal(coveredAtSlot(hashes, publications, [9n, 5n, 6n]), 6n);
  // Publications of the same slot count together.
  assert.equal(coveredAtSlot(hashes, publications, [5n, 5n, 9n]), 5n);
});

test("a manifest that is not covered has no slot", () => {
  assert.equal(coveredAtSlot(hashes, [publication(0, 2)], [5n]), undefined);
  assert.equal(coveredAtSlot(hashes, [], []), undefined);
  // Other hashes at the same offset are not this manifest's.
  const other = { args: { blobOffset: 2, versionedHashes: ["0xd"] } };
  assert.equal(coveredAtSlot(hashes, [publication(0, 2), other], [5n, 6n]), undefined);
});
