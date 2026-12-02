import { strict as assert } from "node:assert";
import { readFileSync } from "node:fs";
import { test } from "node:test";
import { assetCommitments, bridgeRootIdentityID, genericCommitments } from "./bridge.ts";

test("Generic commitments for both source fee bases", () => {
  const integers = new Set([
    "sourceChainId",
    "targetChainId",
    "sourceNonce",
    "feeVersion",
    "amountWei",
    "targetGasLimit",
  ]);
  const cases = JSON.parse(
    readFileSync(new URL("../spec/testvectors/bridge/generic.json", import.meta.url), "utf8"),
    (name, value) => (integers.has(name) ? BigInt(value) : value),
  );
  for (const { descriptor, message, ...expected } of cases) {
    assert.deepEqual(genericCommitments(descriptor, message), expected);
  }
});

test("authenticated root identity matches the dispatcher cache key", () => {
  const { identity, id } = JSON.parse(
    readFileSync(new URL("../spec/testvectors/bridge/root.json", import.meta.url), "utf8"),
    (key, value) =>
      typeof value === "number" && key !== "commitmentVersion" ? BigInt(value) : value,
  );
  assert.equal(bridgeRootIdentityID(identity), id);
});

test("AssetTransfer commitments bind a full-width principal and both recipients", () => {
  const integers = new Set([
    "sourceChainId",
    "targetChainId",
    "sourceNonce",
    "feeVersion",
    "amountWei",
    "amount",
    "mappingServiceGasUnits",
  ]);
  const cases = JSON.parse(
    readFileSync(new URL("../spec/testvectors/bridge/asset.json", import.meta.url), "utf8"),
    (key, value) => (integers.has(key) ? BigInt(value) : value),
  );
  for (const { descriptor, message, mappingServiceGasUnits, ...expected } of cases) {
    assert.deepEqual(assetCommitments(descriptor, message, mappingServiceGasUnits), expected);
    const swapped = {
      ...message,
      recipient: message.refundRecipient,
      refundRecipient: message.recipient,
    };
    assert.notEqual(
      assetCommitments(descriptor, swapped, mappingServiceGasUnits).messageID,
      expected.messageID,
    );
  }
});
