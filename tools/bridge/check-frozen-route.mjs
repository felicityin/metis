// Revalidate the exact frozen bytes against the approved deployment at the
// Beacon-finalized execution hash supplied by the publication coordinator.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import {
  createPublicClient,
  decodeAbiParameters,
  decodeFunctionResult,
  encodeAbiParameters,
  encodeFunctionData,
  getAddress,
  http,
  parseAbi,
  parseAbiParameters,
} from "viem";
import { rootIdentityType } from "@metisl2/sdk/bridge";
import { verifyOutboxOpening } from "@metisl2/sdk/outbox-opening";
const route = JSON.parse(readFileSync(process.argv[2], "utf8"));
const cut = JSON.parse(readFileSync(0, "utf8"));
const abi = parseAbi([
  "function finality() view returns(address)",
  "function verifier() view returns(address)",
  "function settlement() view returns(address)",
  "function historyRegistry() view returns(address)",
  "function verify(bytes,bytes) view returns(bool)",
  "function outbox() view returns(address)",
  "function outboxCodeHash() view returns(bytes32)",
]);
const client = createPublicClient({ transport: http(route.execution) });
async function call(to, functionName, args = []) {
  const data = encodeFunctionData({ abi, functionName, args });
  const result = await client.request({
    method: "eth_call",
    params: [
      { to, data },
      { blockHash: cut.Block, requireCanonical: true },
    ],
  });
  return decodeFunctionResult({ abi, functionName, data: result });
}
function decodeExact(types, raw) {
  const values = decodeAbiParameters(types, raw);
  assert.equal(encodeAbiParameters(types, values), raw, "noncanonical frozen ABI");
  return values;
}
const [id] = decodeExact([rootIdentityType], cut.Root);
const [, acceptedID, , , account, count, root] = decodeExact(
  parseAbiParameters("uint64,bytes32,bytes32,bytes32,bytes[],bytes[],bytes[]"),
  cut.Evidence,
);
const [checkpoint, values, proof] = decodeExact(
  parseAbiParameters("bytes32,bytes,bytes"),
  cut.Finality,
);
assert.equal(await call(cut.Dispatcher, "finality"), getAddress(route.finality));
assert.equal(await call(route.finality, "settlement"), getAddress(route.address));
assert.equal(await call(route.finality, "verifier"), getAddress(route.finalityVerifier));
assert.equal(await call(route.address, "historyRegistry"), getAddress(route.registry));
assert.equal(
  values,
  encodeAbiParameters(parseAbiParameters("bytes32,address,bytes32,bytes32,bytes32,bytes32"), [
    route.network,
    route.address,
    route.instance,
    route.settlementProfile,
    checkpoint,
    acceptedID,
  ]),
);
assert.equal(
  await call(route.finalityVerifier, "verify", [values, proof]),
  true,
  "exact frozen proof not usable at finalized route",
);
if (account.length || count.length || root.length || cut.Historical) {
  const outbox = await call(cut.Dispatcher, "outbox");
  const code = await call(cut.Dispatcher, "outboxCodeHash");
  await verifyOutboxOpening(cut.StateRoot, outbox, code, id, account, count, root);
}
